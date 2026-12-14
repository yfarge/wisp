package runner_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"wisp/apps/wispd/internal/compose"
	"wisp/apps/wispd/internal/runner"
	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/probe"
	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/common/stdio"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/gateway/git"
	"wisp/lib/gateway/scripts"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/wire"
)

// wait bounds every wait in these tests.
const wait = 5 * time.Second

var (
	// self is the wispd the runner runs in; other is another process,
	// alive, that owns runs of its own.
	self  = run.Owner{PID: 4242, Started: "Sun Dec 13 09:00:00 2026"}
	other = run.Owner{PID: 5353, Started: "Sun Dec 13 08:00:00 2026"}
	user  = actor.Actor{Kind: actor.User}
)

// gates hold the test workflow's activities: an activity whose name has a
// gate waits, once it has written its lines, until the test opens it.
type gates struct {
	mu      sync.Mutex
	waiting map[string]chan struct{}
	reached map[string]chan struct{}
}

func newGates(names ...string) *gates {
	g := &gates{waiting: map[string]chan struct{}{}, reached: map[string]chan struct{}{}}
	for _, n := range names {
		g.waiting[n], g.reached[n] = make(chan struct{}), make(chan struct{})
	}
	return g
}

// pass is where an activity of task waits at its gate.
func (g *gates) pass(t *testing.T, name string) {
	g.mu.Lock()
	open, reached := g.waiting[name], g.reached[name]
	g.mu.Unlock()
	if open == nil {
		return
	}
	close(reached)
	select {
	case <-open:
	case <-time.After(wait):
		t.Errorf("the gate %s was never opened", name)
	}
}

// at waits until an activity reaches the gate name.
func (g *gates) at(t *testing.T, name string) {
	t.Helper()
	select {
	case <-g.reached[name]:
	case <-time.After(wait):
		t.Fatalf("no activity reached the gate %s", name)
	}
}

func (g *gates) open(name string) { close(g.waiting[name]) }

// stepArgs is a test/steps step's: the task it is of, for its gate.
type stepArgs struct {
	Gate string `json:"gate"`
}

// testSteps is test/steps: two checked activities, one and two, whose
// probes say they didn't happen, and two is the pivot. Each writes a line
// on each stream, then waits at its gate (gate:<step> of its args) when it
// has one. do, when set, runs first in each.
func testSteps(t *testing.T, g *gates, do func(ctx context.Context, c activity.Call) error) run.Workflow {
	step := activity.Def{
		Kind: activity.Checked,
		Do: func(ctx context.Context, c activity.Call) (any, error) {
			var a stepArgs
			if err := json.Unmarshal(c.Args, &a); err != nil {
				return nil, err
			}
			if do != nil {
				if err := do(ctx, c); err != nil {
					return nil, err
				}
			}
			fmt.Fprintf(c.Out, "wisp: at %s\n", a.Gate)
			fmt.Fprintf(c.Stdout, "did %s\n", a.Gate)
			g.pass(t, a.Gate)
			return nil, nil
		},
		Probe: func(context.Context, activity.Call) (probe.Outcome, error) { return probe.NotHappened, nil },
		Undo:  func(context.Context, activity.Call) error { return nil },
	}
	return run.Workflow{Name: "test/steps", Version: 1, Activities: map[string]activity.Def{"one": step, "two": step}}
}

// rig is a runner over a temp store, in wispd self.
type rig struct {
	t      *testing.T
	st     *sqlite.Store
	r      *runner.Runner
	wakes  atomic.Int32
	logged *strings.Builder
}

type option func(*runner.Deps)

func newRig(t *testing.T, w run.Workflow, opts ...option) *rig {
	t.Helper()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	g := &rig{t: t, st: st, logged: &strings.Builder{}}
	var mu sync.Mutex
	d := runner.Deps{
		Store:     st,
		Workflows: func(compose.Config) *run.Registry { return run.NewRegistry(w) },
		Self:      self,
		Alive:     func(o run.Owner) (bool, error) { return o == self || o == other, nil },
		Wake:      func() { g.wakes.Add(1) },
		Logf: func(format string, args ...any) {
			mu.Lock()
			defer mu.Unlock()
			fmt.Fprintf(g.logged, format+"\n", args...)
		},
		PollEvery: 10 * time.Millisecond,
	}
	for _, o := range opts {
		o(&d)
	}
	g.r = runner.New(d)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), wait)
		defer cancel()
		g.r.ReleaseAll(ctx)
	})
	return g
}

