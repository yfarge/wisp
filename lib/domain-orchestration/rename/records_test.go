package rename_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/common/paths"
	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-orchestration/addtest"
	"wisp/lib/domain-orchestration/rename"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-session/snapshot"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/sqlite"
)

// movingTask is a store holding task cache-tab, in folder, with backend's
// worktree, a snapshot whose pane is in that worktree, and pane p1, whose
// agent's resume folder is the worktree too.
func movingTask(t *testing.T) (st *sqlite.Store, taskID task.ID, folder string) {
	t.Helper()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	folder = filepath.Join(t.TempDir(), "cache-tab")
	w := &task.Worktree{Name: "cache-tab", Repo: "github.com/acme/backend", RepoName: "backend",
		Path: filepath.Join(folder, "backend"), CreatedAt: time.Now().UTC()}
	if err := addtest.Record(st, w, folder, actor.Actor{Kind: actor.User}, ""); err != nil {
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
	if !strings.Contains(before, "session cache-tab 0") || !strings.Contains(before, "snapshot ") {
		t.Fatalf("the fixture has no session or snapshot:\n%s", before)
	}
	failResumeMoves(t, st)

	err := renameRecords(st, id, "fix-login", "fix-login", folder, filepath.Join(filepath.Dir(folder), "fix-login"))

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
	newFolder := filepath.Join(filepath.Dir(folder), "fix-login")
	if err := renameRecords(st, id, "fix-login", "fix-login", folder, newFolder); err != nil {
		t.Fatal(err)
	}
	if got := names(st, id); got != "fix-login fix-login" {
		t.Errorf("task name and session tmux name = %s, want fix-login for both", got)
	}

	// Another task holds the name: the task's rename fails.
	st, id, folder = movingTask(t)
	if _, err := st.DB.Exec(`INSERT INTO task (id, display_id, name, folder, created_at) VALUES (?, ?, 'fix-login', '/elsewhere', ?)`, fakeTask(2), displayOf(fakeTask(2)), sqlite.Now()); err != nil {
		t.Fatal(err)
	}
	if err := renameRecords(st, id, "fix-login", "fix-login", folder, newFolder); err == nil {
		t.Error("renameRecords took a name another task holds")
	}
	if got := names(st, id); got != "cache-tab cache-tab" {
		t.Errorf("after the task's rename failed: %s, want cache-tab for both", got)
	}

	// Another session holds the tmux name: the session's rename fails,
	// after the task's.
	st, id, folder = movingTask(t)
	if _, err := st.DB.Exec(`INSERT INTO session (id, key, tmux_name) VALUES (?, ?, 'fix-login')`, fakeTask(2), fakeTask(2)); err != nil {
		t.Fatal(err)
	}
	if err := renameRecords(st, id, "fix-login", "fix-login", folder, newFolder); err == nil {
		t.Error("renameRecords took a tmux name another session holds")
	}
	if got := names(st, id); got != "cache-tab cache-tab" {
		t.Errorf("after the session's rename failed: %s, want cache-tab for both", got)
	}
}

// A stopped task renamed keeps its session stopped under the new tmux
// name, with its snapshot's pane folders moved, so wisp resume rebuilds it.
func TestRenameKeepsAStoppedSessionStoppedWithItsSnapshot(t *testing.T) {
	st, id, folder := movingTask(t)
	if err := session.SetStopped(st.DB, id.Qid(), true); err != nil {
		t.Fatal(err)
	}
	newFolder := filepath.Join(filepath.Dir(folder), "fix-login")

	if err := renameRecords(st, id, "fix-login", "fix-login", folder, newFolder); err != nil {
		t.Fatal(err)
	}

	if tk, err := task.GetTask(st, id); err != nil || tk.Name != "fix-login" || tk.Folder != newFolder {
		t.Errorf("task = %+v (%v), want fix-login in %s", tk, err, newFolder)
	}
	if s, err := session.Get(st, id.Qid()); err != nil || s.Name != "fix-login" || !s.Stopped {
		t.Errorf("session = %+v (%v), want fix-login, stopped", s, err)
	}
	snap, err := snapshot.Get(st, id.Qid())
	if err != nil || snap == nil {
		t.Fatalf("snapshot = %+v, %v", snap, err)
	}
	if got, want := snap.Windows[0].Panes[0].Dir, filepath.Join(newFolder, "backend"); got != want {
		t.Errorf("snapshot pane folder = %q, want %q", got, want)
	}
}

// renameRecords runs the rename workflow's records step alone, as the
// user, in one transaction, as the engine runs it: taskID's worktrees
// take newName, and the task and its session newTaskName, each path
// moving from oldFolder to newFolder. A failure in any part rolls it all
// back.
func renameRecords(st *sqlite.Store, taskID task.ID, newName, newTaskName, oldFolder, newFolder string) error {
	members, err := task.Members(st, taskID)
	if err != nil {
		return err
	}
	in := rename.Input{TaskID: taskID, OldName: members[0].Name, NewName: newName, NewSession: newTaskName,
		OldFolder: oldFolder, NewFolder: newFolder}
	for _, w := range members {
		in.Moves = append(in.Moves, rename.Move{Worktree: w.ID, Repo: w.RepoName, From: w.Path, To: paths.Moved(w.Path, oldFolder, newFolder)})
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return err
	}
	records := rename.Workflow(rename.Deps{Store: st, Logf: logf}).Activities["records"]
	tx, err := st.DB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	ctx := actor.With(context.Background(), actor.Actor{Kind: actor.User})
	if _, err := records.Do(ctx, activity.Call{Input: raw, Tx: tx, Out: io.Discard, Stdout: io.Discard}); err != nil {
		return err
	}
	return tx.Commit()
}

// fakeTask, fakePane and fakeAgent make the ids that fixtures give rows and
// tmux tags; each n is its own id.
func fakeTask(n uint64) string { return string(qidtest.ID[qid.Task](n)) }

func fakePane(n uint64) string { return string(qidtest.ID[qid.Pane](n)) }

func fakeAgent(n uint64) string { return string(qidtest.ID[qid.Agent](n)) }

// displayOf is a fake id's display id, for a row a test writes itself.
func displayOf(id string) string { return qid.Qid(id).DisplayID() }

// logf is the workflow's log of what fails along the way, which these
// tests don't read.
func logf(string, ...any) {}
