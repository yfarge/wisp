package runner_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"wisp/apps/wispd/internal/runner"
	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/stdio"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/gateway/sqlite"
)

// oneAtATime is test/steps, executed one run at a time (OneAtATime).
func oneAtATime(t *testing.T, g *gates) run.Workflow {
	w := testSteps(t, g, nil)
	w.OneAtATime = true
	return w
}

// parkedRun is a test/steps run on the task n, started by another process
// and parked at its first activity, with no owner, waiting for a resume.
func parkedRun(t *testing.T, g *rig, w run.Workflow, n int) run.ID {
	t.Helper()
	theirs := run.New(g.st, run.NewRegistry(w), run.Options{Self: other,
		Alive: func(o run.Owner) (bool, error) { return o == other, nil }})
	r, err := theirs.Start(actor.With(context.Background(), user), begin(n))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.st.DB.Exec("UPDATE workflow_run SET state = 'parked', reason = 'stopped', parked_seq = 1, owner_pid = NULL, owner_started = NULL WHERE id = ?",
		string(r.ID)); err != nil {
		t.Fatal(err)
	}
	return r.ID
}

// A run of a workflow executed one at a time waits, queued, while another
// executes, and executes once that one ends: the second run's first
// activity starts only after the first run completed.
func TestAOneAtATimeRunWaitsForTheOneExecuting(t *testing.T) {
	gs := newGates("1:one", "2:one")
	g := newRig(t, oneAtATime(t, gs))
	first := g.start(begin(1))
	gs.at(t, "1:one")
	second := g.start(begin(2))
	if g.r.Queued(first) || !g.r.Queued(second) {
		t.Fatalf("queued: first %v, second %v; want the second alone", g.r.Queued(first), g.r.Queued(second))
	}
	if got := g.get(second); got.State != run.Running || got.Activities[0].State != activity.Pending {
		t.Errorf("the queued run is %s, its first activity %s; want running, nothing started", got.State, got.Activities[0].State)
	}
	gs.open("1:one")
	if e := end(t, all(t, g.watch(first))); e.Error != nil {
		t.Fatalf("the first run ended %+v, want completed", e.Error)
	}
	gs.at(t, "2:one")
	if g.r.Queued(second) {
		t.Error("the second run is queued still, once executing")
	}
	gs.open("2:one")
	if e := end(t, all(t, g.watch(second))); e.Error != nil {
		t.Errorf("the second run ended %+v, want completed", e.Error)
	}
}

// Cancelling a queued run that has done nothing ends it at once,
// cancelled, while the one executing goes on.
func TestCancellingAQueuedRunEndsItAtOnce(t *testing.T) {
	gs := newGates("1:one")
	g := newRig(t, oneAtATime(t, gs))
	first := g.start(begin(1))
	gs.at(t, "1:one")
	second := g.start(begin(2))
	ch := g.watch(second)
	if _, err := g.r.Cancel(actor.With(context.Background(), user), second, runner.Command{}); err != nil {
		t.Fatal(err)
	}
	all(t, ch)
	if got := g.get(second); got.State != run.Cancelled || got.Activities[0].State != activity.Pending || got.Activities[1].State != activity.Pending {
		t.Errorf("the queued run is %s once cancelled, its activities %s and %s; want cancelled, nothing started",
			got.State, got.Activities[0].State, got.Activities[1].State)
	}
	if got := g.get(first); got.State != run.Running {
		t.Errorf("the executing run is %s, want running still", got.State)
	}
	gs.open("1:one")
	if e := end(t, all(t, g.watch(first))); e.Error != nil {
		t.Errorf("the first run ended %+v, want completed", e.Error)
	}
}

