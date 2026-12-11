package command

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	eventlog "wisp/lib/domain-platform-events/log"
	"wisp/lib/domain-session/snapshot"
	setupruns "wisp/lib/domain-setup/runs"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/sqlite"
)

func TestRemovesOnlyFoldersInsideTheWorktreeDir(t *testing.T) {
	cases := map[string]bool{
		"/home/me/worktrees/backend/feat": true,
		"/home/me/worktrees/backend":      true,
		"/home/me/worktrees":              false,
		"/home/me/worktrees-old/x":        false,
		"/home/me/worktrees/../code/x":    false,
		"/home/me":                        false,
		"":                                false,
	}
	for path, want := range cases {
		if got := insideDir(path, "/home/me/worktrees/"); got != want {
			t.Errorf("insideDir(%q) = %v, want %v", path, got, want)
		}
	}
}

func TestRemoveRefusesToLoseWorkWithoutForce(t *testing.T) {
	if err := refuseRemove("backend/x", 0, 0, nil, false); err != nil {
		t.Errorf("clean: %v", err)
	}
	if err := refuseRemove("backend/x", 3, 2, nil, true); err != nil {
		t.Errorf("forced: %v", err)
	}
	err := refuseRemove("backend/x", 3, 2, nil, false)
	if err == nil || !strings.Contains(err.Error(), "3 uncommitted changes") || !strings.Contains(err.Error(), "2 commits on no remote") || !strings.Contains(err.Error(), "--force") {
		t.Errorf("dirty: %v", err)
	}
	if err := refuseRemove("backend/x", 0, 1, nil, false); err == nil || strings.Contains(err.Error(), "uncommitted") {
		t.Errorf("unpushed only: %v", err)
	}
}

