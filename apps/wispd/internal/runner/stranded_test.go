package runner_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"wisp/apps/wispd/internal/runner"
	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/gateway/sqlite"
)

// failActivityWrites makes every later write to a run's activities fail,
// as a full disk would, until the returned func undoes it.
func failActivityWrites(t *testing.T, st *sqlite.Store) func() {
	t.Helper()
	if _, err := st.DB.Exec(`CREATE TRIGGER fail_activity_writes BEFORE UPDATE ON workflow_activity
BEGIN SELECT RAISE(ABORT, 'database or disk is full'); END`); err != nil {
		t.Fatal(err)
	}
	return func() {
		if _, err := st.DB.Exec("DROP TRIGGER IF EXISTS fail_activity_writes"); err != nil {
			t.Error(err)
		}
	}
}

// strand starts a test/steps run on task 1 whose first activity's write
// fails once it has run: Execute stops on that error, an end, a park, a
// release or a lost claim none of. It gives the run once its watchers
// have its end.
func strand(t *testing.T) (*rig, run.ID) {
	t.Helper()
	var g *rig
	var once atomic.Bool
	w := testSteps(t, newGates(), func(context.Context, activity.Call) error {
		if !once.Swap(true) {
			t.Cleanup(failActivityWrites(t, g.st))
		}
		return nil
	})
	g = newRig(t, w)
	id := g.start(begin(1))
	e := end(t, all(t, g.watch(id)))
	if e.Error == nil || !strings.Contains(e.Error.Message, "database or disk is full") {
		t.Fatalf("end = %+v, want the failed write", e.Error)
	}
	if _, err := g.st.DB.Exec("DROP TRIGGER fail_activity_writes"); err != nil {
		t.Fatal(err)
	}
	return g, id
}

// A run whose execution stopped on an error of its own (a write failed)
// is left interrupted, not held by this wispd until it restarts: a start
// that meets it on its task resumes it, as one a dead wispd left.
func TestARunStoppedByAFailedWriteIsResumedByTheNextStart(t *testing.T) {
	g, id := strand(t)
	if got := g.get(id); got.State != run.Running || got.Owner != (run.Owner{}) {
		t.Errorf("the run is %s, owner %+v; want running with no owner, interrupted", got.State, got.Owner)
	}
	_, err := g.r.Start(actor.With(context.Background(), user), begin(1), runner.Command{})
	var busy *run.BusyError
	want := fmt.Sprintf("feat-1 is busy: test/steps run %s (pid %d)", id.DisplayID(), self.PID)
	if !errors.As(err, &busy) || busy.Interrupted || errs.CodeOf(err) != errs.Conflict || err.Error() != want {
		t.Errorf("Start = %v, want %q", err, want)
	}
	if e := end(t, all(t, g.watch(id))); e.Error != nil {
		t.Fatalf("the resumed run ended %+v, want completed", e.Error)
	}
	if got := g.get(id); got.State != run.Completed {
		t.Errorf("the run is %s, want completed", got.State)
	}
	if !strings.Contains(g.logged.String(), "wispd: resuming "+id.DisplayID()+" (test/steps of feat-1)") {
		t.Errorf("the log is %q, want the resume", g.logged.String())
	}
}

// Meet resumes such a run too, as an add of a new task's name meets it.
func TestARunStoppedByAFailedWriteIsResumedByAMeet(t *testing.T) {
	g, id := strand(t)
	err := g.r.Meet(actor.With(context.Background(), user), g.get(id), runner.Command{})
	var busy *run.BusyError
	if !errors.As(err, &busy) || busy.Interrupted || busy.Holder.Owner != self {
		t.Errorf("Meet = %v, want the run busy, resumed by this wispd", err)
	}
	if e := end(t, all(t, g.watch(id))); e.Error != nil {
		t.Fatalf("the resumed run ended %+v, want completed", e.Error)
	}
}

// And wisp workflow resume takes it up, as before.
func TestARunStoppedByAFailedWriteIsResumedByResume(t *testing.T) {
	g, id := strand(t)
	if _, err := g.r.Resume(actor.With(context.Background(), user), id, runner.Command{}); err != nil {
		t.Fatalf("Resume = %v, want nil", err)
	}
	if e := end(t, all(t, g.watch(id))); e.Error != nil {
		t.Fatalf("the resumed run ended %+v, want completed", e.Error)
	}
}

// A run released after an error of the engine's own isn't kept for a late
// watch: the watch reads it from the store, interrupted, not as running.
func TestAWatchOfAStrandedRunReadsItInterrupted(t *testing.T) {
	g, id := strand(t)
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	ch, err := g.r.Watch(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	u := <-ch
	if u.State == nil || u.State.State != "interrupted" {
		t.Errorf("the watch's first update = %+v, want the run interrupted", u)
	}
}

// The end its watchers get says the run is interrupted, not only the
// error that stopped it, and how to finish it: its client exits saying
// so, while the run waits for the next start or resume.
func TestTheEndOfAStrandedRunSaysItIsInterrupted(t *testing.T) {
	var g *rig
	var once atomic.Bool
	w := testSteps(t, newGates(), func(context.Context, activity.Call) error {
		if !once.Swap(true) {
			t.Cleanup(failActivityWrites(t, g.st))
		}
		return nil
	})
	g = newRig(t, w)
	id := g.start(begin(1))
	e := end(t, all(t, g.watch(id)))
	want := "; the run is interrupted: wisp workflow resume " + id.DisplayID() + " finishes it"
	if e.Error == nil || !strings.Contains(e.Error.Message, "database or disk is full") || !strings.HasSuffix(e.Error.Message, want) {
		t.Errorf("end = %+v, want the failed write, then %q", e.Error, want)
	}
}
