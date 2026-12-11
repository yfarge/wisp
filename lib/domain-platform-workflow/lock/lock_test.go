package lock

import (
	"fmt"
	"path/filepath"
	"testing"

	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/gateway/sqlite"
)

func openStore(t *testing.T) *sqlite.Store {
	t.Helper()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// newRun inserts run n's row, which a lock belongs to. The run package
// owns the table; this writes the columns it needs by hand.
func newRun(t *testing.T, st *sqlite.Store, n uint64) qid.Qid {
	t.Helper()
	id := qidtest.ID[qid.Run](n)
	_, err := st.DB.Exec(fmt.Sprintf(`INSERT INTO workflow_run (id, display_id, workflow, version, task_id, task, caller, state, started_at, updated_at)
		VALUES ('%s', '%s', 'add', 1, '%s', 'T', '{"kind":"user"}', 'running', '%s', '%s')`,
		id, id.DisplayID(), qidtest.ID[qid.Task](n), sqlite.Now(), sqlite.Now()))
	if err != nil {
		t.Fatal(err)
	}
	return id.Qid()
}

func TestTakeGivesAKeyToOneRun(t *testing.T) {
	st := openStore(t)
	a, b := newRun(t, st, 1), newRun(t, st, 2)
	key := string(qidtest.ID[qid.Task](1))

	take := func(run qid.Qid, want qid.Qid) {
		t.Helper()
		holder, err := Take(st.DB, key, run)
		if err != nil || holder != want {
			t.Errorf("Take(%s) = %q, %v; want holder %q", run, holder, err, want)
		}
	}
	take(a, "")
	take(b, a)
	take(a, "") // the run that has it has it still

	if err := Release(st.DB, b); err != nil { // b has none: nothing changes
		t.Fatal(err)
	}
	take(b, a)
	if err := Release(st.DB, a); err != nil {
		t.Fatal(err)
	}
	take(b, "")
	take(a, b)
}

// A run holds one key at most.
func TestARunHoldsOneKey(t *testing.T) {
	st := openStore(t)
	a := newRun(t, st, 1)
	if _, err := Take(st.DB, string(qidtest.ID[qid.Task](1)), a); err != nil {
		t.Fatal(err)
	}
	if _, err := Take(st.DB, string(qidtest.ID[qid.Task](2)), a); err == nil {
		t.Error("a second key for the same run was taken, want an error")
	}
}

// Holder reads who holds a key, without taking it.
func TestHolderReadsWhoHoldsAKey(t *testing.T) {
	st := openStore(t)
	a := newRun(t, st, 1)
	key := string(qidtest.ID[qid.Task](1))
	if h, err := Holder(st.DB, key); err != nil || h != "" {
		t.Errorf("Holder(a free key) = %q, %v; want none", h, err)
	}
	if _, err := Take(st.DB, key, a); err != nil {
		t.Fatal(err)
	}
	if h, err := Holder(st.DB, key); err != nil || h != a {
		t.Errorf("Holder = %q, %v; want %s", h, err, a)
	}
}
