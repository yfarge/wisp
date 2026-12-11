package subtasks_test

import (
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-task/members"
	"wisp/lib/domain-task/subtasks"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-task/task/tasktest"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/sqlite"
)

func id(n uint64) task.ID { return qidtest.ID[qid.Task](n) }

// The tree under test: P has C and E, C has D; U stands alone.
var p, c, d, e, u = id(1), id(2), id(3), id(4), id(5)

var tree = map[task.ID]task.ID{c: p, d: c, e: p}

func TestDescendantsWalksTheTree(t *testing.T) {
	for name, tc := range map[string]struct {
		got, want []task.ID
	}{
		"descendants of P": {subtasks.Descendants(tree, p), []task.ID{c, e, d}},
		"descendants of C": {subtasks.Descendants(tree, c), []task.ID{d}},
		"descendants of U": {subtasks.Descendants(tree, u), []task.ID{}},
		"children of P":    {subtasks.Children(tree, p), []task.ID{c, e}},
	} {
		// U's want is an empty slice, not nil: DeepEqual tells them apart.
		if !reflect.DeepEqual(tc.got, tc.want) {
			t.Errorf("%s = %#v; want %#v", name, tc.got, tc.want)
		}
	}
}

func TestDescendantsStopsOnACycle(t *testing.T) {
	a, b := id(10), id(11)
	cycle := map[task.ID]task.ID{a: b, b: a}
	done := make(chan []task.ID)
	go func() { done <- subtasks.Descendants(cycle, a) }()
	select {
	case got := <-done:
		if !reflect.DeepEqual(got, []task.ID{b}) {
			t.Errorf("Descendants(A) = %v; want [B]", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Descendants didn't return on a cycle")
	}
}

func testStore(t *testing.T) *sqlite.Store {
	t.Helper()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "ws.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// addTask makes the task called name under parent, with one worktree in it,
// and returns their ids.
func addTask(t *testing.T, st *sqlite.Store, name string, parent task.ID) (task.ID, worktree.ID) {
	t.Helper()
	at := time.Date(2026, 3, 12, 10, 0, 0, 0, time.UTC)
	taskID, err := tasktest.MakeTask(st, name, "/t/"+name, at, parent)
	if err != nil {
		t.Fatal(err)
	}
	w := worktree.Worktree{Name: name, Repo: "github.com/acme/backend", RepoName: "backend", Path: "/w/backend/" + name, CreatedAt: at}
	if err := worktree.Insert(st.DB, &w); err != nil {
		t.Fatal(err)
	}
	if err := members.Add(st.DB, taskID, w.ID); err != nil {
		t.Fatal(err)
	}
	return taskID, w.ID
}

func TestScopeIsTheTaskItsSubTasksAndTheirWorktrees(t *testing.T) {
	st := testStore(t)
	pID, pw := addTask(t, st, "P", "")
	cID, cw := addTask(t, st, "C", pID)
	eID, ew := addTask(t, st, "E", pID)
	dID, dw := addTask(t, st, "D", cID)
	addTask(t, st, "U", "")

	got, err := subtasks.Scope(st.DB, pID)
	if err != nil {
		t.Fatal(err)
	}
	// P, then its children in id order, then theirs. The ids are random, so
	// which of C and E comes first isn't fixed.
	first, second := cID, eID
	if second < first {
		first, second = second, first
	}
	want := []string{string(pID), string(first), string(second), string(dID)}
	if !reflect.DeepEqual(got.Tasks, want) {
		t.Errorf("Scope(P).Tasks = %v; want %v", got.Tasks, want)
	}
	gotW := map[string]bool{}
	for _, w := range got.Worktrees {
		gotW[w] = true
	}
	wantW := map[string]bool{string(pw): true, string(cw): true, string(ew): true, string(dw): true}
	if len(got.Worktrees) != 4 || !reflect.DeepEqual(gotW, wantW) {
		t.Errorf("Scope(P).Worktrees = %v; want exactly the members of P, C, E and D", got.Worktrees)
	}

	got, err = subtasks.Scope(st.DB, dID)
	if err != nil || !reflect.DeepEqual(got.Tasks, []string{string(dID)}) || !reflect.DeepEqual(got.Worktrees, []string{string(dw)}) {
		t.Errorf("Scope(D) = %+v, %v; want D and its worktree", got, err)
	}

	got, err = subtasks.Scope(st.DB, qid.NewOf[qid.Task](time.Now()))
	if err != nil || !reflect.DeepEqual(got, actor.Scope{}) {
		t.Errorf("Scope(unknown) = %+v, %v; want Scope{}", got, err)
	}
}

// A cycle in the parent links still gives each task and worktree once.
func TestScopeStopsOnACycle(t *testing.T) {
	st := testStore(t)
	aID, aw := addTask(t, st, "A", "")
	bID, bw := addTask(t, st, "B", aID)
	if _, err := st.DB.Exec(`UPDATE task SET parent_id = ? WHERE id = ?`, string(bID), string(aID)); err != nil {
		t.Fatal(err)
	}
	done := make(chan actor.Scope)
	go func() {
		got, err := subtasks.Scope(st.DB, aID)
		if err != nil {
			t.Error(err)
		}
		done <- got
	}()
	select {
	case got := <-done:
		wantW := []string{string(aw), string(bw)}
		if wantW[1] < wantW[0] {
			wantW[0], wantW[1] = wantW[1], wantW[0]
		}
		want := actor.Scope{Tasks: []string{string(aID), string(bID)}, Worktrees: wantW}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("Scope(A) = %+v; want %+v", got, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Scope didn't return on a cycle")
	}
}
