package runner_test

import (
	"context"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"wisp/apps/wispd/internal/compose"
	"wisp/apps/wispd/internal/runner"
	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/wire"
)

// asUser is a request's context, the user's.
func asUser() context.Context { return actor.With(context.Background(), user) }

// newTask is a task id of its own for a stored run.
func newTask() qid.Qid { return qid.NewOf[qid.Task](time.Now()).Qid() }

// A parked run wispd resumes runs as its stored caller, with its stored
// environment and the resumer's secret-named variables, never the
// resumer's other variables or its agent's. Resume returns once wispd
// has claimed it, and its watch follows it to its end.
func TestResumeExecutesAParkedRunWithTheResumersSecrets(t *testing.T) {
	j := newJournal()
	g := resumeRig(t, j)
	id := store(t, g.st, storedRun{task: "feat-1", taskID: newTask(), by: user, state: run.Parked, pivot: 1,
		one: activity.Done, env: []string{"PATH=" + os.Getenv("PATH"), "X_FROM_SHELL=stored", "X_API_TOKEN=stored"}})

	got, err := g.r.Resume(asUser(), id, runner.Command{Env: []string{"X_FROM_SHELL=resumer", "X_API_TOKEN=resumer's",
		actor.EnvAIAgent + "=x"}})
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != id || got.Owner != self || got.State != run.Running {
		t.Errorf("Resume = %+v, want the run claimed by wispd", got)
	}
	if e := end(t, all(t, g.watch(id))); e.Error != nil {
		t.Fatalf("end = %+v, want completed", e.Error)
	}
	if saw := j.seen("two"); saw != "user of , scope []; shell=stored secret=resumer's" {
		t.Errorf("two saw %q, want the stored shell and the resumer's secret", saw)
	}
	if did := j.list(); !slices.Equal(did, []string{"do two"}) {
		t.Errorf("the activities did %q, want only two", did)
	}
}

// What wispd can't resume is a conflict, and the run stays as it was: one
// it executes, one another live process runs, one that has ended, and
// one of a workflow it doesn't run.
func TestResumeOfARunWispdCantTakeIsAConflict(t *testing.T) {
	gs := newGates("1:one")
	j := newJournal()
	g := resumeRig(t, j, func(d *runner.Deps) {
		d.Workflows = func(compose.Config) *run.Registry { return run.NewRegistry(testResume(j), testSteps(t, gs, nil)) }
	})
	executing := g.start(begin(1))
	gs.at(t, "1:one")
	theirs := store(t, g.st, storedRun{task: "feat-2", taskID: newTask(), by: user, state: run.Running, owner: other, pivot: 2,
		one: activity.Done})
	removes := store(t, g.st, storedRun{task: "feat-3", taskID: newTask(), by: user, state: run.Parked, pivot: 2,
		one: activity.Done, flow: "remove", version: 1})
	for _, c := range []struct {
		id   run.ID
		want string
	}{
		{executing, "run " + executing.DisplayID() + " is being run by pid 4242"},
		{theirs, "run " + theirs.DisplayID() + " is being run by pid 5353"},
		{removes, "wispd doesn't run remove v1"},
	} {
		was := g.get(c.id)
		_, err := g.r.Resume(asUser(), c.id, runner.Command{})
		if errs.CodeOf(err) != errs.Conflict || err.Error() != c.want {
			t.Errorf("Resume(%s) = %v, want the conflict %q", c.id.DisplayID(), err, c.want)
		}
		if got := g.get(c.id); got.Epoch != was.Epoch || got.Owner != was.Owner {
			t.Errorf("%s changed: epoch %d, owner %+v", got.DisplayID, got.Epoch, got.Owner)
		}
	}
	gs.open("1:one")
	all(t, g.watch(executing))
	if _, err := g.r.Resume(asUser(), executing, runner.Command{}); errs.CodeOf(err) != errs.Conflict ||
		err.Error() != "run "+executing.DisplayID()+" has ended (completed)" {
		t.Errorf("Resume of an ended run = %v, want the conflict", err)
	}
}

