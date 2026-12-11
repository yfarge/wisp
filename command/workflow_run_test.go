package command

import (
	"context"
	"errors"
	"os"
	"strconv"
	"syscall"
	"testing"

	"wisp/config"
	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/probe"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/gateway/sqlite"
)

// withWorkflow adds w to workflows() for this test.
func withWorkflow(t *testing.T, w run.Workflow) {
	t.Helper()
	saved := testWorkflows
	testWorkflows = append(append([]func(*sqlite.Store, *config.Config) run.Workflow{}, saved...),
		func(*sqlite.Store, *config.Config) run.Workflow { return w })
	t.Cleanup(func() { testWorkflows = saved })
}

// twoSteps is test/two: a, its pivot, then b, which fails with a
// conflict when failB is set, so the run parks.
func twoSteps(failB bool) run.Workflow {
	ok := func(context.Context, activity.Call) (any, error) { return nil, nil }
	b := ok
	if failB {
		b = func(context.Context, activity.Call) (any, error) {
			return nil, errs.New(errs.Conflict, "b found a change")
		}
	}
	notYet := func(context.Context, activity.Call) (probe.Outcome, error) { return probe.NotHappened, nil }
	return run.Workflow{Name: "test/two", Version: 1, Activities: map[string]activity.Def{
		"a": {Kind: activity.Checked, Do: ok, Probe: notYet},
		"b": {Kind: activity.Checked, Do: b, Probe: notYet},
	}}
}

// startTwo starts test/two on task K as by.
func startTwo(st *sqlite.Store, cfg *config.Config, by actor.Actor) (run.Run, error) {
	return startRun(context.Background(), st, cfg, by, run.Begin{
		Workflow: "test/two", Plan: run.Plan{Steps: []run.Step{{Name: "a"}, {Name: "b"}}, Pivot: "a"},
		LockKey: "test:K", TaskID: "test:K", Task: "K",
	})
}

// storeAndConfig opens an isolated state's store and config.
func storeAndConfig(t *testing.T) (*sqlite.Store, *config.Config) {
	t.Helper()
	isolatedState(t)
	cfg, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	st, err := openStore()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st, cfg
}

// A run nobody executes has no owner: it reads as interrupted. Only the
// user or its own caller may finish it (Decision 12); anyone else gets a
// conflict naming who started it, and the run is left as it is.
func TestStartRunLeavesAnotherCallersInterruptedRun(t *testing.T) {
	withWorkflow(t, twoSteps(false))
	agentOf := func(name string) actor.Actor {
		return actor.Actor{Kind: actor.Agent, Task: name, TaskID: "qid::task:" + name}
	}
	for _, c := range []struct {
		name       string
		holder, by actor.Actor
		startedBy  string
	}{
		{"the user's run, an agent", actor.Actor{Kind: actor.User}, agentOf("P"), "the user"},
		{"an agent's, another agent", agentOf("P"), agentOf("Q"), "an agent of P"},
		{"a paneless agent's, an agent of P", actor.Actor{Kind: actor.Agent}, agentOf("P"), "an agent"},
	} {
		t.Run(c.name, func(t *testing.T) {
			st, cfg := storeAndConfig(t)
			held, err := startTwo(st, cfg, c.holder)
			if err != nil {
				t.Fatal(err)
			}
			_, err = startTwo(st, cfg, c.by)
			want := "K has an unfinished test/two started by " + c.startedBy + "; ask the user"
			if errs.CodeOf(err) != errs.Conflict || err.Error() != want {
				t.Errorf("startRun = %v, want the conflict %q", err, want)
			}
			if now, err := run.Get(st.DB, held.ID); err != nil || now.State != run.Running || now.Epoch != held.Epoch {
				t.Errorf("the held run is %+v (%v), want it untouched", now, err)
			}
		})
	}
}

// A parked holder is Start's error as it is, whoever asks.
func TestStartRunMeetsAParkedRun(t *testing.T) {
	withWorkflow(t, twoSteps(true))
	st, cfg := storeAndConfig(t)
	r, err := startTwo(st, cfg, actor.Actor{Kind: actor.User})
	if err != nil {
		t.Fatal(err)
	}
	e, err := newEngine(st, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	var parked *run.ParkedError
	if _, err := e.Execute(context.Background(), r.ID, nil); !errors.As(err, &parked) {
		t.Fatalf("Execute = %v, want it parked", err)
	}
	_, err = startTwo(st, cfg, actor.Actor{Kind: actor.User})
	want := "K has a parked test/two run: wisp workflow show " + r.DisplayID
	if errs.CodeOf(err) != errs.Parked || err.Error() != want {
		t.Errorf("startRun = %v, want %q", err, want)
	}
}

// The engine owns a run as this process: its pid and its start time.
func TestNewEngineOwnsRunsAsThisProcess(t *testing.T) {
	var owner [2]string
	saved := testWorkflows
	testWorkflows = []func(*sqlite.Store, *config.Config) run.Workflow{func(st *sqlite.Store, _ *config.Config) run.Workflow {
		w := twoSteps(false)
		a := w.Activities["a"]
		a.Do = func(context.Context, activity.Call) (any, error) {
			return nil, st.DB.QueryRow("SELECT owner_pid, owner_started FROM workflow_run").Scan(&owner[0], &owner[1])
		}
		w.Activities["a"] = a
		return w
	}}
	t.Cleanup(func() { testWorkflows = saved })
	st, cfg := storeAndConfig(t)
	r, err := startTwo(st, cfg, actor.Actor{Kind: actor.User})
	if err != nil {
		t.Fatal(err)
	}
	e, err := newEngine(st, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := e.Execute(context.Background(), r.ID, nil); err != nil || got.State != run.Completed {
		t.Fatalf("Execute = %v, %v; want completed", got.State, err)
	}
	if owner[0] != strconv.Itoa(os.Getpid()) || owner[1] == "" {
		t.Errorf("the run's owner while it ran: pid %s started %q, want this process (%d) with its start time", owner[0], owner[1], os.Getpid())
	}
}

func TestRelaySignals(t *testing.T) {
	in := make(chan os.Signal)
	out := make(chan run.Signal)
	done := make(chan struct{})
	defer close(done)
	defaults := 0
	go relaySignals(in, out, done, func() { defaults++ })
	for _, c := range []struct {
		s        os.Signal
		want     run.Signal
		defaults int
	}{
		{os.Interrupt, run.Cancel, 0},
		{syscall.SIGTERM, run.Release, 0},
		{os.Interrupt, run.Park, 1},
		{syscall.SIGHUP, run.Release, 1},
	} {
		in <- c.s
		if got := <-out; got != c.want || defaults != c.defaults {
			t.Errorf("%v: got %v with %d resets, want %v with %d", c.s, got, defaults, c.want, c.defaults)
		}
	}
}

func TestCouldntFinish(t *testing.T) {
	r := run.Run{Workflow: "remove", Task: "K", DisplayID: "abcd1234", State: run.Parked, Reason: "boom",
		Activities: []activity.Row{{Seq: 1, Name: "trash", State: activity.Done}, {Seq: 2, Name: "forget", State: activity.Failed}}}
	if got, want := couldntFinish(r, &run.ParkedError{Run: r}),
		"wisp: couldn't finish remove of K: parked at forget: boom; wisp workflow show abcd1234"; got != want {
		t.Errorf("parked: %q, want %q", got, want)
	}
	r.State = run.Failed
	if got, want := couldntFinish(r, errors.New("no such branch")),
		"wisp: couldn't finish remove of K: no such branch; wisp workflow show abcd1234"; got != want {
		t.Errorf("failed: %q, want %q", got, want)
	}
}
