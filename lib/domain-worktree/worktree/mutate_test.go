package worktree

import (
	"strings"
	"testing"
	"time"
)

func TestInsertGivesAnIDAndRefusesATakenName(t *testing.T) {
	st := testStore(t)
	w := mustInsert(t, st, newWorktree("backend", "ENG-1"))
	if len(w.ID) != 8 {
		t.Fatalf("id = %q, want 8 characters", w.ID)
	}
	if got := mustResolve(t, st, "backend/ENG-1"); got != *w {
		t.Errorf("Resolve after Insert = %+v, want %+v", got, *w)
	}

	err := Insert(st.DB, newWorktree("backend", "ENG-1"), legacyTask(t, st))
	if err == nil || !strings.Contains(err.Error(), "worktree 'backend/ENG-1' already exists") {
		t.Errorf("second Insert of backend/ENG-1 = %v, want 'worktree 'backend/ENG-1' already exists'", err)
	}
	if err := Insert(st.DB, newWorktree("frontend", "ENG-1"), legacyTask(t, st)); err != nil {
		t.Errorf("Insert of frontend/ENG-1: %v", err)
	}
}

func TestDeleteRemovesOnlyThatWorktree(t *testing.T) {
	st := testStore(t)
	w := mustInsert(t, st, newWorktree("backend", "a"))
	other := mustInsert(t, st, newWorktree("backend", "b"))

	if err := Delete(st.DB, w.ID); err != nil {
		t.Fatal(err)
	}
	if recorded, err := Recorded(st.DB, w.Repo, w.Name); err != nil || recorded {
		t.Errorf("Recorded(backend/a) after Delete = %v, %v; want false", recorded, err)
	}
	if recorded, err := Recorded(st.DB, other.Repo, other.Name); err != nil || !recorded {
		t.Errorf("Recorded(backend/b) after deleting backend/a = %v, %v; want true", recorded, err)
	}
}

func TestSetPlaceChangesNameAndPath(t *testing.T) {
	st := testStore(t)
	w := mustInsert(t, st, newWorktree("backend", "old"))
	other := mustInsert(t, st, newWorktree("frontend", "old"))

	if err := SetPlace(st.DB, w.ID, "new", "/tmp/tasks/new/backend"); err != nil {
		t.Fatal(err)
	}
	got := mustResolve(t, st, "backend/new")
	if got.ID != w.ID || got.Name != "new" || got.Path != "/tmp/tasks/new/backend" {
		t.Errorf("after SetPlace = %+v, want %s named new at /tmp/tasks/new/backend", got, w.ID)
	}
	if got := mustResolve(t, st, "frontend/old"); got != *other {
		t.Errorf("a worktree not named changed: %+v, want %+v", got, *other)
	}
}

func TestSetArchivedChangesOnlyTheNamedWorktrees(t *testing.T) {
	st := testStore(t)
	a := mustInsert(t, st, newWorktree("backend", "a"))
	b := mustInsert(t, st, newWorktree("frontend", "a"))
	mustInsert(t, st, newWorktree("backend", "c"))

	if err := SetArchived(st.DB, []string{a.ID, b.ID}, true); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{"backend/a": true, "frontend/a": true, "backend/c": false} {
		if got := mustResolve(t, st, name); got.Archived != want {
			t.Errorf("%s archived = %v, want %v", name, got.Archived, want)
		}
	}

	if err := SetArchived(st.DB, []string{a.ID}, false); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{"backend/a": false, "frontend/a": true, "backend/c": false} {
		if got := mustResolve(t, st, name); got.Archived != want {
			t.Errorf("after bringing back backend/a: %s archived = %v, want %v", name, got.Archived, want)
		}
	}
}

func TestTouchKeepsTheLatestActivity(t *testing.T) {
	st := testStore(t)
	w := mustInsert(t, st, newWorktree("backend", "a"))
	mustInsert(t, st, newWorktree("backend", "b"))
	t1 := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	if err := Touch(st.DB, []string{w.ID}, t1); err != nil {
		t.Fatal(err)
	}
	if err := Touch(st.DB, []string{w.ID}, t1.Add(-time.Hour)); err != nil { // an older report changes nothing
		t.Fatal(err)
	}
	if got := mustResolve(t, st, "backend/a"); !got.LastActivity.Equal(t1) {
		t.Errorf("LastActivity = %v, want %v", got.LastActivity, t1)
	}
	if got := mustResolve(t, st, "backend/b"); !got.LastActivity.IsZero() {
		t.Errorf("a worktree not named has LastActivity %v, want none", got.LastActivity)
	}
}
