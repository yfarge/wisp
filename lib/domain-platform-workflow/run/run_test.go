package run

import (
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-platform-workflow/activity"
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

var at = time.Date(2026, 12, 11, 9, 0, 0, 123456789, time.UTC)

// newRun is run n of task n, running, started minutes after at, with no
// activities.
func newRun(n uint64, minutes int) Run {
	id := qidtest.ID[qid.Run](n)
	return Run{
		ID: id, DisplayID: id.DisplayID(), Workflow: "add", Version: 1,
		TaskID: qidtest.ID[qid.Task](n).Qid(), Task: "T", Caller: actor.Actor{Kind: actor.User},
		State: Running, StartedAt: at.Add(time.Duration(minutes) * time.Minute), UpdatedAt: at.Add(time.Duration(minutes) * time.Minute),
	}
}

func insert(t *testing.T, st *sqlite.Store, runs ...Run) {
	t.Helper()
	for _, r := range runs {
		if err := Insert(st.DB, r); err != nil {
			t.Fatal(err)
		}
	}
}

// A run with every column set, and one with every nullable column NULL,
// read back as what was written. The caller's scope isn't stored.
func TestARunReadsBackAsWritten(t *testing.T) {
	st := openStore(t)
	full := newRun(1, 0)
	full.Input = json.RawMessage(`{"name":"T"}`)
	full.Caller = actor.Actor{Kind: actor.Agent, Task: "P", TaskID: string(qidtest.ID[qid.Task](9)), Pane: string(qidtest.ID[qid.Pane](1)),
		AgentID: string(qidtest.ID[qid.Agent](3)), Scope: actor.Scope{Tasks: []string{"x"}}}
	full.Env = []string{"PATH=/bin", "HOME=/h"}
	full.State, full.Pivot, full.ParkedSeq, full.Reason, full.Error = Failed, 2, 2, "couldn't tell", "boom"
	full.Owner = Owner{PID: 42, Started: "Fri Dec 11 09:00:00 2026"}
	full.Epoch, full.Cancel, full.Undo, full.MakesTask = 3, true, true, true
	full.UpdatedAt, full.EndedAt = at.Add(time.Minute), at.Add(2*time.Minute)
	full.Activities = []activity.Row{
		{Seq: 1, Name: "records", Kind: activity.Local, State: activity.Done, FinishedAt: at},
		{Seq: 2, Name: "checkout:backend", Kind: activity.Checked, Args: json.RawMessage(`{"repo":"backend"}`), State: activity.Started, StartedAt: at},
	}
	bare := newRun(2, 1)
	insert(t, st, full, bare)

	got, err := Get(st.DB, full.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := full
	want.Caller.Scope = actor.Scope{}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("full run = %+v\nwant %+v", got, want)
	}
	got, err = Get(st.DB, bare.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, bare) {
		t.Errorf("bare run = %+v\nwant %+v", got, bare)
	}

	_, err = Get(st.DB, qidtest.ID[qid.Run](7))
	if errs.CodeOf(err) != errs.NotFound {
		t.Errorf("Get(no such run) = %v, want not_found", err)
	}
}

func TestFindTakesADisplayIDOrAQid(t *testing.T) {
	st := openStore(t)
	r := newRun(1, 0)
	insert(t, st, r, newRun(2, 0))
	for _, s := range []string{string(r.ID), r.DisplayID} {
		got, err := Find(st.DB, s)
		if err != nil || got.ID != r.ID {
			t.Errorf("Find(%q) = %s, %v; want %s", s, got.ID, err, r.ID)
		}
	}
	for _, s := range []string{string(qidtest.ID[qid.Run](7)), "zzzzzzzz", string(qidtest.ID[qid.Task](1)), ""} {
		if _, err := Find(st.DB, s); errs.CodeOf(err) != errs.NotFound {
			t.Errorf("Find(%q) = %v, want not_found", s, err)
		}
	}
}

func TestUnfinishedIsByTask(t *testing.T) {
	st := openStore(t)
	running, undoing, parked := newRun(1, 0), newRun(2, 0), newRun(3, 0)
	undoing.State, parked.State = Undoing, Parked
	running.Activities = []activity.Row{{Seq: 1, Name: "records", Kind: activity.Local, State: activity.Pending}}
	var ended []Run
	for i, s := range []State{Completed, Cancelled, Failed} {
		r := newRun(uint64(4+i), 0)
		r.State, r.EndedAt = s, at
		ended = append(ended, r)
	}
	insert(t, st, append([]Run{running, undoing, parked}, ended...)...)

	got, err := Unfinished(st.DB)
	if err != nil {
		t.Fatal(err)
	}
	want := map[qid.Qid]Run{running.TaskID: running, undoing.TaskID: undoing, parked.TaskID: parked}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Unfinished = %+v\nwant %+v", got, want)
	}
}