// Cancel of a run this wispd executes sends it Cancel: before its pivot
// the engine says it is cancelling, on the run's stream, and undoes it.
func TestCancelSendsCancelToARunWispdExecutes(t *testing.T) {
	gs := newGates("1:one")
	g := newRig(t, testSteps(t, gs, nil))
	id := g.start(begin(1))
	ch := g.watch(id)
	gs.at(t, "1:one")
	was, err := g.r.Cancel(asUser(), id, runner.Command{})
	if err != nil || was.State != run.Running || was.Owner != self {
		t.Errorf("Cancel = %+v, %v; want the run as it was, running in wispd", was, err)
	}
	gs.open("1:one")
	us := all(t, ch)
	if !slices.Contains(lines(us), "err: wisp: cancelling: finishing one, then undoing") {
		t.Errorf("lines = %q, want the engine's cancelling line", lines(us))
	}
	if e := end(t, us); e.Error == nil || e.Error.Message != "cancelled: test/steps of feat-1 undone" {
		t.Errorf("end = %+v, want the cancel", e.Error)
	}
}

// Past its pivot the run can't be cancelled: Cancel says so, as wisp
// workflow cancel always has, and the engine says on the run's stream
// that it finishes, as it does for a Ctrl-C there.
func TestCancelPastThePivotIsAConflictAndTheRunFinishes(t *testing.T) {
	gs := newGates("1:two")
	g := newRig(t, testSteps(t, gs, nil))
	id := g.start(begin(1))
	ch := g.watch(id)
	gs.at(t, "1:two")
	_, err := g.r.Cancel(asUser(), id, runner.Command{})
	want := "run " + id.DisplayID() + " is past the point of no return: wisp workflow resume " + id.DisplayID() +
		" finishes it, or wisp workflow cancel --abandon " + id.DisplayID() + " leaves it as it is"
	if errs.CodeOf(err) != errs.Conflict || err.Error() != want {
		t.Errorf("Cancel past the pivot = %v, want %q", err, want)
	}
	gs.open("1:two")
	us := all(t, ch)
	if !slices.Contains(lines(us), "err: wisp: past the point of no return; finishing") {
		t.Errorf("lines = %q, want the engine's finishing line", lines(us))
	}
	if e := end(t, us); e.Error != nil {
		t.Errorf("end = %+v, want completed", e.Error)
	}
}

// Cancel of a run another live process runs asks it to cancel: its owner
// sees the request between activities.
func TestCancelAsksARunAnotherProcessRuns(t *testing.T) {
	j := newJournal()
	g := resumeRig(t, j)
	id := store(t, g.st, storedRun{task: "feat-1", taskID: newTask(), by: user, state: run.Running, owner: other, pivot: 2,
		one: activity.Done})
	was, err := g.r.Cancel(asUser(), id, runner.Command{})
	if err != nil || was.Owner != other {
		t.Errorf("Cancel = %+v, %v; want the run as it was", was, err)
	}
	if got := g.get(id); !got.Cancel || got.Owner != other || got.State != run.Running {
		t.Errorf("the run is %s, owner %+v, cancel %v; want its owner's still, asked to cancel", got.State, got.Owner, got.Cancel)
	}
}

// Cancel of a parked run, or an interrupted one, before its pivot: wispd
// undoes it, as an execution of its own to watch, and Cancel returns once
// it has claimed it. Completed doesn't follow a run that ended cancelled.
func TestCancelUndoesAParkedOrInterruptedRunInWispd(t *testing.T) {
	for _, c := range []struct {
		name  string
		state run.State
		owner run.Owner
	}{{"parked", run.Parked, run.Owner{}}, {"interrupted", run.Running, gone}} {
		t.Run(c.name, func(t *testing.T) {
			j := newJournal()
			w := testResume(j)
			completed := false
			w.Completed = func(context.Context, *sqlite.Store, run.Run, io.Writer, io.Writer) { completed = true }
			g := resumeRig(t, j, func(d *runner.Deps) {
				d.Workflows = func(compose.Config) *run.Registry { return run.NewRegistry(w) }
			})
			id := store(t, g.st, storedRun{task: "feat-1", taskID: newTask(), by: user, state: c.state, owner: c.owner,
				pivot: 2, one: activity.Done, env: []string{"PATH=" + os.Getenv("PATH")}})
			was, err := g.r.Cancel(asUser(), id, runner.Command{})
			if err != nil || was.State != c.state {
				t.Fatalf("Cancel = %+v, %v; want the run as it was", was, err)
			}
			us := all(t, g.watch(id))
			if want := "err: wisp: undid the test/resume of feat-1 (run " + id.DisplayID() + ")"; !slices.Contains(lines(us), want) {
				t.Errorf("lines = %q, want %q", lines(us), want)
			}
			if e := end(t, us); e.Error != nil {
				t.Errorf("end = %+v, want none: the cancel did what it was asked", e.Error)
			}
			if got := g.get(id); got.State != run.Cancelled {
				t.Errorf("the run is %s, want cancelled", got.State)
			}
			if did := j.list(); !slices.Equal(did, []string{"undo one"}) {
				t.Errorf("the activities did %q, want one undone", did)
			}
			if completed {
				t.Error("Completed followed a cancelled run")
			}
		})
	}
}

