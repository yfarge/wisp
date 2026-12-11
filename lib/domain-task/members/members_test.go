package members

import (
	"maps"
	"path/filepath"
	"slices"
	"testing"

	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/sqlite"
)

var (
	taskA = qidtest.ID[qid.Task](1)
	taskB = qidtest.ID[qid.Task](2)
	w1    = qidtest.ID[qid.Worktree](1)
	w2    = qidtest.ID[qid.Worktree](2)
	w3    = qidtest.ID[qid.Worktree](3)
)

// testStore opens a database holding tasks a and b, and worktrees w1, w2
// and w3, none of them in a task yet.
func testStore(t *testing.T) *sqlite.Store {
	t.Helper()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "ws.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	for _, c := range []struct {
		id   qid.Of[qid.Task]
		name string
	}{{taskA, "task-a"}, {taskB, "task-b"}} {
		if _, err := st.DB.Exec("INSERT INTO task (id, display_id, name, folder, created_at) VALUES (?, ?, ?, ?, ?)",
			string(c.id), c.id.DisplayID(), c.name, "/tasks/"+c.name, sqlite.Now()); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		id   worktree.ID
		name string
	}{{w1, "w1"}, {w2, "w2"}, {w3, "w3"}} {
		if _, err := st.DB.Exec(`INSERT INTO worktree (id, display_id, repo, repo_name, name, path, created_at)
			VALUES (?, ?, 'github.com/acme/backend', 'backend', ?, ?, ?)`, string(c.id), c.id.DisplayID(), c.name, "/tasks/"+c.name, sqlite.Now()); err != nil {
			t.Fatal(err)
		}
	}
	return st
}

func mustAdd(t *testing.T, st *sqlite.Store, taskID qid.Of[qid.Task], worktreeID worktree.ID) {
	t.Helper()
	if err := Add(st.DB, taskID, worktreeID); err != nil {
		t.Fatalf("Add(%s, %s): %v", taskID, worktreeID, err)
	}
}

func TestAddAndWorktreesOf(t *testing.T) {
	st := testStore(t)
	mustAdd(t, st, taskA, w1)
	mustAdd(t, st, taskA, w2)
	mustAdd(t, st, taskB, w3)

	ids, err := WorktreesOf(st.DB, taskA)
	slices.Sort(ids)
	if err != nil || !slices.Equal(ids, []worktree.ID{w1, w2}) {
		t.Errorf("WorktreesOf(a) = %v, %v; want [w1 w2]", ids, err)
	}
	if got, err := TaskOf(st.DB, w3); err != nil || got != taskB {
		t.Errorf("TaskOf(w3) = %q, %v; want b", got, err)
	}
	if got, err := TaskOf(st.DB, qidtest.ID[qid.Worktree](9)); err != nil || got != "" {
		t.Errorf("TaskOf(nope) = %q, %v; want empty", got, err)
	}
	if ids, err := WorktreesOf(st.DB, qidtest.ID[qid.Task](9)); err != nil || len(ids) != 0 {
		t.Errorf("WorktreesOf(nope) = %v, %v; want none", ids, err)
	}
}

func TestAWorktreeIsInOneTask(t *testing.T) {
	st := testStore(t)
	mustAdd(t, st, taskA, w1)
	if err := Add(st.DB, taskB, w1); err == nil {
		t.Error("a second Add for w1 succeeded")
	}
	if got, _ := TaskOf(st.DB, w1); got != taskA {
		t.Errorf("TaskOf(w1) = %q, want a", got)
	}
}

func TestRemoveWithoutARowIsFine(t *testing.T) {
	st := testStore(t)
	mustAdd(t, st, taskA, w1)
	mustAdd(t, st, taskA, w2)
	if err := Remove(st.DB, w3); err != nil {
		t.Errorf("Remove(w3), in no task: %v", err)
	}
	if err := Remove(st.DB, w1); err != nil {
		t.Fatal(err)
	}
	if ids, err := WorktreesOf(st.DB, taskA); err != nil || !slices.Equal(ids, []worktree.ID{w2}) {
		t.Errorf("WorktreesOf(a) after Remove(w1) = %v, %v; want [w2]", ids, err)
	}
}

func TestAllMapsWorktreesToTasks(t *testing.T) {
	st := testStore(t)
	mustAdd(t, st, taskA, w1)
	mustAdd(t, st, taskB, w3)
	got, err := All(st.DB)
	want := map[worktree.ID]qid.Of[qid.Task]{w1: taskA, w3: taskB}
	if err != nil || !maps.Equal(got, want) {
		t.Errorf("All = %v, %v; want %v", got, err, want)
	}
}
