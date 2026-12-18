package worktree

import (
	"strings"
	"testing"
	"time"

	"wisp/lib/common/qid"
)

func TestInsertGivesAnIDAndRefusesATakenName(t *testing.T) {
	st := testStore(t)
	w := mustInsert(t, st, newWorktree("backend", "cache-tab"))
	id, err := qid.ParseOf[qid.Worktree](string(w.ID))
	if err != nil {
		t.Fatal(err)
	}
	var display string
	if err := st.DB.QueryRow("SELECT display_id FROM worktree WHERE id = ?", string(w.ID)).Scan(&display); err != nil || display != id.DisplayID() {
		t.Errorf("display_id = %q, %v; want the qid's, %q", display, err, id.DisplayID())
	}
	if want := w.CreatedAt.Truncate(time.Millisecond); !id.Qid().Time().Equal(want) {
		t.Errorf("the qid's time = %v, want created_at's millisecond, %v", id.Qid().Time(), want)
	}
	if got := mustResolve(t, st, "backend/cache-tab"); got != *w {
		t.Errorf("Resolve after Insert = %+v, want %+v", got, *w)
	}

	err = Insert(st.DB, newWorktree("backend", "cache-tab"))
	if err == nil || !strings.Contains(err.Error(), "worktree 'backend/cache-tab' already exists") {
		t.Errorf("second Insert of backend/cache-tab = %v, want 'worktree 'backend/cache-tab' already exists'", err)
	}
	if err := Insert(st.DB, newWorktree("frontend", "cache-tab")); err != nil {
		t.Errorf("Insert of frontend/cache-tab: %v", err)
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

	if err := SetArchived(st.DB, []ID{a.ID, b.ID}, true); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{"backend/a": true, "frontend/a": true, "backend/c": false} {
		if got := mustResolve(t, st, name); got.Archived != want {
			t.Errorf("%s archived = %v, want %v", name, got.Archived, want)
		}
	}

	if err := SetArchived(st.DB, []ID{a.ID}, false); err != nil {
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
	if err := Touch(st.DB, []ID{w.ID}, t1); err != nil {
		t.Fatal(err)
	}
	if err := Touch(st.DB, []ID{w.ID}, t1.Add(-time.Hour)); err != nil { // an older report changes nothing
		t.Fatal(err)
	}
	if got := mustResolve(t, st, "backend/a"); !got.LastActivity.Equal(t1) {
		t.Errorf("LastActivity = %v, want %v", got.LastActivity, t1)
	}
	if got := mustResolve(t, st, "backend/b"); !got.LastActivity.IsZero() {
		t.Errorf("a worktree not named has LastActivity %v, want none", got.LastActivity)
	}
}

func TestTouchWithTwoIDsAndNone(t *testing.T) {
	st := testStore(t)
	a := mustInsert(t, st, newWorktree("backend", "a"))
	b := mustInsert(t, st, newWorktree("backend", "b"))
	c := mustInsert(t, st, newWorktree("backend", "c"))
	t1 := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Hour)

	if err := Touch(st.DB, []ID{a.ID, b.ID}, t1); err != nil {
		t.Fatal(err)
	}
	// An older time reaches neither worktree: the repeated :at in the query
	// must bind to the same value after the id list as before it.
	if err := Touch(st.DB, []ID{a.ID, b.ID}, t1.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]time.Time{"backend/a": t1, "backend/b": t1, "backend/c": {}} {
		if got := mustResolve(t, st, name); !got.LastActivity.Equal(want) {
			t.Errorf("%s LastActivity = %v, want %v", name, got.LastActivity, want)
		}
	}
	// A newer time reaches both.
	if err := Touch(st.DB, []ID{a.ID, b.ID}, t2); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]time.Time{"backend/a": t2, "backend/b": t2, "backend/c": {}} {
		if got := mustResolve(t, st, name); !got.LastActivity.Equal(want) {
			t.Errorf("after a newer time: %s LastActivity = %v, want %v", name, got.LastActivity, want)
		}
	}

	if err := Touch(st.DB, nil, t2); err != nil {
		t.Errorf("Touch with no ids = %v, want nil", err)
	}
	if got := mustResolve(t, st, "backend/c"); !got.LastActivity.IsZero() || c.ID == "" {
		t.Errorf("Touch with no ids changed backend/c to %v", got.LastActivity)
	}
}

func TestSetArchivedWithNoIDsChangesNothing(t *testing.T) {
	st := testStore(t)
	mustInsert(t, st, newWorktree("backend", "a"))
	if err := SetArchived(st.DB, nil, true); err != nil {
		t.Errorf("SetArchived with no ids = %v, want nil", err)
	}
	if got := mustResolve(t, st, "backend/a"); got.Archived {
		t.Error("SetArchived with no ids archived backend/a")
	}
}
