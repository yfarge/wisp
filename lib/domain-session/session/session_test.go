package session

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/gateway/sqlite"
)

var (
	task1 = qid.Qid(qidtest.ID[qid.Task](1))
	task2 = qid.Qid(qidtest.ID[qid.Task](2))
)

func testStore(t *testing.T) *sqlite.Store {
	t.Helper()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "ws.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func TestCreateGivesTheSessionItsKeyAsItsID(t *testing.T) {
	st := testStore(t)
	id, err := Create(st.DB, task1, "ENG-1")
	if err != nil || id != task1 {
		t.Fatalf("Create = %q, %v; want T1", id, err)
	}
	got, err := Get(st, id)
	if err != nil || got != (Session{ID: task1, Key: task1, Name: "ENG-1"}) {
		t.Errorf("Get = %+v, %v", got, err)
	}
}

func TestCreateRefusesATakenTmuxName(t *testing.T) {
	st := testStore(t)
	if _, err := Create(st.DB, task1, "ENG-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := Create(st.DB, task2, "ENG-1"); err == nil || !strings.Contains(err.Error(), "ENG-1") {
		t.Errorf("a second session called ENG-1: %v, want it refused", err)
	}
	if all, _ := All(st); len(all) != 1 {
		t.Errorf("sessions = %+v, want only T1", all)
	}
}

func TestRenameChangesOnlyTheTmuxName(t *testing.T) {
	st := testStore(t)
	id, _ := Create(st.DB, task1, "ENG-1")
	if err := SetStopped(st.DB, id, true); err != nil {
		t.Fatal(err)
	}
	if err := Rename(st.DB, id, "ENG-2"); err != nil {
		t.Fatal(err)
	}
	if got, _ := Get(st, id); got != (Session{ID: task1, Key: task1, Name: "ENG-2", Stopped: true}) {
		t.Errorf("after the rename: %+v", got)
	}
	if err := Rename(st.DB, qid.Qid("none"), "ENG-3"); err == nil {
		t.Error("renaming a session that doesn't exist succeeded")
	}
}

func TestSetStoppedAndGet(t *testing.T) {
	st := testStore(t)
	id, _ := Create(st.DB, task1, "ENG-1")
	if got, _ := Get(st, id); got.Stopped {
		t.Error("a new session is stopped")
	}
	if err := SetStopped(st.DB, id, true); err != nil {
		t.Fatal(err)
	}
	if got, _ := Get(st, id); !got.Stopped {
		t.Error("not stopped after SetStopped(true)")
	}
	if err := SetStopped(st.DB, id, false); err != nil {
		t.Fatal(err)
	}
	if got, _ := Get(st, id); got.Stopped {
		t.Error("still stopped after SetStopped(false)")
	}
	if got, err := Get(st, qid.Qid("none")); err != nil || got != (Session{}) {
		t.Errorf("Get of no session = %+v, %v; want the zero Session", got, err)
	}
}

func TestDeleteTakesTheSnapshotWithIt(t *testing.T) {
	st := testStore(t)
	id, _ := Create(st.DB, task1, "ENG-1")
	keep, _ := Create(st.DB, task2, "ENG-2")
	for _, sid := range []qid.Qid{id, keep} {
		if _, err := st.DB.Exec(`INSERT INTO snapshot (session_id, layout, taken_at) VALUES (?, '{}', ?)`, sid, sqlite.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if err := Delete(st.DB, id); err != nil {
		t.Fatal(err)
	}
	if got, _ := Get(st, id); got.ID != "" {
		t.Errorf("the session is still there: %+v", got)
	}
	var n int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM snapshot WHERE session_id = ?`, id).Scan(&n); err != nil || n != 0 {
		t.Errorf("its snapshot is still there (%d, %v)", n, err)
	}
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM snapshot WHERE session_id = ?`, keep).Scan(&n); err != nil || n != 1 {
		t.Errorf("the other session's snapshot went too (%d, %v)", n, err)
	}
}

func TestNoSessionIsNotFound(t *testing.T) {
	st := testStore(t)
	err := SetStopped(st.DB, task1, true)
	if !errors.Is(err, ErrNoSession) {
		t.Fatalf("SetStopped of no session: %v, want ErrNoSession", err)
	}
	if got := errs.CodeOf(err); got != errs.NotFound {
		t.Errorf("CodeOf = %q, want not_found", got)
	}
	if want := "no session " + string(task1); err.Error() != want {
		t.Errorf("text = %q, want %q", err.Error(), want)
	}
}