func TestListIsNewestFirst(t *testing.T) {
	st := openStore(t)
	old, mid, now := newRun(1, 0), newRun(2, 1), newRun(3, 2)
	mid.State, mid.EndedAt = Completed, at.Add(time.Hour)
	now.Activities = []activity.Row{{Seq: 1, Name: "records", Kind: activity.Local, State: activity.Pending}}
	insert(t, st, mid, old, now)

	ids := func(all bool) []ID {
		t.Helper()
		runs, err := List(st.DB, all)
		if err != nil {
			t.Fatal(err)
		}
		var out []ID
		for _, r := range runs {
			out = append(out, r.ID)
		}
		if len(runs) > 0 && !reflect.DeepEqual(runs[0], now) {
			t.Errorf("List's newest = %+v, want %+v with its activities", runs[0], now)
		}
		return out
	}
	if got, want := ids(false), []ID{now.ID, old.ID}; !reflect.DeepEqual(got, want) {
		t.Errorf("List(unfinished) = %v, want %v", got, want)
	}
	if got, want := ids(true), []ID{now.ID, mid.ID, old.ID}; !reflect.DeepEqual(got, want) {
		t.Errorf("List(all) = %v, want %v", got, want)
	}
}

func TestSweepKeepsThirtyDays(t *testing.T) {
	st := openStore(t)
	now := at.Add(90 * 24 * time.Hour)
	recent, old, unfinished := newRun(1, 1), newRun(2, 0), newRun(3, 0)
	recent.State, recent.EndedAt = Completed, now.Add(-29*24*time.Hour)
	old.State, old.EndedAt = Failed, now.Add(-31*24*time.Hour)
	old.Activities = []activity.Row{{Seq: 1, Name: "records", Kind: activity.Local, State: activity.Done}}
	unfinished.State = Parked // started 90 days ago
	insert(t, st, recent, old, unfinished)

	n, err := Sweep(st.DB, now)
	if err != nil || n != 1 {
		t.Fatalf("Sweep = %d, %v; want 1", n, err)
	}
	runs, err := List(st.DB, true)
	if err != nil {
		t.Fatal(err)
	}
	var ids []ID
	for _, r := range runs {
		ids = append(ids, r.ID)
	}
	if want := []ID{recent.ID, unfinished.ID}; !reflect.DeepEqual(ids, want) {
		t.Errorf("after Sweep, runs = %v, want %v", ids, want)
	}
	if rows, err := activity.ForRun(st.DB, old.ID.Qid()); err != nil || len(rows) != 0 {
		t.Errorf("the swept run's activities = %+v, %v; want none", rows, err)
	}
}

// Checkpoint moves updated_at only while the run's epoch is the one given,
// and reports whether it did. A stale epoch changes nothing.
func TestCheckpointChecksTheEpoch(t *testing.T) {
	st := openStore(t)
	r := newRun(1, 0)
	r.Epoch = 2
	insert(t, st, r)

	checkpoint := func(id ID, epoch int64, at time.Time) (bool, error) {
		t.Helper()
		tx, err := st.DB.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }() // a no-op once committed
		ok, err := Checkpoint(tx, id, epoch, at)
		if err == nil {
			err = tx.Commit()
		}
		return ok, err
	}
	ok, err := checkpoint(r.ID, 1, at.Add(time.Hour))
	if err != nil || ok {
		t.Errorf("Checkpoint(stale epoch) = %v, %v; want false", ok, err)
	}
	if got, _ := Get(st.DB, r.ID); !got.UpdatedAt.Equal(r.UpdatedAt) {
		t.Errorf("after a stale Checkpoint, updated_at = %v, want %v", got.UpdatedAt, r.UpdatedAt)
	}
	ok, err = checkpoint(r.ID, 2, at.Add(time.Hour))
	if err != nil || !ok {
		t.Errorf("Checkpoint(its epoch) = %v, %v; want true", ok, err)
	}
	if got, _ := Get(st.DB, r.ID); !got.UpdatedAt.Equal(at.Add(time.Hour)) || got.Epoch != 2 {
		t.Errorf("after Checkpoint, updated_at = %v and epoch %d, want %v and 2", got.UpdatedAt, got.Epoch, at.Add(time.Hour))
	}
	if ok, err := checkpoint(qidtest.ID[qid.Run](7), 0, at); err != nil || ok {
		t.Errorf("Checkpoint(no such run) = %v, %v; want false", ok, err)
	}
}

