package command

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"syscall"
	"testing"
	"time"

	"wisp/config"
	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/probe"
	policycheck "wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-task/task/tasktest"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/wire"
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

// A run whose owner stopped before it finished reads as interrupted. Only
// the user or its own caller may finish it (Decision 12); anyone else gets
// a conflict naming who started it, and the run is left as it is.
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
			// Its owner stopped: as a hang-up leaves it.
			if _, err := st.DB.Exec("UPDATE workflow_run SET owner_pid = NULL, owner_started = NULL WHERE id = ?", string(held.ID)); err != nil {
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

// whoRan is test/who: one local activity that records the caller in its
// context, and whether that caller may set the outcome of target, which
// refuses an agent outside its task and its sub tasks.
func whoRan(target string, got *actor.Actor, refusal *error) run.Workflow {
	return run.Workflow{Name: "test/who", Version: 1, Activities: map[string]activity.Def{
		"who": {Kind: activity.Local, Do: func(ctx context.Context, _ activity.Call) (any, error) {
			*got, _ = actor.From(ctx)
			*refusal = policycheck.Check(ctx, "task", "set-about", policycheck.Facts{Task: target})
			return nil, nil
		}},
	}}
}

// A run executes as the caller stored with it: an agent of P, with its
// scope worked out again from P, so it may act on P's sub task C. The
// context Execute gets carries no caller, so the caller can only come
// from the run's row. An agent whose task is gone, or whose task id
// isn't one, has an empty scope, and is refused.
func TestARunExecutesAsItsStoredAgentWithItsScope(t *testing.T) {
	for _, c := range []struct {
		name      string
		taskID    func(p, child task.ID) string
		wantScope func(p, child task.ID) []string
	}{
		{"an agent of P", func(p, _ task.ID) string { return string(p) },
			func(p, child task.ID) []string { return []string{string(p), string(child)} }},
		{"an agent of a task that's gone", func(task.ID, task.ID) string { return "qid::task:0190e5d2-7c1a-7b6e-8f00-000000000000" },
			func(task.ID, task.ID) []string { return nil }},
		{"an agent whose task id isn't one", func(task.ID, task.ID) string { return "P" },
			func(task.ID, task.ID) []string { return nil }},
	} {
		t.Run(c.name, func(t *testing.T) {
			var got actor.Actor
			var refusal error
			var target string
			saved := testWorkflows
			testWorkflows = []func(*sqlite.Store, *config.Config) run.Workflow{func(*sqlite.Store, *config.Config) run.Workflow {
				return whoRan(target, &got, &refusal)
			}}
			t.Cleanup(func() { testWorkflows = saved })
			st, cfg := storeAndConfig(t)
			now := time.Now()
			p, err := tasktest.MakeTask(st, "P", "/tmp/P", now, "")
			if err != nil {
				t.Fatal(err)
			}
			child, err := tasktest.MakeTask(st, "C", "/tmp/C", now, p)
			if err != nil {
				t.Fatal(err)
			}
			target = string(child)
			by := actor.Actor{Kind: actor.Agent, Task: "P", TaskID: c.taskID(p, child)}
			r, err := startRun(context.Background(), st, cfg, by, run.Begin{
				Workflow: "test/who", Plan: run.Plan{Steps: []run.Step{{Name: "who"}}}, LockKey: "test:K", TaskID: "test:K", Task: "K",
			})
			if err != nil {
				t.Fatal(err)
			}
			e, err := newEngine(st, cfg, nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := e.Execute(context.Background(), r.ID, nil); err != nil {
				t.Fatalf("Execute: %v", err)
			}
			if got.Kind != actor.Agent || got.TaskID != by.TaskID {
				t.Errorf("the activity ran as %+v, want the agent with task %s", got, by.TaskID)
			}
			want := c.wantScope(p, child)
			if !slices.Equal(got.Scope.Tasks, want) {
				t.Errorf("its scope's tasks are %v, want %v", got.Scope.Tasks, want)
			}
			if want != nil && refusal != nil {
				t.Errorf("setting C's outcome was refused: %v", refusal)
			}
			if want == nil && errs.CodeOf(refusal) != errs.RefusedForAgent {
				t.Errorf("setting C's outcome: %v, want it refused", refusal)
			}
		})
	}
}

// A run that has just started is its starting process's: it reads as
// running, never interrupted, until that process stops.
func TestAJustStartedRunIsntInterrupted(t *testing.T) {
	withWorkflow(t, twoSteps(false))
	st, cfg := storeAndConfig(t)
	r, err := startTwo(st, cfg, actor.Actor{Kind: actor.User})
	if err != nil {
		t.Fatal(err)
	}
	got, err := run.Get(st.DB, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if s := wireRun(got, liveOwner).State; s != "running" || got.Owner.PID != os.Getpid() {
		t.Errorf("just started, the run reads %s, owner pid %d; want running, this process (%d)", s, got.Owner.PID, os.Getpid())
	}
}

// A hand-off releases the run before it spawns `wisp _run`, so the child
// can claim it while this process, its starter, still runs.
func TestHandOffReleasesTheRunFirst(t *testing.T) {
	withWorkflow(t, twoSteps(false))
	st, cfg := storeAndConfig(t)
	r, err := startTwo(st, cfg, actor.Actor{Kind: actor.User})
	if err != nil {
		t.Fatal(err)
	}
	e, err := newEngine(st, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	var atSpawn run.Run
	saved := spawnRun
	spawnRun = func(args, _ []string, _ string) error {
		if want := []string{"_run", string(r.ID), "--detached"}; !slices.Equal(args, want) {
			t.Errorf("spawned %q, want %q", args, want)
		}
		atSpawn, err = run.Get(st.DB, r.ID)
		return err
	}
	t.Cleanup(func() { spawnRun = saved })
	stdoutOf(t, func() { err = handOff(e, r) })
	if err != nil {
		t.Fatal(err)
	}
	if atSpawn.Owner != (run.Owner{}) || atSpawn.State != run.Running {
		t.Errorf("at the spawn the run is %s, owned by %+v; want running, released", atSpawn.State, atSpawn.Owner)
	}
}

// The user meeting an interrupted run finishes it first, in a child, then
// starts theirs. Here the child is stubbed: the run is finished in this
// process, as `wisp _run` would.
func TestStartRunFinishesAnInterruptedRunFirst(t *testing.T) {
	withWorkflow(t, twoSteps(false))
	st, cfg := storeAndConfig(t)
	held, err := startTwo(st, cfg, actor.Actor{Kind: actor.User})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec("UPDATE workflow_run SET owner_pid = NULL, owner_started = NULL WHERE id = ?", string(held.ID)); err != nil {
		t.Fatal(err)
	}
	var finished []run.ID
	saved := resumeInChild
	resumeInChild = func(r run.Run) error {
		finished = append(finished, r.ID)
		e, err := newEngine(st, cfg, nil)
		if err != nil {
			return err
		}
		_, err = e.Execute(context.Background(), r.ID, nil)
		return err
	}
	t.Cleanup(func() { resumeInChild = saved })

	var started run.Run
	stderrOf(t, func() { started, err = startTwo(st, cfg, actor.Actor{Kind: actor.User}) })
	if err != nil || started.ID == held.ID || !slices.Equal(finished, []run.ID{held.ID}) {
		t.Errorf("startRun = %v, %v; finished %v; want the held run finished first, then a new one", started.ID, err, finished)
	}
}

// The user meeting a run interrupted while it was undone finishes its
// undo first, saying so, then starts theirs: the run ends cancelled, which
// its child reports as an error, and holds the task no more.
func TestStartRunFinishesAnInterruptedUndoFirst(t *testing.T) {
	withWorkflow(t, twoSteps(false))
	st, cfg := storeAndConfig(t)
	held, err := startTwo(st, cfg, actor.Actor{Kind: actor.User})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec("UPDATE workflow_run SET state = 'undoing', undo = 1, cancel = 1, owner_pid = NULL, owner_started = NULL WHERE id = ?",
		string(held.ID)); err != nil {
		t.Fatal(err)
	}
	saved := resumeInChild
	resumeInChild = func(r run.Run) error {
		e, err := newEngine(st, cfg, nil)
		if err != nil {
			return err
		}
		if _, err := e.Execute(context.Background(), r.ID, nil); err != nil {
			return errs.Quiet(errs.Internal) // as runInChild gives a child that failed
		}
		return nil
	}
	t.Cleanup(func() { resumeInChild = saved })

	var started run.Run
	said := stderrOf(t, func() { started, err = startTwo(st, cfg, actor.Actor{Kind: actor.User}) })
	if err != nil || started.ID == held.ID {
		t.Fatalf("startRun = %v, %v; want the held run's undo finished first, then a new run", started.ID, err)
	}
	if got, err := run.Get(st.DB, held.ID); err != nil || got.State != run.Cancelled {
		t.Errorf("the held run is %s, %v; want cancelled", got.State, err)
	}
	if want := "wisp: finishing the undo of the " + held.Workflow + " of " + held.Task + " first (run " + held.DisplayID + ")\n" +
		"wisp: the " + held.Workflow + " of " + held.Task + " is undone; going on\n"; said != want {
		t.Errorf("stderr %q, want %q", said, want)
	}
}

// undoingRun starts b as the user, then leaves it as a run cut short
// partway through its undo: cancelled, undoing, with no owner. Its
// activities were never done, so finishing the undo undoes nothing and
// ends the run cancelled.
func undoingRun(t *testing.T, st *sqlite.Store, cfg *config.Config, b run.Begin) run.Run {
	t.Helper()
	e, err := newEngine(st, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	r, err := e.Start(actor.With(context.Background(), actor.Actor{Kind: actor.User}), b)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec("UPDATE workflow_run SET state = 'undoing', undo = 1, cancel = 1, owner_pid = NULL, owner_started = NULL WHERE id = ?",
		string(r.ID)); err != nil {
		t.Fatal(err)
	}
	return r
}

// finishInThisProcess has resumeInChild execute the run here, as the
// wisp _run child would, failing as runInChild does for a run that
// doesn't complete.
func finishInThisProcess(t *testing.T, st *sqlite.Store, cfg *config.Config) {
	t.Helper()
	saved := resumeInChild
	resumeInChild = func(r run.Run) error {
		e, err := newEngine(st, cfg, nil)
		if err != nil {
			return err
		}
		if _, err := e.Execute(context.Background(), r.ID, nil); err != nil {
			return errs.Quiet(errs.Internal)
		}
		return nil
	}
	t.Cleanup(func() { resumeInChild = saved })
}

// addTaskIn records a task called name with a backend worktree, in
// cfg's tasks folder, so commands don't take it for the old layout.
func addTaskIn(t *testing.T, st *sqlite.Store, cfg *config.Config, name string) *task.Worktree {
	t.Helper()
	dir := filepath.Join(cfg.TasksDir, name)
	if err := os.MkdirAll(filepath.Join(dir, "backend"), 0o755); err != nil {
		t.Fatal(err)
	}
	w := &task.Worktree{Name: name, Repo: "github.com/acme/backend", RepoName: "backend", Path: filepath.Join(dir, "backend")}
	if err := recordAdd(st, w, dir, actor.Actor{Kind: actor.User}, ""); err != nil {
		t.Fatal(err)
	}
	return w
}

// wireRun is api.RunOf's copy: a run's caller names its agent there too.
func TestWireRunCarriesTheCallersAgent(t *testing.T) {
	r := run.Run{Caller: actor.Actor{Kind: actor.Agent, Task: "P", TaskID: "qid::task:p", Pane: "qid::pane:p", AgentID: "qid::agent:a"}}
	want := wire.Caller{Kind: "agent", Task: "P", TaskID: "qid::task:p", Pane: "qid::pane:p", AgentID: "qid::agent:a"}
	if got := wireRun(r, liveOwner).Caller; got != want {
		t.Errorf("wireRun's caller = %+v, want %+v", got, want)
	}
}