// A parked run past its pivot can't be undone: Cancel says so at once,
// and the run stays parked.
func TestCancelOfAParkedRunPastItsPivotIsAConflict(t *testing.T) {
	j := newJournal()
	g := resumeRig(t, j)
	id := store(t, g.st, storedRun{task: "feat-1", taskID: newTask(), by: user, state: run.Parked, pivot: 1, one: activity.Done})
	_, err := g.r.Cancel(asUser(), id, runner.Command{})
	if errs.CodeOf(err) != errs.Conflict || !strings.Contains(err.Error(), "is past the point of no return") {
		t.Errorf("Cancel = %v, want the past-the-pivot conflict", err)
	}
	if got := g.get(id); got.State != run.Parked {
		t.Errorf("the run is %s, want parked still", got.State)
	}
	if did := j.list(); len(did) != 0 {
		t.Errorf("the activities did %q, want nothing", did)
	}
}

// Abandon ends a parked run past its pivot failed, undoing nothing: the
// user's alone. A run this wispd executes can't be abandoned.
func TestAbandonEndsAParkedRunPastItsPivot(t *testing.T) {
	j := newJournal()
	g := resumeRig(t, j, func(d *runner.Deps) {
		d.Workflows = func(compose.Config) *run.Registry { return run.NewRegistry(testResume(j)) }
	})
	id := store(t, g.st, storedRun{task: "feat-1", taskID: newTask(), by: user, state: run.Parked, pivot: 1, one: activity.Done})
	agent := actor.With(context.Background(), actor.Actor{Kind: actor.Agent})
	if _, err := g.r.Abandon(agent, id, runner.Command{}); errs.CodeOf(err) != errs.RefusedForAgent {
		t.Errorf("an agent's Abandon = %v, want refused", err)
	}
	got, err := g.r.Abandon(asUser(), id, runner.Command{})
	if err != nil || got.State != run.Failed || got.Error != "abandoned" {
		t.Errorf("Abandon = %+v, %v; want it failed, abandoned", got, err)
	}
	if did := j.list(); len(did) != 0 {
		t.Errorf("the activities did %q, want nothing", did)
	}

	gs := newGates("1:one")
	g = newRig(t, testSteps(t, gs, nil))
	executing := g.start(begin(1))
	gs.at(t, "1:one")
	if _, err := g.r.Abandon(asUser(), executing, runner.Command{}); errs.CodeOf(err) != errs.Conflict ||
		err.Error() != "run "+executing.DisplayID()+" is being run by pid 4242" {
		t.Errorf("Abandon of a run wispd executes = %v, want the conflict", err)
	}
	gs.open("1:one")
	if e := end(t, all(t, g.watch(executing))); e.Error != nil {
		t.Errorf("the run's end = %+v, want completed: the abandon left it alone", e.Error)
	}
}

// While wispd releases its runs to restart, a watch of a run it no longer
// executes waits, with no update, until the watcher goes or wispd stops
// serving: the run isn't cut short for good, and the next wispd resumes
// it, where the watcher reads it again.
func TestAWatchWhileWispdRestartsWaits(t *testing.T) {
	gs := newGates("1:one")
	g := newRig(t, testSteps(t, gs, nil))
	id := g.start(begin(1))
	gs.at(t, "1:one")
	released := make(chan struct{})
	go func() {
		g.r.ReleaseAll(context.Background())
		close(released)
	}()
	g.releasing()
	gs.open("1:one")
	<-released
	ctx, cancel := context.WithCancel(context.Background())
	ch, err := g.r.Watch(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case u, ok := <-ch:
		t.Fatalf("the watch gave %+v (open %v) while wispd restarts; want it to wait", u, ok)
	case <-time.After(100 * time.Millisecond):
	}
	cancel()
	var us []wire.RunUpdate
	for u := range ch {
		us = append(us, u)
	}
	if len(us) != 0 {
		t.Errorf("the watch gave %+v once its watcher went; want nothing", us)
	}
}

