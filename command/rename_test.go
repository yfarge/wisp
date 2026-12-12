package command

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/domain-orchestration/rename"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-session/snapshot"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/sqlite"
)

func TestRenamedFolderKeepsTheParent(t *testing.T) {
	tk := &task.Worktree{Name: "ENG-1", RepoName: "backend", Path: "/wt/ENG-1/backend", Folder: "/wt/ENG-1", InTask: true}
	if old, nw := renamedFolder(tk, "ENG-2"); old != "/wt/ENG-1" || nw != "/wt/ENG-2" {
		t.Errorf("task: %q → %q", old, nw)
	}
	lone := &task.Worktree{Name: "a", RepoName: "backend", Path: "/wt/backend/a", Folder: "/wt/backend/a"}
	if old, nw := renamedFolder(lone, "b"); old != "/wt/backend/a" || nw != "/wt/backend/b" {
		t.Errorf("lone: %q → %q", old, nw)
	}
	// Records from before sessions had a folder use the worktree.
	bare := &task.Worktree{Name: "a", RepoName: "backend", Path: "/wt/backend/a"}
	if old, nw := renamedFolder(bare, "b"); old != "/wt/backend/a" || nw != "/wt/backend/b" {
		t.Errorf("no folder: %q → %q", old, nw)
	}
}

func TestClaudeProjectLinkFollowsClaudesFolderNames(t *testing.T) {
	tr := "/h/.claude/projects/-wt-ENG-1-backend/abc.jsonl"
	link, target, ok := claudeProjectLink(tr, "/wt/ENG-1", "/wt/ENG-2")
	if !ok || target != "/h/.claude/projects/-wt-ENG-1-backend" || link != "/h/.claude/projects/-wt-ENG-2-backend" {
		t.Errorf("link %q → %q, %v", link, target, ok)
	}
	// The folder itself, and one whose name has . and _, which become dashes too.
	if link, _, ok := claudeProjectLink("/h/p/-wt-ENG-1/i.jsonl", "/wt/ENG-1", "/wt/ENG-2"); !ok || link != "/h/p/-wt-ENG-2" {
		t.Errorf("the folder itself: %q, %v", link, ok)
	}
	if link, _, ok := claudeProjectLink("/h/p/-wt-a-b--claude/i.jsonl", "/wt/a_b", "/wt/c.d"); !ok || link != "/h/p/-wt-c-d--claude" {
		t.Errorf("with . and _: %q, %v", link, ok)
	}
	// A conversation started outside the folder isn't touched, nor a sibling sharing the prefix.
	for _, tr := range []string{"/h/p/-somewhere-else/i.jsonl", "/h/p/-wt-ENG-10/i.jsonl"} {
		if _, _, ok := claudeProjectLink(tr, "/wt/ENG-1", "/wt/ENG-2"); ok {
			t.Errorf("linked %s", tr)
		}
	}
}