// Insert stores a run's environment without its secret-named variables,
// whoever calls it.
func TestInsertNeverStoresASecret(t *testing.T) {
	st := openStore(t)
	r := newRun(1, 0)
	r.Env = []string{"PATH=/bin", "GH_TOKEN=sentinel-1", "db_password=sentinel-2", "HOME=/h"}
	insert(t, st, r)
	var raw string
	if err := st.DB.QueryRow("SELECT env FROM workflow_run").Scan(&raw); err != nil || strings.Contains(raw, "sentinel") {
		t.Errorf("env column = %s, %v; want no secret", raw, err)
	}
	got, err := Get(st.DB, r.ID)
	if err != nil || !reflect.DeepEqual(got.Env, []string{"PATH=/bin", "HOME=/h"}) {
		t.Errorf("env = %q, %v; want PATH and HOME", got.Env, err)
	}
}

// An ended run takes no more writes, even at its own epoch: a second
// process that read the run's epoch after another claimed it can't
// checkpoint it, nor end it a second time.
func TestAnEndedRunTakesNoCheckpointNorASecondEnd(t *testing.T) {
	st := openStore(t)
	r := newRun(1, 0)
	r.Epoch = 2
	insert(t, st, r)

	inTx := func(f func(tx *sql.Tx) (bool, error)) bool {
		t.Helper()
		tx, err := st.DB.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }() // a no-op once committed
		ok, err := f(tx)
		if err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !inTx(func(tx *sql.Tx) (bool, error) { return end(tx, r.ID, 2, Completed, "", at.Add(time.Hour)) }) {
		t.Fatal("the first end changed nothing")
	}
	if inTx(func(tx *sql.Tx) (bool, error) { return Checkpoint(tx, r.ID, 2, at.Add(2*time.Hour)) }) {
		t.Error("Checkpoint of an ended run = true, want false")
	}
	if inTx(func(tx *sql.Tx) (bool, error) { return end(tx, r.ID, 2, Failed, "abandoned", at.Add(3*time.Hour)) }) {
		t.Error("a second end = true, want false")
	}
	got, err := Get(st.DB, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != Completed || got.Error != "" || !got.EndedAt.Equal(at.Add(time.Hour)) {
		t.Errorf("the run is %s, error %q, ended %v; want completed as first ended", got.State, got.Error, got.EndedAt)
	}
}

// Held meets the unfinished run that holds a task, as Start meets one:
// none is nil, a parked one is the parked error, naming the run, and any
// other is busy, which wispd's runner meets (an interrupted one it
// resumes).
func TestHeldMeetsATasksHolder(t *testing.T) {
	st := openStore(t)
	running, parked, done := newRun(1, 0), newRun(2, 0), newRun(3, 0)
	parked.State = Parked
	done.State, done.EndedAt = Completed, at
	insert(t, st, running, parked, done)

	if err := Held(st.DB, done.TaskID); err != nil {
		t.Errorf("Held of a task whose run ended = %v, want nil", err)
	}
	if err := Held(st.DB, "qid::task:none"); err != nil {
		t.Errorf("Held of a task no run holds = %v, want nil", err)
	}
	var pe *ParkedError
	if err := Held(st.DB, parked.TaskID); !errors.As(err, &pe) || !pe.Held || pe.Run.ID != parked.ID {
		t.Errorf("Held of a parked run's task = %v, want the parked error", err)
	}
	var be *BusyError
	if err := Held(st.DB, running.TaskID); !errors.As(err, &be) || be.Holder.ID != running.ID {
		t.Errorf("Held of a running run's task = %v, want busy", err)
	}
}