// begin is a test/steps run on the task n, each step at its gate.
func begin(n int, env ...string) run.Begin {
	key := qidtest.ID[qid.Task](uint64(n))
	plan := run.Plan{Pivot: "two"}
	for _, s := range []string{"one", "two"} {
		plan.Steps = append(plan.Steps, run.Step{Name: s, Args: stepArgs{Gate: fmt.Sprintf("%d:%s", n, s)}})
	}
	if env == nil {
		env = []string{"PATH=" + os.Getenv("PATH")}
	}
	return run.Begin{Workflow: "test/steps", Plan: plan, LockKey: string(key), TaskID: key.Qid(), Task: fmt.Sprintf("feat-%d", n), Env: env}
}

func (g *rig) start(b run.Begin) run.ID {
	g.t.Helper()
	id, err := g.r.Start(actor.With(context.Background(), user), b, runner.Command{})
	if err != nil {
		g.t.Fatal(err)
	}
	return id
}

func (g *rig) get(id run.ID) run.Run {
	g.t.Helper()
	got, err := run.Get(g.st.DB, id)
	if err != nil {
		g.t.Fatal(err)
	}
	return got
}

// all reads a watch until it closes.
func all(t *testing.T, ch <-chan wire.RunUpdate) []wire.RunUpdate {
	t.Helper()
	var out []wire.RunUpdate
	timeout := time.After(wait)
	for {
		select {
		case u, ok := <-ch:
			if !ok {
				return out
			}
			out = append(out, u)
		case <-timeout:
			t.Fatalf("the watch didn't end; it had %+v", out)
		}
	}
}

func (g *rig) watch(id run.ID) <-chan wire.RunUpdate {
	g.t.Helper()
	ch, err := g.r.Watch(context.Background(), id)
	if err != nil {
		g.t.Fatal(err)
	}
	return ch
}

// lines are the updates' lines, each as stream: line.
func lines(us []wire.RunUpdate) []string {
	var out []string
	for _, u := range us {
		if u.Line != "" {
			out = append(out, u.Stream+": "+u.Line)
		}
	}
	return out
}

// end is the watch's last update's end, failing the test when it has none.
func end(t *testing.T, us []wire.RunUpdate) wire.End {
	t.Helper()
	if len(us) == 0 || us[len(us)-1].End == nil {
		t.Fatalf("the watch ended without an end: %+v", us)
	}
	for _, u := range us[:len(us)-1] {
		if u.End != nil {
			t.Errorf("an end before the last update: %+v", us)
		}
	}
	return *us[len(us)-1].End
}

// lastState is the last state the watch gave.
func lastState(t *testing.T, us []wire.RunUpdate) wire.Run {
	t.Helper()
	for i := len(us) - 1; i >= 0; i-- {
		if us[i].State != nil {
			return *us[i].State
		}
	}
	t.Fatalf("the watch gave no state: %+v", us)
	return wire.Run{}
}

func TestStartReturnsOnceTheRunIsStored(t *testing.T) {
	gs := newGates("1:one")
	g := newRig(t, testSteps(t, gs, nil))
	id := g.start(begin(1))
	got := g.get(id)
	if got.State != run.Running || got.Owner != self || got.Task != "feat-1" || got.Caller.Kind != actor.User {
		t.Errorf("the run as Start left it: %+v; want running, owned by wispd, as the user", got)
	}
	gs.at(t, "1:one")
	gs.open("1:one")
	if e := end(t, all(t, g.watch(id))); e.Error != nil {
		t.Errorf("end = %+v, want completed", e.Error)
	}
}

// The lines come as the run wrote them, each with its stream, with the
// run's state at its checkpoints, then the end.
func TestWatchStreamsLinesThenTheEnd(t *testing.T) {
	gs := newGates("1:one")
	g := newRig(t, testSteps(t, gs, nil))
	id := g.start(begin(1))
	ch := g.watch(id)
	gs.at(t, "1:one")
	gs.open("1:one")
	us := all(t, ch)
	if want := []string{"err: wisp: at 1:one", "out: did 1:one", "err: wisp: at 1:two", "out: did 1:two"}; !slices.Equal(lines(us), want) {
		t.Errorf("lines = %q, want %q", lines(us), want)
	}
	if e := end(t, us); e.Error != nil {
		t.Errorf("end = %+v, want completed", e.Error)
	}
	if s := lastState(t, us); s.State != "completed" || s.ID != string(id.Qid()) {
		t.Errorf("last state = %+v, want the run completed", s)
	}
	if us[0].State == nil || us[0].State.State != "running" {
		t.Errorf("first update = %+v, want the run's state as it started", us[0])
	}
}