// movingTask is a store holding task ENG-1, in folder, with backend's
// worktree, a snapshot whose pane is in that worktree, and pane p1, whose
// agent's resume folder is the worktree too.
func movingTask(t *testing.T) (st *sqlite.Store, taskID task.ID, folder string) {
	t.Helper()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	folder = filepath.Join(t.TempDir(), "ENG-1")
	w := &task.Worktree{Name: "ENG-1", Repo: "github.com/acme/backend", RepoName: "backend",
		Path: filepath.Join(folder, "backend"), CreatedAt: time.Now().UTC()}
	if err := recordAdd(st, w, folder, actor.Actor{Kind: actor.User}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := snapshot.Save(st, w.TaskID.Qid(), snapshot.Snapshot{Windows: []snapshot.Window{{Name: "backend:terminal",
		Panes: []snapshot.Pane{{ID: pane.ID(fakePane(1)), Dir: w.Path}}}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`INSERT INTO pane (id, display_id, session_id, created_at) VALUES (?, ?, ?, ?)`, fakePane(1), displayOf(fakePane(1)), w.TaskID, sqlite.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`INSERT INTO agent (id, display_id, task_id, pane_id, harness, resume_command, resume_cwd, started_at)
		VALUES (?, ?, ?, ?, 'claude', '["claude"]', ?, ?)`, fakeAgent(1), displayOf(fakeAgent(1)), w.TaskID, fakePane(1), w.Path, sqlite.Now()); err != nil {
		t.Fatal(err)
	}
	return st, w.TaskID, folder
}

// failResumeMoves makes every update of an agent fail, so moving the
// resume folders fails after the worktrees and the snapshot have moved.
func failResumeMoves(t *testing.T, st *sqlite.Store) {
	t.Helper()
	if _, err := st.DB.Exec(`CREATE TRIGGER fail_agent_update BEFORE UPDATE ON agent BEGIN SELECT RAISE(ABORT, 'wisp-test-abort'); END`); err != nil {
		t.Fatal(err)
	}
}

// recordsOf is what rename and migrate change of a task: its worktrees'
// names and paths, its name and folder, its session's tmux name and
// stopped, its snapshot, and its agents' resume folders.
func recordsOf(t *testing.T, st *sqlite.Store, taskID task.ID) string {
	t.Helper()
	var b strings.Builder
	var name, folder string
	if err := st.DB.QueryRow("SELECT name, folder FROM task WHERE id = ?", taskID).Scan(&name, &folder); err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(&b, "task %s %s\n", name, folder)
	for _, q := range []string{
		"SELECT 'session ' || tmux_name || ' ' || stopped FROM session WHERE id = ?",
		"SELECT 'snapshot ' || layout || ' ' || taken_at FROM snapshot WHERE session_id = ?",
		"SELECT w.name || ' ' || w.path FROM worktree w JOIN task_member m ON m.worktree_id = w.id WHERE m.task_id = ? ORDER BY w.id",
		"SELECT id || ' ' || resume_cwd FROM agent WHERE task_id = ? ORDER BY id",
	} {
		rows, err := st.DB.Query(q, taskID)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			fmt.Fprintln(&b, s)
		}
		if err := rows.Close(); err != nil {
			t.Fatal(err)
		}
	}
	return b.String()
}

// A failure moving the resume folders leaves the worktrees, the task's
// name, the session and the snapshot as they were.
func TestRenameRollsBackWhenAPartFails(t *testing.T) {
	st, id, folder := movingTask(t)
	before := recordsOf(t, st, id)
	if !strings.Contains(before, "session ENG-1 0") || !strings.Contains(before, "snapshot ") {
		t.Fatalf("the fixture has no session or snapshot:\n%s", before)
	}
	failResumeMoves(t, st)

	err := renameRecords(st, id, "ENG-2", "ENG-2", folder, filepath.Join(filepath.Dir(folder), "ENG-2"))

	if err == nil || !strings.Contains(err.Error(), "wisp-test-abort") {
		t.Fatalf("renameRecords = %v, want the resume folders' failure", err)
	}
	if after := recordsOf(t, st, id); after != before {
		t.Errorf("records after a failed rename:\n%s\nwant them as they were:\n%s", after, before)
	}
}

// The task's name and its session's tmux name are renamed together: a
// failure in either leaves both as they were.
func TestRenameWritesTheTasksNameAndTheSessionsTmuxName(t *testing.T) {
	names := func(st *sqlite.Store, id task.ID) string {
		t.Helper()
		var name, tmuxName string
		if err := st.DB.QueryRow(`SELECT t.name, s.tmux_name FROM task t JOIN session s ON s.id = t.id WHERE t.id = ?`, id).Scan(&name, &tmuxName); err != nil {
			t.Fatal(err)
		}
		return name + " " + tmuxName
	}

	st, id, folder := movingTask(t)
	newFolder := filepath.Join(filepath.Dir(folder), "ENG-2")
	if err := renameRecords(st, id, "ENG-2", "ENG-2", folder, newFolder); err != nil {
		t.Fatal(err)
	}
	if got := names(st, id); got != "ENG-2 ENG-2" {
		t.Errorf("task name and session tmux name = %s, want ENG-2 for both", got)
	}

	// Another task holds the name: the task's rename fails.
	st, id, folder = movingTask(t)
	if _, err := st.DB.Exec(`INSERT INTO task (id, display_id, name, folder, created_at) VALUES (?, ?, 'ENG-2', '/elsewhere', ?)`, fakeTask(2), displayOf(fakeTask(2)), sqlite.Now()); err != nil {
		t.Fatal(err)
	}
	if err := renameRecords(st, id, "ENG-2", "ENG-2", folder, newFolder); err == nil {
		t.Error("renameRecords took a name another task holds")
	}
	if got := names(st, id); got != "ENG-1 ENG-1" {
		t.Errorf("after the task's rename failed: %s, want ENG-1 for both", got)
	}

	// Another session holds the tmux name: the session's rename fails,
	// after the task's.
	st, id, folder = movingTask(t)
	if _, err := st.DB.Exec(`INSERT INTO session (id, key, tmux_name) VALUES (?, ?, 'ENG-2')`, fakeTask(2), fakeTask(2)); err != nil {
		t.Fatal(err)
	}
	if err := renameRecords(st, id, "ENG-2", "ENG-2", folder, newFolder); err == nil {
		t.Error("renameRecords took a tmux name another session holds")
	}
	if got := names(st, id); got != "ENG-1 ENG-1" {
		t.Errorf("after the session's rename failed: %s, want ENG-1 for both", got)
	}
}

// A stopped task renamed keeps its session stopped under the new tmux
// name, with its snapshot's pane folders moved, so wisp resume rebuilds it.
func TestRenameKeepsAStoppedSessionStoppedWithItsSnapshot(t *testing.T) {
	st, id, folder := movingTask(t)
	if err := session.SetStopped(st.DB, id.Qid(), true); err != nil {
		t.Fatal(err)
	}
	newFolder := filepath.Join(filepath.Dir(folder), "ENG-2")

	if err := renameRecords(st, id, "ENG-2", "ENG-2", folder, newFolder); err != nil {
		t.Fatal(err)
	}

	if tk, err := task.GetTask(st, id); err != nil || tk.Name != "ENG-2" || tk.Folder != newFolder {
		t.Errorf("task = %+v (%v), want ENG-2 in %s", tk, err, newFolder)
	}
	if s, err := session.Get(st, id.Qid()); err != nil || s.Name != "ENG-2" || !s.Stopped {
		t.Errorf("session = %+v (%v), want ENG-2, stopped", s, err)
	}
	snap, err := snapshot.Get(st, id.Qid())
	if err != nil || snap == nil {
		t.Fatalf("snapshot = %+v, %v", snap, err)
	}
	if got, want := snap.Windows[0].Panes[0].Dir, filepath.Join(newFolder, "backend"); got != want {
		t.Errorf("snapshot pane folder = %q, want %q", got, want)
	}
}

// A rename meeting a rename of the task to the same name, cut short in
// its undo, finishes that undo, which leaves the task with its old name,
// then renames it with a run of its own: the undone run renamed nothing.
func TestRenameMeetingARenameCutShortInItsUndoStartsItsOwn(t *testing.T) {
	st, cfg := storeAndConfig(t)
	w := addTaskIn(t, st, cfg, "ENG-1")
	in := rename.Input{TaskID: w.TaskID, OldName: "ENG-1", NewName: "ENG-2", NewSession: "ENG-2",
		OldFolder: filepath.Join(cfg.TasksDir, "ENG-1"), NewFolder: filepath.Join(cfg.TasksDir, "ENG-2")}
	held := undoingRun(t, st, cfg, run.Begin{Workflow: rename.Name, Plan: rename.Plan(in), LockKey: string(w.TaskID),
		TaskID: w.TaskID.Qid(), Task: "ENG-1", Input: in})
	finishInThisProcess(t, st, cfg)

	var done bool
	var err error
	stderrOf(t, func() { _, _, done, err = settledRename(st, cfg, "ENG-1", "ENG-2") })
	if err != nil || done {
		t.Fatalf("settledRename = done %v, %v; want the undone run counted as not done, and no error", done, err)
	}
	if got, err := run.Get(st.DB, held.ID); err != nil || got.State != run.Cancelled {
		t.Errorf("the held run is %s, %v; want cancelled", got.State, err)
	}
}
