package command

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
func movingTask(t *testing.T) (st *sqlite.Store, taskID, folder string) {
	t.Helper()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	folder = filepath.Join(t.TempDir(), "ENG-1")
	w := &task.Worktree{Name: "ENG-1", Repo: "github.com/acme/backend", RepoName: "backend",
		Path: filepath.Join(folder, "backend"), CreatedAt: time.Now().UTC()}
	if err := addRecords(st, w, folder); err != nil {
		t.Fatal(err)
	}
	if _, err := snapshot.Save(st, w.TaskID, snapshot.Snapshot{Windows: []snapshot.Window{{Name: "backend:terminal",
		Panes: []snapshot.Pane{{ID: "p1", Dir: w.Path}}}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`INSERT INTO pane (id, task_id, session_id) VALUES ('p1', ?, ?)`, w.TaskID, w.TaskID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`INSERT INTO agent (id, task_id, pane_id, harness, resume_command, resume_cwd, started_at)
		VALUES ('p1', ?, 'p1', 'claude', '["claude"]', ?, ?)`, w.TaskID, w.Path, sqlite.Now()); err != nil {
		t.Fatal(err)
	}
	return st, w.TaskID, folder
}

// failResumeMoves makes every update of an agent fail, so moving the
// resume folders fails after the worktrees and the snapshot have moved.
func failResumeMoves(t *testing.T, st *sqlite.Store) {
	t.Helper()
	if _, err := st.DB.Exec(`CREATE TRIGGER fail_agent_update BEFORE UPDATE ON agent BEGIN SELECT RAISE(ABORT, 'test'); END`); err != nil {
		t.Fatal(err)
	}
}

// recordsOf is what rename and migrate change of a task: its worktrees'
// names and paths, its name and folder, its session's tmux name and
// stopped, its snapshot, and its agents' resume folders.
func recordsOf(t *testing.T, st *sqlite.Store, taskID string) string {
	t.Helper()
	var b strings.Builder
	var name, folder string
	if err := st.DB.QueryRow("SELECT tmux_name, folder FROM task WHERE id = ?", taskID).Scan(&name, &folder); err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(&b, "task %s %s\n", name, folder)
	for _, q := range []string{
		"SELECT 'session ' || tmux_name || ' ' || stopped FROM session WHERE id = ?",
		"SELECT 'snapshot ' || layout || ' ' || taken_at FROM snapshot WHERE session_id = ?",
		"SELECT name || ' ' || path FROM worktree WHERE task_id = ? ORDER BY id",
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

	if err == nil || !strings.Contains(err.Error(), "test") {
		t.Fatalf("renameRecords = %v, want the resume folders' failure", err)
	}
	if after := recordsOf(t, st, id); after != before {
		t.Errorf("records after a failed rename:\n%s\nwant them as they were:\n%s", after, before)
	}
}

// A stopped task renamed keeps its session stopped under the new tmux
// name, with its snapshot's pane folders moved, so wisp resume rebuilds it.
func TestRenameKeepsAStoppedSessionStoppedWithItsSnapshot(t *testing.T) {
	st, id, folder := movingTask(t)
	if err := session.SetStopped(st.DB, id, true); err != nil {
		t.Fatal(err)
	}
	newFolder := filepath.Join(filepath.Dir(folder), "ENG-2")

	if err := renameRecords(st, id, "ENG-2", "ENG-2", folder, newFolder); err != nil {
		t.Fatal(err)
	}

	if tk, err := task.GetTask(st, id); err != nil || tk.Name != "ENG-2" || tk.Folder != newFolder {
		t.Errorf("task = %+v (%v), want ENG-2 in %s", tk, err, newFolder)
	}
	if s, err := session.Get(st, id); err != nil || s.Name != "ENG-2" || !s.Stopped {
		t.Errorf("session = %+v (%v), want ENG-2, stopped", s, err)
	}
	snap, err := snapshot.Get(st, id)
	if err != nil || snap == nil {
		t.Fatalf("snapshot = %+v, %v", snap, err)
	}
	if got, want := snap.Windows[0].Panes[0].Dir, filepath.Join(newFolder, "backend"); got != want {
		t.Errorf("snapshot pane folder = %q, want %q", got, want)
	}
}