// keepNone keeps no ended execution's lines (KeepEnded): a late watch
// reads the run from the store.
func keepNone(d *runner.Deps) { d.KeepEnded = time.Nanosecond }

// A watch of a run that has ended, once its lines are no longer kept,
// answers its state and end at once.
func TestWatchOfAnEndedRun(t *testing.T) {
	g := newRig(t, testSteps(t, newGates(), nil), keepNone)
	id := g.start(begin(1))
	all(t, g.watch(id))

	// Again, of this wispd's run, and of a wispd's that started after it ended.
	for _, r := range []*runner.Runner{g.r, runner.New(runner.Deps{Store: g.st, Self: self, PollEvery: time.Hour,
		Workflows: func(compose.Config) *run.Registry { return run.NewRegistry() }})} {
		us := all(t, mustWatch(t, r, id))
		if len(us) != 2 || us[0].State == nil || us[0].State.State != "completed" || us[1].End == nil || us[1].End.Error != nil {
			t.Errorf("watch of an ended run = %+v, want its state, then its end", us)
		}
	}
}

func mustWatch(t *testing.T, r *runner.Runner, id run.ID) <-chan wire.RunUpdate {
	t.Helper()
	ch, err := r.Watch(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return ch
}

// A watcher that comes late gets the lines written since the run began,
// then the rest, as one there from the start does.
func TestTwoWatchersSeeTheSameLines(t *testing.T) {
	gs := newGates("1:one", "1:two")
	g := newRig(t, testSteps(t, gs, nil))
	id := g.start(begin(1))
	first := g.watch(id)
	gs.at(t, "1:one")
	gs.open("1:one")
	gs.at(t, "1:two")
	second := g.watch(id)
	gs.open("1:two")
	a, b := all(t, first), all(t, second)
	if !slices.Equal(lines(a), lines(b)) || len(lines(a)) != 4 {
		t.Errorf("the watchers saw\n%q\n%q\nwant the same four lines", lines(a), lines(b))
	}
	end(t, a)
	end(t, b)
}

// A watcher that goes (the CLI stopped watching) leaves the run going.
func TestAWatcherLeavingDoesntStopTheRun(t *testing.T) {
	gs := newGates("1:one")
	g := newRig(t, testSteps(t, gs, nil))
	id := g.start(begin(1))
	ctx, leave := context.WithCancel(context.Background())
	ch, err := g.r.Watch(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	gs.at(t, "1:one")
	leave()
	all(t, ch) // it closes
	gs.open("1:one")
	if e := end(t, all(t, g.watch(id))); e.Error != nil {
		t.Errorf("end = %+v, want the run completed", e.Error)
	}
	if got := g.get(id); got.State != run.Completed {
		t.Errorf("the run is %s, want completed", got.State)
	}
}

// ReleaseAll lets each run finish the activity it is in, then leaves it
// running with no owner, its next activity not begun, for the next wispd.
// Its watchers' streams stop without an end, so they read it again.
func TestReleaseAllStopsEachRunAfterItsActivity(t *testing.T) {
	gs := newGates("1:one", "2:one")
	g := newRig(t, testSteps(t, gs, nil))
	a, b := g.start(begin(1)), g.start(begin(2))
	gs.at(t, "1:one")
	gs.at(t, "2:one")
	watched := g.watch(a)
	released := make(chan struct{})
	go func() {
		g.r.ReleaseAll(context.Background())
		close(released)
	}()
	select {
	case <-released:
		t.Fatal("ReleaseAll returned while the runs' activities ran")
	case <-time.After(50 * time.Millisecond):
	}
	// While it releases, wispd starts no run.
	if _, err := g.r.Start(actor.With(context.Background(), user), begin(3), runner.Command{}); errs.CodeOf(err) != errs.Conflict ||
		err.Error() != "wispd is restarting; try again in a moment" {
		t.Errorf("Start while releasing = %v, want the conflict", err)
	}
	gs.open("1:one")
	gs.open("2:one")
	select {
	case <-released:
	case <-time.After(wait):
		t.Fatal("ReleaseAll didn't return once the activities had")
	}
	for _, id := range []run.ID{a, b} {
		got := g.get(id)
		if got.State != run.Running || got.Owner != (run.Owner{}) ||
			got.Activities[0].State != activity.Done || got.Activities[1].State != activity.Pending {
			t.Errorf("%s = %s, owner %+v, activities %v; want running, no owner, one done and two not begun",
				got.DisplayID, got.State, got.Owner, []activity.State{got.Activities[0].State, got.Activities[1].State})
		}
	}
	for _, u := range all(t, watched) {
		if u.End != nil {
			t.Errorf("the watch of a released run ended with %+v, want no end", u.End)
		}
	}
}

// Cancel of a run wispd executes sends it Cancel: before the pivot, the
// run is undone, and its end is the cancel's.
func TestCancelUndoesARunWispdExecutesBeforeThePivot(t *testing.T) {
	gs := newGates("1:one")
	g := newRig(t, testSteps(t, gs, nil))
	id := g.start(begin(1))
	ch := g.watch(id)
	gs.at(t, "1:one")
	if _, err := g.r.Cancel(actor.With(context.Background(), user), id, runner.Command{}); err != nil {
		t.Fatal(err)
	}
	gs.open("1:one")
	us := all(t, ch)
	if !slices.Contains(lines(us), "err: wisp: cancelling: finishing one, then undoing") {
		t.Errorf("lines = %q, want the engine's cancelling line", lines(us))
	}
	if e := end(t, us); e.Error == nil || e.Error.Message != "cancelled: test/steps of feat-1 undone" {
		t.Errorf("end = %+v, want the cancel", e.Error)
	}
	if _, err := g.r.Cancel(actor.With(context.Background(), user), id, runner.Command{}); errs.CodeOf(err) != errs.Conflict {
		t.Errorf("Cancel of an ended run = %v, want a conflict", err)
	}
}

// A watch of a run no execution in this wispd holds answers its state as
// it changes, then its end once it ends.
func TestWatchOfARunAnotherProcessRuns(t *testing.T) {
	w := testSteps(t, newGates(), nil)
	g := newRig(t, w)
	theirs := run.New(g.st, run.NewRegistry(w), run.Options{Self: other,
		Alive: func(o run.Owner) (bool, error) { return o == other, nil }})
	r, err := theirs.Start(actor.With(context.Background(), user), begin(1))
	if err != nil {
		t.Fatal(err)
	}
	ch := g.watch(r.ID)
	select {
	case u := <-ch:
		if u.State == nil || u.State.State != "running" || u.State.OwnerPID != other.PID {
			t.Errorf("first update = %+v, want the run, running in its owner", u)
		}
	case <-time.After(wait):
		t.Fatal("no first update")
	}
	if _, err := theirs.Execute(context.Background(), r.ID, nil); err != nil {
		t.Fatal(err)
	}
	us := all(t, ch)
	if e := end(t, us); e.Error != nil || lastState(t, us).State != "completed" {
		t.Errorf("updates = %+v, want the run completed", us)
	}
}

// A parked run waits for you: its watch, once its lines are no longer
// kept, answers its state and the park, and closes.
func TestWatchOfAParkedRun(t *testing.T) {
	w := testSteps(t, newGates(), func(_ context.Context, c activity.Call) error {
		var a stepArgs
		_ = json.Unmarshal(c.Args, &a)
		if strings.HasSuffix(a.Gate, ":two") {
			return errs.New(errs.Conflict, "two found a conflict")
		}
		return nil
	})
	g := newRig(t, w, keepNone)
	b := begin(1)
	b.Plan = run.Plan{Pivot: "one", Steps: []run.Step{{Name: "one", Args: stepArgs{Gate: "1:one"}}, {Name: "two", Args: stepArgs{Gate: "1:two"}}}}
	id := g.start(b)
	if e := end(t, all(t, g.watch(id))); e.Error == nil || e.Error.Code != string(errs.Parked) {
		t.Fatalf("end = %+v, want parked", e.Error)
	}
	us := all(t, g.watch(id))
	if len(us) != 2 || us[0].State == nil || us[0].State.State != "parked" || us[1].End == nil || us[1].End.Error == nil ||
		us[1].End.Error.Code != string(errs.Parked) || !strings.Contains(us[1].End.Error.Message, "parked at two: two found a conflict") {
		t.Errorf("watch of a parked run = %+v, want its state and the park", us)
	}
}

// A run's lines keep their stream: its activities' own, and its scripts'.
func TestARunsLinesKeepTheirStream(t *testing.T) {
	w := testSteps(t, newGates(), func(ctx context.Context, c activity.Call) error {
		var a stepArgs
		_ = json.Unmarshal(c.Args, &a)
		if a.Gate != "1:one" {
			return nil
		}
		return scripts.RunContext(ctx, "teardown", []string{"echo script out; echo script err >&2"}, nil, os.TempDir(), scripts.Env{})
	})
	g := newRig(t, w)
	id := g.start(begin(1))
	got := lines(all(t, g.watch(id)))
	want := []string{"out: script out", "err: script err", "err: wisp: at 1:one", "out: did 1:one", "err: wisp: at 1:two", "out: did 1:two"}
	if len(got) != len(want) || !slices.Contains(got, want[0]) || !slices.Contains(got, want[1]) || !slices.Equal(got[2:], want[2:]) {
		t.Errorf("lines = %q, want %q (the script's two in either order)", got, want)
	}
}

// A run's programs start with its caller's environment, not wispd's: a
// script sees the request's variables, and git the request's PATH and
// GIT_TERMINAL_PROMPT=0. WISP_FORBID_STORE, the CLI's own assertion,
// isn't passed on.
func TestARunSeesItsCallersEnvironment(t *testing.T) {
	t.Setenv("X_ONLY_WISPD", "1")
	bin := t.TempDir()
	calls := filepath.Join(bin, "calls")
	fake := "#!/bin/sh\necho \"$* prompt=$GIT_TERMINAL_PROMPT shell=$X_FROM_SHELL\" >> " + calls + "\nexit 128\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	var saw strings.Builder
	scratch := t.TempDir() // the fake git's folder: no git acts on a real repo
	w := testSteps(t, newGates(), func(ctx context.Context, c activity.Call) error {
		var a stepArgs
		_ = json.Unmarshal(c.Args, &a)
		if a.Gate != "1:one" {
			return nil
		}
		_, _ = git.Fetch(ctx, scratch, "origin", "main")
		_, _ = git.DeleteBranch(ctx, scratch, "feat-x")
		return scripts.RunContext(stdio.WithOutput(ctx, &saw, &saw), "setup",
			[]string{`echo "shell=$X_FROM_SHELL wispd=${X_ONLY_WISPD-none} forbid=${WISP_FORBID_STORE-none}"`}, nil, os.TempDir(), scripts.Env{})
	})
	g := newRig(t, w)
	id := g.start(begin(1, "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "X_FROM_SHELL=1", "WISP_FORBID_STORE=1"))
	if e := end(t, all(t, g.watch(id))); e.Error != nil {
		t.Fatalf("end = %+v", e.Error)
	}
	if got := saw.String(); got != "shell=1 wispd=none forbid=none\n" {
		t.Errorf("the script saw %q", got)
	}
	b, err := os.ReadFile(calls)
	if err != nil || strings.TrimSpace(string(b)) != "-C "+scratch+" fetch --quiet origin main prompt=0 shell=1\n-C "+scratch+" branch -D feat-x prompt= shell=1" {
		t.Errorf("git saw %q (%v)", b, err)
	}
}

// The runner wakes the event dispatcher after each of a run's commits, so
// its events are passed on at once.
func TestTheRunnerWakesTheDispatcher(t *testing.T) {
	g := newRig(t, testSteps(t, newGates(), nil))
	id := g.start(begin(1))
	all(t, g.watch(id))
	// The start, the claim, each activity started and done, and the end.
	if n := g.wakes.Load(); n < 6 {
		t.Errorf("woke the dispatcher %d times, want once a commit", n)
	}
}

// What follows a completed run (Workflow.Completed) runs before its end,
// as its caller, its lines going to the run's watchers.
func TestCompletedFollowsARunThatCompleted(t *testing.T) {
	w := testSteps(t, newGates(), nil)
	w.Completed = func(ctx context.Context, st *sqlite.Store, r run.Run, out, stdout io.Writer) {
		by, _ := actor.From(ctx)
		fmt.Fprintf(stdout, "wisp: %s %s as %s\n", r.Workflow, r.State, by.Kind)
	}
	g := newRig(t, w)
	id := g.start(begin(1))
	us := all(t, g.watch(id))
	if got := lines(us); len(got) != 5 || got[4] != "out: wisp: test/steps completed as user" {
		t.Errorf("lines = %q, want Completed's last", got)
	}
	end(t, us)
}

// A run wispd can't watch is not found.
func TestWatchOfNoRun(t *testing.T) {
	g := newRig(t, testSteps(t, newGates(), nil))
	_, err := g.r.Watch(context.Background(), qidtest.ID[qid.Run](9))
	if errs.CodeOf(err) != errs.NotFound {
		t.Errorf("Watch = %v, want not found", err)
	}
}

// Completed runs with the caller's scope worked out again, as each
// activity does.
func TestCompletedRunsWithTheCallersScope(t *testing.T) {
	w := testSteps(t, newGates(), nil)
	var saw actor.Scope
	w.Completed = func(ctx context.Context, _ *sqlite.Store, _ run.Run, _, _ io.Writer) {
		by, _ := actor.From(ctx)
		saw = by.Scope
	}
	scoped := actor.Scope{Tasks: []string{"feat-1"}, Worktrees: []string{}}
	g := newRig(t, w, func(d *runner.Deps) {
		d.Scope = func(sqlite.Tx, actor.Actor) (actor.Scope, error) { return scoped, nil }
	})
	end(t, all(t, g.watch(g.start(begin(1)))))
	if !slices.Equal(saw.Tasks, scoped.Tasks) {
		t.Errorf("Completed's caller's scope = %+v, want %+v", saw, scoped)
	}
}

// wispd.log says what happens to a run ReleaseAll stops: the next wispd
// finishes it.
func TestTheLogSaysTheNextWispdFinishesAReleasedRun(t *testing.T) {
	gs := newGates("1:one")
	g := newRig(t, testSteps(t, gs, nil))
	id := g.start(begin(1))
	gs.at(t, "1:one")
	released := make(chan struct{})
	go func() {
		defer close(released)
		g.r.ReleaseAll(context.Background())
	}()
	g.releasing()
	gs.open("1:one")
	<-released
	want := "wispd: run " + id.DisplayID() + " stopped: released as wispd stopped; the next wispd finishes the run\n"
	if !strings.Contains(g.logged.String(), want) {
		t.Errorf("the log is %q, want %q", g.logged.String(), want)
	}
}

// A watch that comes only after the run ended, as a client's that posted
// the start of a quick run and then opened the watch, gets every line the
// run wrote, on its stream, then its end, as one there from the start.
func TestAWatchAfterTheRunEndedGetsItsLinesAndEnd(t *testing.T) {
	g := newRig(t, testSteps(t, newGates(), nil))
	id := g.start(begin(1))
	for deadline := time.Now().Add(wait); g.r.Runs(id); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the run never ended")
		}
	}
	us := all(t, g.watch(id))
	if want := []string{"err: wisp: at 1:one", "out: did 1:one", "err: wisp: at 1:two", "out: did 1:two"}; !slices.Equal(lines(us), want) {
		t.Errorf("lines = %q, want %q", lines(us), want)
	}
	if e := end(t, us); e.Error != nil {
		t.Errorf("end = %+v, want completed", e.Error)
	}
}

// parkAtTwo is a run on task 1 whose pivot, one, is done and whose
// second activity, two, finds a conflict, so it parks: past its pivot,
// so it may be abandoned.
func parkAtTwo(t *testing.T) (*rig, run.ID) {
	t.Helper()
	w := testSteps(t, newGates(), func(_ context.Context, c activity.Call) error {
		var a stepArgs
		_ = json.Unmarshal(c.Args, &a)
		if strings.HasSuffix(a.Gate, ":two") {
			return errs.New(errs.Conflict, "two found a conflict")
		}
		return nil
	})
	g := newRig(t, w)
	b := begin(1)
	b.Plan = run.Plan{Pivot: "one", Steps: []run.Step{{Name: "one", Args: stepArgs{Gate: "1:one"}}, {Name: "two", Args: stepArgs{Gate: "1:two"}}}}
	id := g.start(b)
	if e := end(t, all(t, g.watch(id))); e.Error == nil || e.Error.Code != string(errs.Parked) {
		t.Fatalf("end = %+v, want parked", e.Error)
	}
	return g, id
}

// A run abandoned soon after it parked here is watched as abandoned:
// failed, not the park its execution here ended with.
func TestAWatchAfterAnAbandonShowsTheAbandon(t *testing.T) {
	g, id := parkAtTwo(t)
	if _, err := g.r.Abandon(actor.With(context.Background(), user), id, runner.Command{}); err != nil {
		t.Fatal(err)
	}
	us := all(t, g.watch(id))
	if s := lastState(t, us); s.State != "failed" {
		t.Errorf("the watch's last state is %q, want failed", s.State)
	}
	if e := end(t, us); e.Error == nil || e.Error.Code == string(errs.Parked) {
		t.Errorf("end = %+v, want the abandon's failure, not the park", e.Error)
	}
}
