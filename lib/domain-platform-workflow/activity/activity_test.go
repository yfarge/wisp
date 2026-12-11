package activity

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"wisp/lib/common/errs"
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

// newRun inserts run n's row, which activities belong to. The run package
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

var at = time.Date(2026, 12, 11, 9, 0, 0, 123456789, time.UTC)

// A row with every column set, and one with every nullable column NULL,
// read back as what was written, by seq.
func TestForRunReadsTheRowsBySeq(t *testing.T) {
	st := openStore(t)
	run := newRun(t, st, 1)
	full := Row{Seq: 2, Name: "checkout:backend", Kind: Checked, Args: json.RawMessage(`{"repo":"backend"}`),
		State: Done, Attempts: 2, Output: json.RawMessage(`{"path":"/t/backend"}`), Error: "first try failed",
		StartedAt: at, FinishedAt: at.Add(time.Second)}
	bare := Row{Seq: 1, Name: "records", Kind: Local, State: Pending}
	if err := Insert(st.DB, run, []Row{full, bare}); err != nil {
		t.Fatal(err)
	}
	got, err := ForRun(st.DB, run)
	if err != nil {
		t.Fatal(err)
	}
	if want := []Row{bare, full}; !reflect.DeepEqual(got, want) {
		t.Errorf("ForRun = %+v, want %+v", got, want)
	}
	none, err := ForRun(st.DB, newRun(t, st, 2))
	if err != nil || len(none) != 0 {
		t.Errorf("ForRun(a run with none) = %+v, %v; want none", none, err)
	}
}

func TestForRunsGroupsByRun(t *testing.T) {
	st := openStore(t)
	a, b, c := newRun(t, st, 1), newRun(t, st, 2), newRun(t, st, 3)
	row := func(seq int) Row {
		return Row{Seq: seq, Name: fmt.Sprint("step", seq), Kind: Unchecked, State: Pending}
	}
	if err := Insert(st.DB, a, []Row{row(2), row(1)}); err != nil {
		t.Fatal(err)
	}
	if err := Insert(st.DB, b, []Row{row(1)}); err != nil {
		t.Fatal(err)
	}
	got, err := ForRuns(st.DB, []qid.Qid{a, b, c})
	if err != nil {
		t.Fatal(err)
	}
	want := map[qid.Qid][]Row{a: {row(1), row(2)}, b: {row(1)}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ForRuns = %+v, want %+v", got, want)
	}
	if none, err := ForRuns(st.DB, nil); err != nil || len(none) != 0 {
		t.Errorf("ForRuns(none) = %+v, %v; want none", none, err)
	}
}

// Set writes one row's state, attempts, output, error and times, and
// leaves its name, kind and args and every other row alone.
func TestSetWritesOneRow(t *testing.T) {
	st := openStore(t)
	run := newRun(t, st, 1)
	one := Row{Seq: 1, Name: "records", Kind: Local, Args: json.RawMessage(`{"a":1}`), State: Pending}
	two := Row{Seq: 2, Name: "checkout", Kind: Checked, State: Pending}
	if err := Insert(st.DB, run, []Row{one, two}); err != nil {
		t.Fatal(err)
	}
	set := Row{Seq: 1, Name: "ignored", Kind: Unchecked, State: Failed, Attempts: 3,
		Output: json.RawMessage(`"x"`), Error: "boom", StartedAt: at, FinishedAt: at.Add(time.Minute)}
	set1 := func(r Row) error {
		t.Helper()
		tx, err := st.DB.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }() // a no-op once committed
		if err := Set(tx, run, r); err != nil {
			return err
		}
		return tx.Commit()
	}
	if err := set1(set); err != nil {
		t.Fatal(err)
	}
	got, err := ForRun(st.DB, run)
	if err != nil {
		t.Fatal(err)
	}
	want := one
	want.State, want.Attempts, want.Output, want.Error = Failed, 3, set.Output, "boom"
	want.StartedAt, want.FinishedAt = set.StartedAt, set.FinishedAt
	if !reflect.DeepEqual(got, []Row{want, two}) {
		t.Errorf("after Set, rows = %+v, want %+v", got, []Row{want, two})
	}

	// Back to pending clears what a NULL holds.
	if err := set1(one); err != nil {
		t.Fatal(err)
	}
	if got, _ := ForRun(st.DB, run); !reflect.DeepEqual(got, []Row{one, two}) {
		t.Errorf("after setting it back, rows = %+v, want %+v", got, []Row{one, two})
	}

	// A seq the run hasn't is wisp's bug: coded internal, so it isn't
	// retried as an uncoded failure would be.
	err = set1(Row{Seq: 9, State: Done})
	var coded errs.Coded
	if !errors.As(err, &coded) || coded.ErrCode() != errs.Internal {
		t.Errorf("Set of a seq the run hasn't = %v, want a coded internal error", err)
	}
}
