package command

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	policycheck "wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-session/snapshot"
	setupruns "wisp/lib/domain-setup/runs"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/sqlite"
)

// asUser is the context of the user, the caller remove's services check.
var asUser = actor.With(context.Background(), actor.Actor{Kind: actor.User})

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
	if err := recordAdd(st, w, dir, by, ""); err != nil {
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

	if err := deleteRecords(asUser, st, p); err != nil {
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
	if err := deleteRecords(asUser, st, w); err != nil {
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
	if err := recordAdd(st, b, dir, actor.Actor{Kind: actor.User}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := setupruns.Begin(st, &setupruns.Target{ID: a.ID, TaskID: a.TaskID.Qid(), Label: a.Qualified(), Path: a.Path}); err != nil {
		t.Fatal(err)
	}
	if err := deleteRecords(asUser, st, a); err != nil {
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
	if err := recordAdd(st, b, dir, actor.Actor{Kind: actor.User}, ""); err != nil {
		t.Fatal(err)
	}
	for _, w := range []*task.Worktree{a, b} {
		if _, err := setupruns.Begin(st, &setupruns.Target{ID: w.ID, TaskID: w.TaskID.Qid(), Label: w.Qualified(), Path: w.Path}); err != nil {
			t.Fatal(err)
		}
	}
	// Deleting the worktree row would cascade to its runs, so this fails the
	// remove unless the runs were deleted first, through runs.DeleteRunsFor.
	if _, err := st.DB.Exec(`CREATE TRIGGER runs_left_behind BEFORE DELETE ON worktree
		WHEN EXISTS (SELECT 1 FROM setup_run WHERE worktree_id = OLD.id)
		BEGIN SELECT RAISE(ABORT, 'runs left behind'); END`); err != nil {
		t.Fatal(err)
	}
	if err := deleteRecords(asUser, st, a); err != nil {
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
	err := deleteRecords(asUser, st, w)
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

	if err := deleteRecords(asUser, st, w); err != nil {
		t.Fatal(err)
	}
	for table, n := range tableCounts(t, st, tables...) {
		if n != 0 {
			t.Errorf("%d rows left in %s, want 0", n, table)
		}
	}
}

// Removing an add's only worktree leaves nothing of it.
func TestAddsRollbackLeavesNoMemberRow(t *testing.T) {
	st := openTestStore(t)
	w := addTaskWorktree(t, st, "backend", "ENG-1")
	if err := deleteRecords(asUser, st, w); err != nil {
		t.Fatal(err)
	}
	for table, n := range tableCounts(t, st, "task_member", "worktree", "task", "session") {
		if n != 0 {
			t.Errorf("%d rows left in %s, want 0", n, table)
		}
	}
}

// An agent may remove a worktree of its own task only when its task's
// agents added it, as added_by says; one of a sub task whoever added it;
// and nothing outside its scope. Migration 17 gave each older worktree the
// added_by of its newest worktree_added event, renamed tasks and the user
// adding a repo again included (lib/gateway/sqlite's
// TestMigration17RecordsWhoAddedEachWorktree), so these cases are what
// the old event rule decided for it.
func TestAnAgentRemovesOnlyWhatItsTasksAgentsAdded(t *testing.T) {
	feat, other, sub := qidtest.ID[qid.Task](1), qidtest.ID[qid.Task](2), qidtest.ID[qid.Task](3)
	scope := actor.Scope{Tasks: []string{string(feat), string(sub)}}
	agentOf := actor.Actor{Kind: actor.Agent, Task: "feat", TaskID: string(feat), Scope: scope}
	byAgentOf := func(id task.ID) worktree.AddedBy { return worktree.AddedBy{Kind: actor.Agent, TaskID: string(id)} }
	const notAdded, outside = "their task's agents didn't add it", "it's outside their task and its sub tasks"
	for _, c := range []struct {
		name    string
		by      actor.Actor
		in      task.ID
		addedBy worktree.AddedBy
		wantErr string // "" allows the removal
	}{
		{"its task's agent added it", agentOf, feat, byAgentOf(feat), ""},
		// A worktree added since 3f-1 records the acting task's id, whatever
		// its session is called in tmux; the old rule compared names, and
		// refused this one.
		{"its task's agent added it, its session named otherwise", actor.Actor{Kind: actor.Agent, Task: "renamed-in-tmux", TaskID: string(feat), Scope: scope},
			feat, byAgentOf(feat), ""},
		{"you added it", agentOf, feat, worktree.AddedBy{Kind: actor.User}, notAdded},
		{"another task's agent added it", agentOf, feat, byAgentOf(other), notAdded},
		{"an agent of a task not known added it", agentOf, feat, worktree.AddedBy{Kind: actor.Agent}, notAdded},
		{"who added it isn't known", agentOf, feat, worktree.AddedBy{}, notAdded},
		{"it's in a sub task, which you added", agentOf, sub, worktree.AddedBy{Kind: actor.User}, ""},
		{"it's in another task, which its agent added", agentOf, other, byAgentOf(other), outside},
		{"the agent is of another task", actor.Actor{Kind: actor.Agent, Task: "other", TaskID: string(other), Scope: actor.Scope{Tasks: []string{string(other)}}},
			feat, byAgentOf(feat), outside},
		{"the agent has no task", actor.Actor{Kind: actor.Agent}, feat, byAgentOf(feat), outside},
	} {
		w := &task.Worktree{ID: qidtest.ID[qid.Worktree](9), TaskID: c.in, RepoName: "backend", InTask: true, AddedBy: c.addedBy}
		err := policycheck.CheckActor(c.by, "worktree", "remove", worktreeFacts(w))
		if c.wantErr == "" && err != nil {
			t.Errorf("%s: refused: %v", c.name, err)
		}
		if c.wantErr != "" && (err == nil || !strings.Contains(err.Error(), c.wantErr)) {
			t.Errorf("%s: err = %v, want one saying %q", c.name, err, c.wantErr)
		}
	}
}

// _cleanup removes its worktrees in turn and stops at the first that
// fails, telling the tmux clients, since nobody watches its log.
func TestRemoveEachStopsAtTheFirstFailureAndTellsTmux(t *testing.T) {
	isolatedState(t)
	ids := []worktree.ID{"a", "b", "c"}
	names := map[worktree.ID]string{"a": "A", "b": "B", "c": "C"}
	var removed []worktree.ID
	var told []string
	err := removeEach(ids, names, func(id worktree.ID) error {
		removed = append(removed, id)
		if id == "b" {
			return errors.New("boom")
		}
		return nil
	}, func(m string) { told = append(told, m) })
	if !slices.Equal(removed, []worktree.ID{"a", "b"}) {
		t.Errorf("removed %v, want [a b]", removed)
	}
	want := "wisp: couldn't remove B: boom (log: " + cleanupLog() + ")"
	if !slices.Equal(told, []string{want}) {
		t.Errorf("told %q, want [%q]", told, want)
	}
	if err == nil || err.Error() != "boom" {
		t.Errorf("error %v, want boom", err)
	}
}

func TestRemoveEachTellsNothingWhenAllGo(t *testing.T) {
	isolatedState(t)
	ids := []worktree.ID{"a", "b"}
	var removed []worktree.ID
	var told []string
	err := removeEach(ids, map[worktree.ID]string{"a": "A", "b": "B"}, func(id worktree.ID) error {
		removed = append(removed, id)
		return nil
	}, func(m string) { told = append(told, m) })
	if err != nil || len(told) != 0 || !slices.Equal(removed, ids) {
		t.Errorf("error %v, told %q, removed %v; want nil, nothing, [a b]", err, told, removed)
	}
}

// A worktree _cleanup is given that has no record is not found.
func TestCleanupOfAnUnknownWorktreeIsNotFound(t *testing.T) {
	isolatedState(t)
	cfg, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	id := qidtest.ID[qid.Worktree](7)
	codeErr(t, cleanup(cfg, id, removeFlags{}, actor.Actor{Kind: actor.User}), errs.NotFound, "no worktree "+string(id))
}

// cleanup checks the policy before it runs teardown, so a remove the
// services would refuse leaves nothing half done. P's agent may not remove
// a worktree you added to P, nor P's last worktree, though its agent added
// it, since that removes P: either way, teardown doesn't run and the
// worktree stays.
func TestARefusedCleanupRunsNoTeardown(t *testing.T) {
	for _, c := range []struct {
		name  string
		repos []string
		by    func(p *task.Worktree) actor.Actor // who added the worktrees
		want  string
	}{
		{"a worktree you added", []string{"backend", "frontend"}, func(*task.Worktree) actor.Actor { return actor.Actor{Kind: actor.User} },
			"agents can't remove that worktree: their task's agents didn't add it; ask the user"},
		{"its task's last worktree", []string{"backend"}, nil,
			"agents can't remove a whole task, or its last worktree: it deletes the task its agents work in; ask the user"},
	} {
		t.Run(c.name, func(t *testing.T) {
			home := isolatedState(t, `teardown = ["touch $HOME/torn-down"]`)
			cfg, err := loadConfig()
			if err != nil {
				t.Fatal(err)
			}
			st, err := openStore()
			if err != nil {
				t.Fatal(err)
			}
			folder := filepath.Join(home, "tasks", "P")
			var p *task.Worktree
			for _, repo := range c.repos {
				w := &task.Worktree{Name: "P", Repo: "github.com/acme/" + repo, RepoName: repo, Path: filepath.Join(folder, repo)}
				if err := recordAdd(st, w, folder, actor.Actor{Kind: actor.User}, ""); err != nil {
					t.Fatal(err)
				}
				if err := os.MkdirAll(w.Path, 0o755); err != nil {
					t.Fatal(err)
				}
				if p == nil {
					p = w
				}
			}
			agent := actor.Actor{Kind: actor.Agent, TaskID: string(p.TaskID), Scope: actor.Scope{Tasks: []string{string(p.TaskID)}}}
			if c.by == nil { // P's agent added it
				if _, err := st.DB.Exec(`UPDATE worktree SET added_by = json_object('kind', 'agent', 'task_id', ?) WHERE id = ?`,
					string(p.TaskID), string(p.ID)); err != nil {
					t.Fatal(err)
				}
			}
			st.Close()

			err = cleanup(cfg, p.ID, removeFlags{}, agent)
			if err == nil || err.Error() != c.want {
				t.Errorf("cleanup = %v, want %q", err, c.want)
			}
			if exists(filepath.Join(home, "torn-down")) {
				t.Error("teardown ran for a refused remove")
			}
			if !exists(p.Path) {
				t.Error("the worktree's folder went")
			}
		})
	}
}
