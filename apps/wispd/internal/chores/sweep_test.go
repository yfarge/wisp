package chores

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/gateway/sqlite"
)

// The sweep chore runs at wispd's start and hourly, and deletes the runs
// that ended more than 30 days before (run.Sweep), with their activities;
// a run no end has, however old, stays. A run's end no longer sweeps.
func TestEndedRunsAreSweptHourly(t *testing.T) {
	if SweepEvery != time.Hour {
		t.Errorf("SweepEvery = %v, want 1h", SweepEvery)
	}
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	f, l := newFakeTimers(t0), &logged{}
	mk := func(n uint64, state run.State, started, ended time.Duration) run.Run {
		id := qidtest.ID[qid.Run](n)
		r := run.Run{
			ID: id, DisplayID: id.DisplayID(), Workflow: "add", Version: 1,
			TaskID: qidtest.ID[qid.Task](n).Qid(), Task: "T", Caller: actor.Actor{Kind: actor.User},
			State: state, StartedAt: t0.Add(-started), UpdatedAt: t0.Add(-started),
			Activities: []activity.Row{{Seq: 1, Name: "records", Kind: activity.Local, State: activity.Done}},
		}
		if ended > 0 {
			r.EndedAt, r.UpdatedAt = t0.Add(-ended), t0.Add(-ended)
		}
		if err := run.Insert(st.DB, r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	old := mk(1, run.Completed, 32*day, 31*day)
	soon := mk(2, run.Failed, 30*day, 30*day-30*time.Minute)
	parked := mk(3, run.Parked, 90*day, 0)
	left := func() []run.ID {
		t.Helper()
		rs, err := run.List(st.DB, true)
		if err != nil {
			t.Fatal(err)
		}
		var ids []run.ID
		for _, r := range rs {
			ids = append(ids, r.ID)
		}
		slices.Sort(ids)
		return ids
	}
	s := &Sweep{Store: st, Now: f.Now, Logf: l.logf}
	c := s.Chore()
	if c.Name != "sweep" || c.Every != SweepEvery || !c.AtStart {
		t.Errorf("the sweep chore = %q every %v, at start %v; want sweep, hourly, at start", c.Name, c.Every, c.AtStart)
	}
	r := newRuns()
	runc := c.Run
	c.Run = func(ctx context.Context) error { err := runc(ctx); _ = r.run(ctx); return err }
	scheduled(t, f, l, c)
	r.wait(t, "at the start")
	if got, want := left(), []run.ID{soon.ID, parked.ID}; !slices.Equal(got, want) {
		t.Errorf("after the start: %v, want %v", got, want)
	}
	if rows, err := activity.ForRun(st.DB, old.ID.Qid()); err != nil || len(rows) != 0 {
		t.Errorf("the swept run's activities = %+v, %v; want none", rows, err)
	}
	f.waitMade(t, 1)
	f.advance(time.Hour)
	r.wait(t, "an hour on")
	if got, want := left(), []run.ID{parked.ID}; !slices.Equal(got, want) {
		t.Errorf("an hour on: %v, want %v: the parked run has no end", got, want)
	}
	if got := l.all(); len(got) != 2 {
		t.Errorf("logged %q, want a line for each sweep", got)
	}
}