// Resuming a run while another of its workflow executes answers once the
// resume is queued, the run as it was: it waits its turn.
func TestAResumedRunWaitsItsTurn(t *testing.T) {
	gs := newGates("1:one")
	w := oneAtATime(t, gs)
	g := newRig(t, w)
	parked := parkedRun(t, g, w, 2)
	first := g.start(begin(1))
	gs.at(t, "1:one")

	got, err := g.r.Resume(actor.With(context.Background(), user), parked, runner.Command{})
	if err != nil || got.ID != parked || !g.r.Queued(parked) {
		t.Fatalf("Resume = %+v, %v, queued %v; want the run, queued", got.ID, err, g.r.Queued(parked))
	}
	gs.open("1:one")
	all(t, g.watch(first))
	if e := end(t, all(t, g.watch(parked))); e.Error != nil {
		t.Errorf("the resumed run ended %+v, want completed", e.Error)
	}
}

// A queued run released, as wispd restarts, executes nothing: the next
// wispd finds it as it was.
func TestAReleasedQueuedRunExecutesNothing(t *testing.T) {
	gs := newGates("1:one")
	g := newRig(t, oneAtATime(t, gs))
	first := g.start(begin(1))
	gs.at(t, "1:one")
	second := g.start(begin(2))
	done := make(chan struct{})
	go func() {
		defer close(done)
		ctx, cancel := context.WithTimeout(context.Background(), wait)
		defer cancel()
		g.r.ReleaseAll(ctx)
	}()
	g.releasing()
	gs.open("1:one")
	<-done
	if got := g.get(second); got.Activities[0].State != activity.Pending {
		t.Errorf("the queued run's first activity is %s, want pending: it executed nothing", got.Activities[0].State)
	}
	_ = first
}

// A workflow's Ready check refusing a resume leaves the run as it was, and
// is the resume's error; it runs as the resumer, with the resumer's
// environment.
func TestAResumeTheWorkflowsReadyCheckRefusesLeavesTheRun(t *testing.T) {
	w := testSteps(t, newGates(), nil)
	var env string
	w.Ready = func(ctx context.Context, _ *sqlite.Store, r run.Run) error {
		env = stdio.Getenv(ctx, "WISP_READY_TEST")
		if a, ok := actor.From(ctx); !ok || a.Kind != actor.User {
			t.Errorf("Ready ran as %+v, want the user", a)
		}
		return errs.New(errs.Conflict, "not ready: %s", r.Task)
	}
	g := newRig(t, w)
	id := parkedRun(t, g, w, 1)

	_, err := g.r.Resume(actor.With(context.Background(), user), id, runner.Command{Env: []string{"WISP_READY_TEST=yes"}})
	if errs.CodeOf(err) != errs.Conflict || err.Error() != "not ready: feat-1" {
		t.Errorf("Resume = %v, want Ready's conflict", err)
	}
	if got := g.get(id); got.State != run.Parked {
		t.Errorf("the run is %s, want parked as it was", got.State)
	}
	if env != "yes" {
		t.Errorf("Ready saw WISP_READY_TEST=%q, want the resumer's", env)
	}
}

// Cancelling a parked run resumed behind another, which has done
// nothing, ends it at once, cancelled, without an error: it isn't
// claimed yet, so it still reads parked.
func TestCancellingAQueuedParkedRunEndsItAtOnce(t *testing.T) {
	gs := newGates("1:one")
	w := oneAtATime(t, gs)
	g := newRig(t, w)
	id := parkedRun(t, g, w, 2)
	first := g.start(begin(1))
	gs.at(t, "1:one")
	if _, err := g.r.Resume(actor.With(context.Background(), user), id, runner.Command{}); err != nil || !g.r.Queued(id) {
		t.Fatalf("Resume = %v, queued %v; want it queued", err, g.r.Queued(id))
	}
	ch := g.watch(id)
	if _, err := g.r.Cancel(actor.With(context.Background(), user), id, runner.Command{}); err != nil {
		t.Errorf("Cancel = %v, want nil", err)
	}
	all(t, ch)
	if got := g.get(id); got.State != run.Cancelled || got.Activities[0].State != activity.Pending {
		t.Errorf("the queued run is %s, its first activity %s; want cancelled, nothing started", got.State, got.Activities[0].State)
	}
	gs.open("1:one")
	if e := end(t, all(t, g.watch(first))); e.Error != nil {
		t.Errorf("the first run ended %+v, want completed", e.Error)
	}
}