func TestRemoveRefusesWhenGitCantSayWhatWouldBeLost(t *testing.T) {
	broken := t.TempDir()
	if err := os.WriteFile(filepath.Join(broken, ".git"), []byte("gitdir: /nowhere\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, err := gitUnsaved(broken)
	if err == nil {
		t.Fatal("gitUnsaved on a broken worktree: no error")
	}
	if err := refuseRemove("backend/x", 0, 0, err, false); err == nil || !strings.Contains(err.Error(), "couldn't check") || !strings.Contains(err.Error(), "--force") {
		t.Errorf("refuseRemove = %v", err)
	}
	if err := refuseRemove("backend/x", 0, 0, err, true); err != nil {
		t.Errorf("forced: %v", err)
	}
}

// portBlocks counts the port blocks held for a task.
func portBlocks(t *testing.T, st *sqlite.Store, taskID task.ID) int {
	t.Helper()
	var n int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM port_block WHERE task_id = ?`, taskID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// openTestStore opens an empty database that closes with the test.
func openTestStore(t *testing.T) *sqlite.Store {
	t.Helper()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "ws.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// addTaskWorktree records a worktree in the task called name, in a folder
// of its own, added by you.
func addTaskWorktree(t *testing.T, st *sqlite.Store, repo, name string) *task.Worktree {
	t.Helper()
	return addTaskWorktreeBy(t, st, repo, name, actor.Actor{Kind: actor.User})
}

// addTaskWorktreeBy is addTaskWorktree, added by by.
func addTaskWorktreeBy(t *testing.T, st *sqlite.Store, repo, name string, by actor.Actor) *task.Worktree {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "tasks", name)
	w := &task.Worktree{Name: name, Repo: "github.com/acme/" + repo, RepoName: repo, Path: filepath.Join(dir, repo)}
	if err := addRecords(st, w, dir, by); err != nil {
		t.Fatal(err)
	}
	return w
}

// agentOf is an agent acting from w's task.
func agentOf(w *task.Worktree) actor.Actor {
	return actor.Actor{Kind: actor.Agent, Task: w.TaskName, TaskID: string(w.TaskID)}
}

// parentOf is a task's parent_id, "" when NULL.
func parentOf(t *testing.T, st *sqlite.Store, taskID task.ID) string {
	t.Helper()
	var parent sql.NullString
	if err := st.DB.QueryRow(`SELECT parent_id FROM task WHERE id = ?`, taskID).Scan(&parent); err != nil {
		t.Fatal(err)
	}
	return parent.String
}

// rowsOf is every row a query reads, as text, to compare before and after.
func rowsOf(t *testing.T, st *sqlite.Store, query string, args ...any) string {
	t.Helper()
	rows, err := st.DB.Query(query, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		for i, v := range vals {
			if b, ok := v.([]byte); ok {
				vals[i] = string(b)
			}
		}
		out = append(out, fmt.Sprint(vals...))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return strings.Join(out, "\n")
}

// Removing a parent's last worktree removes the parent; its sub tasks stay
// as they were, with no parent, and their own sub tasks stay theirs.
func TestRemovingAParentLeavesItsSubTasks(t *testing.T) {
	st := openTestStore(t)
	p := addTaskWorktree(t, st, "backend", "P")
	c := addTaskWorktreeBy(t, st, "backend", "C", agentOf(p))
	d := addTaskWorktreeBy(t, st, "backend", "D", agentOf(c))
	kept := func() string {
		t.Helper()
		return rowsOf(t, st, `SELECT * FROM worktree WHERE id IN (?, ?) ORDER BY id`, c.ID, d.ID) + "\n" +
			rowsOf(t, st, `SELECT * FROM task_member WHERE task_id IN (?, ?) ORDER BY task_id`, c.TaskID, d.TaskID) + "\n" +
			rowsOf(t, st, `SELECT * FROM session WHERE id IN (?, ?) ORDER BY id`, c.TaskID, d.TaskID)
	}
	before := kept()
	if parentOf(t, st, c.TaskID) != string(p.TaskID) || parentOf(t, st, d.TaskID) != string(c.TaskID) {
		t.Fatalf("parents before: C's %q, D's %q; want P's, C's", parentOf(t, st, c.TaskID), parentOf(t, st, d.TaskID))
	}

	if err := deleteRecords(st, p); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, st, `SELECT COUNT(*) FROM task WHERE id = ?`, p.TaskID); n != 0 {
		t.Errorf("P is still there")
	}
	if got := parentOf(t, st, c.TaskID); got != "" {
		t.Errorf("C's parent = %q, want none", got)
	}
	if got := parentOf(t, st, d.TaskID); got != string(c.TaskID) {
		t.Errorf("D's parent = %q, want C's, %q", got, c.TaskID)
	}
	if after := kept(); after != before {
		t.Errorf("C's and D's worktree, member and session rows changed:\n%s\nwant\n%s", after, before)
	}
}

func TestRemovingTheLastWorktreeFreesThePortBlock(t *testing.T) {
	st := openTestStore(t)
	w := addTaskWorktree(t, st, "backend", "ENG-1")
	if _, err := setupruns.Begin(st, &setupruns.Target{ID: w.ID, TaskID: w.TaskID.Qid(), Label: w.Qualified(), Path: w.Path}); err != nil {
		t.Fatal(err)
	}
	if n := portBlocks(t, st, w.TaskID); n != 1 {
		t.Fatalf("%d port blocks after setup began, want 1", n)
	}
	if err := deleteRecords(st, w); err != nil {
		t.Fatal(err)
	}
	if n := portBlocks(t, st, w.TaskID); n != 0 {
		t.Errorf("%d port blocks left after the task's last worktree went, want 0", n)
	}
}

func TestRemovingOneOfTwoWorktreesKeepsThePortBlock(t *testing.T) {
	st := openTestStore(t)
	a := addTaskWorktree(t, st, "backend", "ENG-1")
	dir := filepath.Dir(a.Path)
	b := &task.Worktree{Name: "ENG-1", Repo: "github.com/acme/frontend", RepoName: "frontend", Path: filepath.Join(dir, "frontend")}
	if err := addRecords(st, b, dir, actor.Actor{Kind: actor.User}); err != nil {
		t.Fatal(err)
	}
	if _, err := setupruns.Begin(st, &setupruns.Target{ID: a.ID, TaskID: a.TaskID.Qid(), Label: a.Qualified(), Path: a.Path}); err != nil {
		t.Fatal(err)
	}
	if err := deleteRecords(st, a); err != nil {
		t.Fatal(err)
	}
	if n := portBlocks(t, st, a.TaskID); n != 1 {
		t.Errorf("%d port blocks after one of two worktrees went, want the task's 1", n)
	}
}

// setupRunCount counts a worktree's setup runs.
func setupRunCount(t *testing.T, st *sqlite.Store, worktreeID worktree.ID) int {
	t.Helper()
	var n int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM setup_run WHERE worktree_id = ?`, worktreeID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestRemovingAWorktreeDeletesItsSetupRuns(t *testing.T) {
	st := openTestStore(t)
	a := addTaskWorktree(t, st, "backend", "ENG-1")
	dir := filepath.Dir(a.Path)
	b := &task.Worktree{Name: "ENG-1", Repo: "github.com/acme/frontend", RepoName: "frontend", Path: filepath.Join(dir, "frontend")}
	if err := addRecords(st, b, dir, actor.Actor{Kind: actor.User}); err != nil {
		t.Fatal(err)
	}
	for _, w := range []*task.Worktree{a, b} {
		if _, err := setupruns.Begin(st, &setupruns.Target{ID: w.ID, TaskID: w.TaskID.Qid(), Label: w.Qualified(), Path: w.Path}); err != nil {
			t.Fatal(err)
		}
	}
	// Deleting the worktree row would cascade to its runs, so this fails the
	// remove unless the runs were deleted first, through runs.DeleteFor.
	if _, err := st.DB.Exec(`CREATE TRIGGER runs_left_behind BEFORE DELETE ON worktree
		WHEN EXISTS (SELECT 1 FROM setup_run WHERE worktree_id = OLD.id)
		BEGIN SELECT RAISE(ABORT, 'runs left behind'); END`); err != nil {
		t.Fatal(err)
	}
	if err := deleteRecords(st, a); err != nil {
		t.Fatal(err)
	}
	if n := setupRunCount(t, st, a.ID); n != 0 {
		t.Errorf("removed worktree has %d runs, want 0", n)
	}
	if n := setupRunCount(t, st, b.ID); n != 1 {
		t.Errorf("the other worktree has %d runs, want 1", n)
	}
}

func TestDeleteRecordsKeepsEverythingWhenAPartFails(t *testing.T) {
	st := openTestStore(t)
	w := addTaskWorktree(t, st, "backend", "ENG-1")
	if _, err := setupruns.Begin(st, &setupruns.Target{ID: w.ID, TaskID: w.TaskID.Qid(), Label: w.Qualified(), Path: w.Path}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`CREATE TRIGGER fail_session_delete BEFORE DELETE ON session
		BEGIN SELECT RAISE(ABORT, 'wisp-test-abort'); END`); err != nil {
		t.Fatal(err)
	}
	count := func(query string) int {
		t.Helper()
		var n int
		if err := st.DB.QueryRow(query, w.TaskID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	counts := func() [5]int {
		return [5]int{
			setupRunCount(t, st, w.ID),
			countRows(t, st, `SELECT COUNT(*) FROM task_member WHERE worktree_id = ?`, w.ID),
			countRows(t, st, `SELECT COUNT(*) FROM worktree WHERE id = ?`, w.ID),
			count(`SELECT COUNT(*) FROM task WHERE id = ?`),
			portBlocks(t, st, w.TaskID),
		}
	}
	before := counts()
	if before != [5]int{1, 1, 1, 1, 1} {
		t.Fatalf("setup: run, member, worktree, task, port block counts = %v", before)
	}
	err := deleteRecords(st, w)
	if err == nil || !strings.Contains(err.Error(), "wisp-test-abort") {
		t.Fatalf("deleteRecords error = %v, want the session delete's wisp-test-abort", err)
	}
	if after := counts(); after != before {
		t.Errorf("counts after the failure = %v, want %v", after, before)
	}
}

// tableCounts counts the rows of each table, in order.
func tableCounts(t *testing.T, st *sqlite.Store, tables ...string) map[string]int {
	t.Helper()
	out := map[string]int{}
	for _, table := range tables {
		out[table] = countRows(t, st, "SELECT COUNT(*) FROM "+table)
	}
	return out
}

func TestRemovingTheLastWorktreeDeletesEverythingInOneTransaction(t *testing.T) {
	st := openTestStore(t)
	w := addTaskWorktree(t, st, "backend", "ENG-1")
	runID, err := setupruns.Begin(st, &setupruns.Target{ID: w.ID, TaskID: w.TaskID.Qid(), Label: w.Qualified(), Path: w.Path})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`INSERT INTO status (setup_run_id, status, since) VALUES (?, 'working', ?)`, runID, sqlite.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := snapshot.Save(st, w.TaskID.Qid(), snapshot.Snapshot{Windows: []snapshot.Window{{Name: "backend:setup"}}}); err != nil {
		t.Fatal(err)
	}
	tables := []string{"setup_run", "status", "task_member", "worktree", "task", "session", "snapshot", "port_block"}
	for table, n := range tableCounts(t, st, tables...) {
		if n != 1 {
			t.Fatalf("setup: %d rows in %s, want 1", n, table)
		}
	}

	if err := deleteRecords(st, w); err != nil {
		t.Fatal(err)
	}
	for table, n := range tableCounts(t, st, tables...) {
		if n != 0 {
			t.Errorf("%d rows left in %s, want 0", n, table)
		}
	}
}

// When creating the worktree fails, wisp add undoes its records with
// deleteRecords: nothing of it is left.
func TestAddsRollbackLeavesNoMemberRow(t *testing.T) {
	st := openTestStore(t)
	w := addTaskWorktree(t, st, "backend", "ENG-1")
	if err := deleteRecords(st, w); err != nil {
		t.Fatal(err)
	}
	for table, n := range tableCounts(t, st, "task_member", "worktree", "task", "session") {
		if n != 0 {
			t.Errorf("%d rows left in %s, want 0", n, table)
		}
	}
}

// An agent may remove a worktree only from its own task, and only when the
// newest worktree_added event for that repo in the task was by an agent of
// the task (under whatever the task was called then).
func TestAgentMayRemoveOnlyWhatItsTaskAgentAdded(t *testing.T) {
	task1, task2 := qidtest.ID[qid.Task](1), qidtest.ID[qid.Task](2)
	agentOf := func(name string) actor.Actor { return actor.Actor{Kind: actor.Agent, Task: name} }
	added := func(id qid.Qid, name string, by actor.Actor, at time.Time) eventlog.Event {
		return eventlog.Event{At: at, Kind: eventlog.WorktreeAdded, Task: name, TaskID: id, Repo: "backend", Actor: by}
	}
	t0 := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name    string
		by      actor.Actor
		events  []eventlog.Event
		wantErr string // "" allows the removal
	}{
		{"its task's agent added it", agentOf("feat"),
			[]eventlog.Event{added(task1.Qid(), "feat", agentOf("feat"), t0)}, ""},
		{"you added it", agentOf("feat"),
			[]eventlog.Event{added(task1.Qid(), "feat", actor.Actor{Kind: actor.User}, t0)}, "its agent didn't add it"},
		{"you added it after the agent did", agentOf("feat"),
			[]eventlog.Event{added(task1.Qid(), "feat", agentOf("feat"), t0),
				added(task1.Qid(), "feat", actor.Actor{Kind: actor.User}, t0.Add(time.Hour))}, "its agent didn't add it"},
		{"another task's agent added it", agentOf("feat"),
			[]eventlog.Event{added(task1.Qid(), "feat", agentOf("other"), t0)}, "its agent didn't add it"},
		{"only another task has an add of the repo", agentOf("feat"),
			[]eventlog.Event{added(task2.Qid(), "other", agentOf("other"), t0)}, "its agent didn't add it"},
		{"the agent added it before the task was renamed", agentOf("feat"),
			[]eventlog.Event{added(task1.Qid(), "old-name", agentOf("old-name"), t0)}, ""},
		{"the agent is of another task", agentOf("other"),
			[]eventlog.Event{added(task1.Qid(), "feat", agentOf("feat"), t0)}, "another task's worktree"},
	} {
		st, err := sqlite.Open(filepath.Join(t.TempDir(), "wisp.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { st.Close() })
		for _, e := range c.events {
			if err := eventlog.Record(st.DB, e); err != nil {
				t.Fatal(err)
			}
		}
		tgt := target{
			Task:     &task.Task{ID: task1, Name: "feat"},
			Worktree: &task.Worktree{RepoName: "backend", TaskName: "feat", InTask: true},
		}
		err = agentMayRemove(st, c.by, tgt)
		if c.wantErr == "" && err != nil {
			t.Errorf("%s: refused: %v", c.name, err)
		}
		if c.wantErr != "" && (err == nil || !strings.Contains(err.Error(), c.wantErr)) {
			t.Errorf("%s: err = %v, want one mentioning %q", c.name, err, c.wantErr)
		}
	}
}