// A cancel that comes while wispd restarts, once it has released the run,
// is stored on the run: the next wispd, resuming it, undoes it.
func TestACancelWhileWispdRestartsIsTheNextWispds(t *testing.T) {
	gs := newGates("1:one")
	g := newRig(t, testSteps(t, gs, nil))
	id := g.start(begin(1))
	gs.at(t, "1:one")
	released := make(chan struct{})
	go func() {
		g.r.ReleaseAll(context.Background())
		close(released)
	}()
	g.releasing()
	gs.open("1:one")
	<-released
	was, err := g.r.Cancel(asUser(), id, runner.Command{})
	if err != nil || was.ID != id {
		t.Fatalf("Cancel while wispd restarts = %+v, %v; want the run, asked to cancel", was, err)
	}
	if got := g.get(id); !got.Cancel || got.State != run.Running {
		t.Fatalf("the run is %s, cancel %v; want it running, asked to cancel", got.State, got.Cancel)
	}
	next := newRig(t, testSteps(t, newGates(), nil), func(d *runner.Deps) { d.Store = g.st })
	if n := next.resume(); n != 1 {
		t.Fatalf("the next wispd resumed %d runs, want 1", n)
	}
	if e := end(t, all(t, next.watch(id))); e.Error == nil || e.Error.Message != "cancelled: test/steps of feat-1 undone" {
		t.Errorf("end = %+v, want the cancel", e.Error)
	}
	if got := g.get(id); got.State != run.Cancelled {
		t.Errorf("the run is %s, want cancelled", got.State)
	}
}

// A Cancel that comes after wispd has sent its run the Release, as it
// restarts, is stored for the next wispd, and the engine, releasing the
// run, doesn't say it is cancelling it.
func TestACancelAfterTheReleaseIsTheNextWispds(t *testing.T) {
	gs := newGates("1:one")
	g := newRig(t, testSteps(t, gs, nil))
	id := g.start(begin(1))
	ch := g.watch(id)
	gs.at(t, "1:one")
	released := make(chan struct{})
	go func() {
		g.r.ReleaseAll(context.Background())
		close(released)
	}()
	g.releasing()
	if _, err := g.r.Cancel(asUser(), id, runner.Command{}); err != nil {
		t.Fatalf("Cancel after the Release = %v, want the run asked to cancel", err)
	}
	gs.open("1:one")
	<-released
	if us := all(t, ch); slices.Contains(lines(us), "err: wisp: cancelling: finishing one, then undoing") {
		t.Errorf("lines = %q, want no cancelling line: the run is released", lines(us))
	}
	if got := g.get(id); !got.Cancel || got.State != run.Running {
		t.Errorf("the run is %s, cancel %v; want it running, asked to cancel", got.State, got.Cancel)
	}
}

// wispd cancels and abandons only runs of the workflows it runs: one of
// another workflow, as a newer build's, is a conflict, and stays as it is.
func TestCancelAndAbandonOfAWorkflowWispdDoesntRunAreConflicts(t *testing.T) {
	j := newJournal()
	g := resumeRig(t, j)
	live := store(t, g.st, storedRun{task: "feat-1", taskID: newTask(), by: user, state: run.Running, owner: other, pivot: 2,
		one: activity.Done, flow: "remove", version: 1})
	parked := store(t, g.st, storedRun{task: "feat-2", taskID: newTask(), by: user, state: run.Parked, pivot: 1,
		one: activity.Done, flow: "remove", version: 1})
	for name, act := range map[string]func(run.ID) error{
		"Cancel":  func(id run.ID) error { _, err := g.r.Cancel(asUser(), id, runner.Command{}); return err },
		"Abandon": func(id run.ID) error { _, err := g.r.Abandon(asUser(), id, runner.Command{}); return err },
	} {
		for _, id := range []run.ID{live, parked} {
			was := g.get(id)
			if err := act(id); errs.CodeOf(err) != errs.Conflict || err.Error() != "wispd doesn't run remove v1" {
				t.Errorf("%s(%s) = %v, want the conflict", name, id.DisplayID(), err)
			}
			if got := g.get(id); got.State != was.State || got.Cancel != was.Cancel || got.Epoch != was.Epoch {
				t.Errorf("%s(%s) changed the run: %s, cancel %v", name, id.DisplayID(), got.State, got.Cancel)
			}
		}
	}
}

// releasing waits until ReleaseAll has begun, and its release has had a
// moment to reach the engine, which takes it once the activity at its
// gate ends: opened sooner, on a loaded machine, the run could go on to
// its next activity, and end, before the release came.
func (g *rig) releasing() {
	g.t.Helper()
	nosuch := qidtest.ID[qid.Run](999)
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if _, err := g.r.Resume(asUser(), nosuch, runner.Command{}); err != nil && strings.Contains(err.Error(), "wispd is restarting") {
			break
		}
		if time.Now().After(deadline) {
			g.t.Fatal("ReleaseAll didn't begin")
		}
	}
	time.Sleep(50 * time.Millisecond)
}