// Once a run's end is sent, the next run of its workflow doesn't wait:
// the turn is given back, and nothing is queued, before the end goes.
func TestTheNextRunAfterAnEndIsntQueued(t *testing.T) {
	for i := range 20 {
		gs := newGates()
		g := newRig(t, oneAtATime(t, gs))
		first := g.start(begin(2 * i))
		for u := range g.watch(first) {
			if u.End != nil {
				break // as a client does, at the end
			}
		}
		second := g.start(begin(2*i + 1))
		if g.r.Queued(second) {
			t.Fatalf("try %d: the run started once the first ended is queued", i)
		}
		all(t, g.watch(second))
	}
}

// Runs reports whether this wispd has the run: executing it, or queued.
func TestRunsIsWhatThisWispdHas(t *testing.T) {
	gs := newGates("1:one")
	g := newRig(t, oneAtATime(t, gs))
	first := g.start(begin(1))
	gs.at(t, "1:one")
	second := g.start(begin(2))
	if !g.r.Runs(first) || !g.r.Runs(second) {
		t.Errorf("Runs: executing %v, queued %v; want both", g.r.Runs(first), g.r.Runs(second))
	}
	gs.open("1:one")
	all(t, g.watch(first))
	all(t, g.watch(second))
	if g.r.Runs(first) {
		t.Error("Runs of an ended run, want false")
	}
}

// A run counted in line that takes its turn at once, as the run ahead of
// it ended meanwhile, isn't queued: only a run that waits is. Here a
// cancelled queued run, its claim held up, stays in line without the
// turn while the run that had it ends; the next run takes it at once.
func TestARunThatTakesItsTurnAtOnceIsntQueued(t *testing.T) {
	gs := newGates("1:one")
	var armed atomic.Bool
	hold, held := make(chan struct{}), make(chan struct{})
	var heldOnce sync.Once
	w := oneAtATime(t, gs)
	g := newRig(t, w, func(d *runner.Deps) {
		d.Alive = func(o run.Owner) (bool, error) {
			if o == gone && armed.Load() {
				heldOnce.Do(func() { close(held) })
				<-hold
			}
			return o == self || o == other, nil
		}
	})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(hold) }) }
	t.Cleanup(release)

	first := g.start(begin(1))
	gs.at(t, "1:one")
	// A run another wispd left, resumed: it waits behind the first.
	theirs := run.New(g.st, run.NewRegistry(w), run.Options{Self: gone,
		Alive: func(o run.Owner) (bool, error) { return o == gone, nil }})
	behind, err := theirs.Start(actor.With(context.Background(), user), begin(2))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.r.Resume(actor.With(context.Background(), user), behind.ID, runner.Command{}); err != nil {
		t.Fatal(err)
	}
	// Cancelled, it is undone without the turn, and its claim waits here.
	armed.Store(true)
	if _, err := g.r.Cancel(actor.With(context.Background(), user), behind.ID, runner.Command{}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-held:
	case <-time.After(wait):
		t.Fatal("the cancelled run never claimed")
	}
	gs.open("1:one")
	if e := end(t, all(t, g.watch(first))); e.Error != nil {
		t.Fatalf("the first run ended %+v, want completed", e.Error)
	}

	next := g.start(begin(3))
	if g.r.Queued(next) {
		t.Error("the run that took its turn at once is queued")
	}
	release()
	if e := end(t, all(t, g.watch(next))); e.Error != nil {
		t.Errorf("the next run ended %+v, want completed", e.Error)
	}
	all(t, g.watch(behind.ID))
}
