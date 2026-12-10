package members

import (
	"maps"
	"path/filepath"
	"slices"
	"testing"

	"wisp/lib/gateway/sqlite"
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
	for _, id := range []string{"a", "b"} {
		if _, err := st.DB.Exec("INSERT INTO task (id, name, folder, created_at) VALUES (?, ?, ?, ?)",
			id, "task-"+id, "/tasks/"+id, sqlite.Now()); err != nil {
			t.Fatal(err)
		}
	}
	// worktree.task_id is NOT NULL until migration 15; task_member is
	// what these tests read.
	for _, id := range []string{"w1", "w2", "w3"} {
		if _, err := st.DB.Exec(`INSERT INTO worktree (id, task_id, repo, repo_name, name, path, created_at)
			VALUES (?, 'a', 'github.com/acme/backend', 'backend', ?, ?, ?)`, id, id, "/tasks/"+id, sqlite.Now()); err != nil {
			t.Fatal(err)
		}
	}
	return st
}

func mustAdd(t *testing.T, st *sqlite.Store, taskID, worktreeID string) {
	t.Helper()
	if err := Add(st.DB, taskID, worktreeID); err != nil {
		t.Fatalf("Add(%s, %s): %v", taskID, worktreeID, err)
	}
}

func TestAddAndWorktreesOf(t *testing.T) {
	st := testStore(t)
	mustAdd(t, st, "a", "w1")
	mustAdd(t, st, "a", "w2")
	mustAdd(t, st, "b", "w3")

	ids, err := WorktreesOf(st.DB, "a")
	slices.Sort(ids)
	if err != nil || !slices.Equal(ids, []string{"w1", "w2"}) {
		t.Errorf("WorktreesOf(a) = %v, %v; want [w1 w2]", ids, err)
	}
	if got, err := TaskOf(st.DB, "w3"); err != nil || got != "b" {
		t.Errorf("TaskOf(w3) = %q, %v; want b", got, err)
	}
	if got, err := TaskOf(st.DB, "nope"); err != nil || got != "" {
		t.Errorf("TaskOf(nope) = %q, %v; want empty", got, err)
	}
	if ids, err := WorktreesOf(st.DB, "nope"); err != nil || len(ids) != 0 {
		t.Errorf("WorktreesOf(nope) = %v, %v; want none", ids, err)
	}
}

func TestAWorktreeIsInOneTask(t *testing.T) {
	st := testStore(t)
	mustAdd(t, st, "a", "w1")
	if err := Add(st.DB, "b", "w1"); err == nil {
		t.Error("a second Add for w1 succeeded")
	}
	if got, _ := TaskOf(st.DB, "w1"); got != "a" {
		t.Errorf("TaskOf(w1) = %q, want a", got)
	}
}

func TestRemoveWithoutARowIsFine(t *testing.T) {
	st := testStore(t)
	mustAdd(t, st, "a", "w1")
	mustAdd(t, st, "a", "w2")
	if err := Remove(st.DB, "w3"); err != nil {
		t.Errorf("Remove(w3), in no task: %v", err)
	}
	if err := Remove(st.DB, "w1"); err != nil {
		t.Fatal(err)
	}
	if ids, err := WorktreesOf(st.DB, "a"); err != nil || !slices.Equal(ids, []string{"w2"}) {
		t.Errorf("WorktreesOf(a) after Remove(w1) = %v, %v; want [w2]", ids, err)
	}
}

func TestAllMapsWorktreesToTasks(t *testing.T) {
	st := testStore(t)
	mustAdd(t, st, "a", "w1")
	mustAdd(t, st, "b", "w3")
	got, err := All(st.DB)
	want := map[string]string{"w1": "a", "w3": "b"}
	if err != nil || !maps.Equal(got, want) {
		t.Errorf("All = %v, %v; want %v", got, err, want)
	}
}
