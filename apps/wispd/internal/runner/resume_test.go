package runner_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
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
	"wisp/lib/common/stdio"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/lock"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-task/task/tasktest"
	"wisp/lib/gateway/sqlite"
)

// gone is a process that ran runs and has stopped: no runner's Alive
// knows it.
var gone = run.Owner{PID: 6464, Started: "Sun Dec 13 07:00:00 2026"}

// resumeArgs are a test/resume step's arguments: the task it acts on.
type resumeArgs struct {
	Task string `json:"task"`
}

// journal records what test/resume's activities did, as "do one",
// "undo one", and what each Do saw: who ran it and the environment.
type journal struct {
	mu  sync.Mutex
	did []string
	saw map[string]string // by step: the caller and what the environment held
}

func newJournal() *journal { return &journal{saw: map[string]string{}} }

func (j *journal) add(s string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.did = append(j.did, s)
}

func (j *journal) list() []string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return slices.Clone(j.did)
}

func (j *journal) seen(step string) string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.saw[step]
}

// testResume is test/resume: two checked activities, one and two, whose
// probes say they didn't happen. Each Do first asks the policy whether
// its caller may set its task's outcome line, so a task outside the
// caller's scope refuses it, then records itself, its caller and two
// variables of its environment. Each Undo records itself.
func testResume(j *journal) run.Workflow {
	step := func(name string) activity.Def {
		return activity.Def{
			Kind: activity.Checked,
			Do: func(ctx context.Context, c activity.Call) (any, error) {
				var a resumeArgs
				if err := json.Unmarshal(c.Args, &a); err != nil {
					return nil, err
				}
				if err := check.Check(ctx, "task", "set-about", check.Facts{Task: a.Task}); err != nil {
					return nil, err
				}
				by, _ := actor.From(ctx)
				j.mu.Lock()
				j.did = append(j.did, "do "+name)
				j.saw[name] = fmt.Sprintf("%s of %s, scope %v; shell=%s secret=%s", by.Kind, by.Task, by.Scope.Tasks,
					stdio.Getenv(ctx, "X_FROM_SHELL"), stdio.Getenv(ctx, "X_API_TOKEN"))
				j.mu.Unlock()
				return nil, nil
			},
			Probe: func(context.Context, activity.Call) (probe.Outcome, error) { return probe.NotHappened, nil },
			Undo: func(context.Context, activity.Call) error {
				j.add("undo " + name)
				return nil
			},
		}
	}
	return run.Workflow{Name: "test/resume", Version: 1, Activities: map[string]activity.Def{"one": step("one"), "two": step("two")}}
}

// resumeRig is a runner over a temp store whose registry has test/resume
// and test/steps.
func resumeRig(t *testing.T, j *journal, opts ...option) *rig {
	t.Helper()
	w := testResume(j)
	steps := testSteps(t, newGates(), nil)
	return newRig(t, w, append([]option{func(d *runner.Deps) {
		d.Workflows = func(compose.Config) *run.Registry { return run.NewRegistry(w, steps) }
	}}, opts...)...)
}

// storedRun is a test/resume run as a process that has stopped left it.
type storedRun struct {
	task    string  // its task's name
	taskID  qid.Qid // its task, which it locks
	by      actor.Actor
	state   run.State // running, undoing or parked
	cancel  bool      // undoing: it was cancelled
	undo    bool      // parked: in its undo
	owner   run.Owner
	pivot   int
	one     activity.State // the first activity's state; the second's is pending
	env     []string
	flow    string // the workflow; test/resume when ""
	version int
}

// store writes s, its activities and its lock as a stopped process left
// them, and gives the run's id.
func store(t *testing.T, st *sqlite.Store, s storedRun) run.ID {
	t.Helper()
	now := time.Now()
	id := qid.NewOf[qid.Run](now)
	if s.flow == "" {
		s.flow, s.version = "test/resume", 1
	}
	args, err := json.Marshal(resumeArgs{Task: string(s.taskID)})
	if err != nil {
		t.Fatal(err)
	}
	r := run.Run{
		ID: id, DisplayID: id.DisplayID(), Workflow: s.flow, Version: s.version, TaskID: s.taskID, Task: s.task,
		Caller: s.by, Env: s.env, State: s.state, Pivot: s.pivot, Owner: s.owner, Epoch: 3,
		Cancel: s.cancel, Undo: s.state == run.Undoing || s.undo, StartedAt: now, UpdatedAt: now,
		Activities: []activity.Row{
			{Seq: 1, Name: "one", Kind: activity.Checked, Args: args, State: s.one, Attempts: 1},
			{Seq: 2, Name: "two", Kind: activity.Checked, Args: args, State: activity.Pending},
		},
	}
	if s.state == run.Parked {
		r.Reason, r.ParkedSeq = "two found a conflict", 2
	}
	tx, err := st.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := run.Insert(tx, r); err != nil {
		t.Fatal(err)
	}
	if _, err := lock.Take(tx, string(s.taskID), id.Qid()); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return id
}

// resume runs ResumeUnfinished, failing the test on its error.
func (g *rig) resume() int {
	g.t.Helper()
	n, err := g.r.ResumeUnfinished(context.Background())
	if err != nil {
		g.t.Fatal(err)
	}
	return n
}

// A run a process left running at its second activity when it stopped
// is finished by the wispd that starts next: as its caller, with its
// stored environment, which has no secret-named variable (wispd's own
// environment isn't the run's), and without its first activity again.
func TestARunInterruptedBeforeWispdStartedIsFinished(t *testing.T) {
	t.Setenv("X_API_TOKEN", "wispd's own")
	j := newJournal()
	g := resumeRig(t, j)
	key := qid.NewOf[qid.Task](time.Now())
	id := store(t, g.st, storedRun{task: "feat-1", taskID: key.Qid(), by: user, state: run.Running, owner: gone, pivot: 2,
		one: activity.Done, env: []string{"PATH=" + os.Getenv("PATH"), "X_FROM_SHELL=1", "X_API_TOKEN=the caller's"}})

	if n := g.resume(); n != 1 {
		t.Errorf("ResumeUnfinished = %d, want 1", n)
	}
	if e := end(t, all(t, g.watch(id))); e.Error != nil {
		t.Fatalf("end = %+v, want completed", e.Error)
	}
	if got := g.get(id); got.State != run.Completed {
		t.Errorf("the run is %s, want completed", got.State)
	}
	if did := j.list(); !slices.Equal(did, []string{"do two"}) {
		t.Errorf("the activities did %q, want only two: one was done", did)
	}
	if saw := j.seen("two"); saw != "user of , scope []; shell=1 secret=" {
		t.Errorf("two saw %q, want the user, the stored environment and no secret", saw)
	}
	r := g.get(id)
	if want := fmt.Sprintf("wispd: resuming %s (test/resume of feat-1)", r.DisplayID); !strings.Contains(g.logged.String(), want) {
		t.Errorf("the log is %q, want %q", g.logged.String(), want)
	}
}

// A run stored with no environment (nil, as migration 20 left stage 6's,
// or empty) resumes with wispd's own, less what a run never stores: no
// secret-named variable, no agent's variable, never wispd's environment
// as it is.
func TestARunStoredWithNoEnvironmentResumesWithoutWispdsSecrets(t *testing.T) {
	t.Setenv("X_API_TOKEN", "wispd's own")
	t.Setenv("X_FROM_SHELL", "wispd")
	t.Setenv(actor.EnvAIAgent, "wispd's")
	for _, c := range []struct {
		name string
		env  []string
	}{{"nil", nil}, {"empty", []string{}}} {
		t.Run(c.name, func(t *testing.T) {
			j := newJournal()
			var agentVar string
			w := testResume(j)
			two := w.Activities["two"]
			do := two.Do
			two.Do = func(ctx context.Context, call activity.Call) (any, error) {
				agentVar = stdio.Getenv(ctx, actor.EnvAIAgent)
				return do(ctx, call)
			}
			w.Activities["two"] = two
			g := resumeRig(t, j, func(d *runner.Deps) {
				d.Workflows = func(compose.Config) *run.Registry { return run.NewRegistry(w) }
			})
			key := qid.NewOf[qid.Task](time.Now())
			id := store(t, g.st, storedRun{task: "feat-1", taskID: key.Qid(), by: user, state: run.Running, owner: gone,
				pivot: 2, one: activity.Done, env: c.env})
			if n := g.resume(); n != 1 {
				t.Errorf("ResumeUnfinished = %d, want 1", n)
			}
			if e := end(t, all(t, g.watch(id))); e.Error != nil {
				t.Fatalf("end = %+v, want completed", e.Error)
			}
			if saw := j.seen("two"); saw != "user of , scope []; shell=wispd secret=" {
				t.Errorf("two saw %q, want wispd's environment without its secret", saw)
			}
			if agentVar != "" {
				t.Errorf("two saw %s=%q, want no agent's variable", actor.EnvAIAgent, agentVar)
			}
		})
	}
}

// A run left undoing is undone to the end: what it did is undone, nothing
// is done again, and it ends as its undo would have, cancelled.
func TestAnUndoingRunIsUndoneToTheEnd(t *testing.T) {
	j := newJournal()
	g := resumeRig(t, j)
	key := qid.NewOf[qid.Task](time.Now())
	id := store(t, g.st, storedRun{task: "feat-1", taskID: key.Qid(), by: user, state: run.Undoing, cancel: true,
		owner: gone, pivot: 2, one: activity.Done, env: []string{"PATH=" + os.Getenv("PATH")}})

	if n := g.resume(); n != 1 {
		t.Errorf("ResumeUnfinished = %d, want 1", n)
	}
	if e := end(t, all(t, g.watch(id))); e.Error == nil || e.Error.Message != "cancelled: test/resume of feat-1 undone" {
		t.Errorf("end = %+v, want the cancel", e.Error)
	}
	got := g.get(id)
	if got.State != run.Cancelled || got.Activities[0].State != activity.Undone || got.Activities[1].State != activity.Pending {
		t.Errorf("the run = %s, %s %s; want cancelled, one undone, two not begun", got.State, got.Activities[0].State, got.Activities[1].State)
	}
	if did := j.list(); !slices.Equal(did, []string{"undo one"}) {
		t.Errorf("the activities did %q, want one undone", did)
	}
}

// A run parked in its undo, resumed by hand (wisp workflow resume),
// finishes the undo: what it did is undone, nothing is done again, and it
// ends as its undo would have, cancelled.
func TestResumingARunParkedInItsUndoFinishesTheUndo(t *testing.T) {
	j := newJournal()
	g := resumeRig(t, j)
	key := qid.NewOf[qid.Task](time.Now())
	id := store(t, g.st, storedRun{task: "feat-1", taskID: key.Qid(), by: user, state: run.Parked, undo: true, cancel: true,
		owner: gone, pivot: 2, one: activity.Done, env: []string{"PATH=" + os.Getenv("PATH")}})

	if _, err := g.r.Resume(actor.With(context.Background(), user), id, runner.Command{}); err != nil {
		t.Fatalf("Resume = %v, want nil", err)
	}
	if e := end(t, all(t, g.watch(id))); e.Error == nil || e.Error.Message != "cancelled: test/resume of feat-1 undone" {
		t.Errorf("end = %+v, want the cancel", e.Error)
	}
	got := g.get(id)
	if got.State != run.Cancelled || got.Activities[0].State != activity.Undone || got.Activities[1].State != activity.Pending {
		t.Errorf("the run = %s, %s %s; want cancelled, one undone, two not begun", got.State, got.Activities[0].State, got.Activities[1].State)
	}
	if did := j.list(); !slices.Equal(did, []string{"undo one"}) {
		t.Errorf("the activities did %q, want one undone", did)
	}
}

// A parked run waits for you: wispd neither claims it nor runs it, nor
// a run whose owner still runs.
func TestAParkedRunWaits(t *testing.T) {
	j := newJournal()
	g := resumeRig(t, j)
	parked := store(t, g.st, storedRun{task: "feat-1", taskID: qid.NewOf[qid.Task](time.Now()).Qid(), by: user,
		state: run.Parked, owner: gone, pivot: 1, one: activity.Done})
	live := store(t, g.st, storedRun{task: "feat-2", taskID: qid.NewOf[qid.Task](time.Now()).Qid(), by: user,
		state: run.Running, owner: other, pivot: 2, one: activity.Done})
	before := map[run.ID]run.Run{parked: g.get(parked), live: g.get(live)}

	if n := g.resume(); n != 0 {
		t.Errorf("ResumeUnfinished = %d, want 0", n)
	}
	for id, was := range before {
		if g.r.Runs(id) {
			t.Errorf("wispd has %s, want no execution here to hold it", id.DisplayID())
		}
		if got := g.get(id); got.State != was.State || got.Owner != was.Owner || got.Epoch != was.Epoch {
			t.Errorf("%s is %s, owner %+v, epoch %d; want it as it was: %s, %+v, %d",
				got.DisplayID, got.State, got.Owner, got.Epoch, was.State, was.Owner, was.Epoch)
		}
	}
	if did := j.list(); len(did) != 0 {
		t.Errorf("the activities did %q, want nothing", did)
	}
}

// A run of a workflow wispd doesn't run (a newer build's, once an older
// one is installed again) is left, untouched, and logged, and a start
// that meets it gets the interrupted holder.
func TestARunOfAWorkflowWispdDoesntRunIsLeft(t *testing.T) {
	j := newJournal()
	g := resumeRig(t, j)
	key := qid.NewOf[qid.Task](time.Now())
	id := store(t, g.st, storedRun{task: "feat-1", taskID: key.Qid(), by: user, state: run.Running, owner: gone,
		pivot: 2, one: activity.Done, flow: "remove", version: 1})
	// A live process runs this one: it isn't left, and isn't logged.
	running := store(t, g.st, storedRun{task: "feat-2", taskID: qid.NewOf[qid.Task](time.Now()).Qid(), by: user,
		state: run.Running, owner: other, pivot: 2, one: activity.Done, flow: "remove", version: 1})
	was := g.get(id)

	if n := g.resume(); n != 0 {
		t.Errorf("ResumeUnfinished = %d, want 0", n)
	}
	log := g.logged.String()
	if want := "wispd: leaving " + id.DisplayID() + " (remove of feat-1): this wispd doesn't run remove v1"; !strings.Contains(log, want) {
		t.Errorf("the log is %q, want %q", log, want)
	}
	if strings.Contains(log, running.DisplayID()) {
		t.Errorf("the log is %q, want nothing of %s, which a live process runs", log, running.DisplayID())
	}
	b := begin(1)
	b.LockKey, b.TaskID = string(key.Qid()), key.Qid()
	_, err := g.r.Start(actor.With(context.Background(), user), b, runner.Command{})
	var busy *run.BusyError
	if !errors.As(err, &busy) || !busy.Interrupted || busy.Holder.ID != id {
		t.Errorf("Start = %v, want the interrupted holder", err)
	}
	if got := g.get(id); got.Owner != was.Owner || got.Epoch != was.Epoch {
		t.Errorf("the run's owner %+v, epoch %d; want it untouched", got.Owner, got.Epoch)
	}
}

// A run wispd resumes acts as its stored caller, with the caller's scope
// as it is now: an agent's run on a sub task of its task is finished, and
// one on a task that has left its scope parks, refused.
func TestAResumedRunActsAsItsCaller(t *testing.T) {
	j := newJournal()
	g := resumeRig(t, j)
	now, dir := time.Now(), t.TempDir()
	lead := tasktest.MustMakeTask(t, g.st, "lead", dir, now, "")
	sub := tasktest.MustMakeTask(t, g.st, "sub", dir, now, lead)
	left := tasktest.MustMakeTask(t, g.st, "left", dir, now, "") // was lead's sub task when the run started
	agent := actor.Actor{Kind: actor.Agent, Task: "lead", TaskID: string(lead)}
	env := []string{"PATH=" + os.Getenv("PATH")}
	in := store(t, g.st, storedRun{task: "sub", taskID: sub.Qid(), by: agent, state: run.Running, owner: gone, pivot: 1,
		one: activity.Done, env: env})
	out := store(t, g.st, storedRun{task: "left", taskID: left.Qid(), by: agent, state: run.Running, owner: gone, pivot: 1,
		one: activity.Done, env: env})

	if n := g.resume(); n != 2 {
		t.Errorf("ResumeUnfinished = %d, want 2", n)
	}
	if e := end(t, all(t, g.watch(in))); e.Error != nil {
		t.Errorf("the run on the sub task ended %+v, want completed", e.Error)
	}
	if saw, want := j.seen("two"), fmt.Sprintf("agent of lead, scope [%s %s]; shell= secret=", lead, sub); saw != want {
		t.Errorf("two saw %q, want %q", saw, want)
	}
	e := end(t, all(t, g.watch(out)))
	if e.Error == nil || e.Error.Code != string(errs.Parked) {
		t.Fatalf("the run on the task that left ended %+v, want parked", e.Error)
	}
	got := g.get(out)
	if got.State != run.Parked || got.Reason != "agents can't set another task's outcome line: it belongs to that task's agents; ask the user" {
		t.Errorf("the run is %s (%q), want parked, refused", got.State, got.Reason)
	}
}

// A start that meets an interrupted holder of its task resumes the
// holder, as its stored caller, and is told the task is busy, as with a
// run wispd runs already.
func TestAStartThatMeetsAnInterruptedRunResumesIt(t *testing.T) {
	j := newJournal()
	g := resumeRig(t, j)
	now, dir := time.Now(), t.TempDir()
	lead := tasktest.MustMakeTask(t, g.st, "lead", dir, now, "")
	key := tasktest.MustMakeTask(t, g.st, "feat-1", dir, now, lead)
	agent := actor.Actor{Kind: actor.Agent, Task: "lead", TaskID: string(lead)}
	id := store(t, g.st, storedRun{task: "feat-1", taskID: key.Qid(), by: agent, state: run.Running, owner: gone, pivot: 2,
		one: activity.Done, env: []string{"PATH=" + os.Getenv("PATH")}})

	// The user starts a run on the task.
	b := begin(1)
	b.LockKey, b.TaskID = string(key.Qid()), key.Qid()
	_, err := g.r.Start(actor.With(context.Background(), user), b, runner.Command{})
	var busy *run.BusyError
	want := fmt.Sprintf("feat-1 is busy: test/resume run %s (pid %d)", id.DisplayID(), self.PID)
	if !errors.As(err, &busy) || busy.Interrupted || errs.CodeOf(err) != errs.Conflict || err.Error() != want {
		t.Errorf("Start = %v, want %q", err, want)
	}
	if e := end(t, all(t, g.watch(id))); e.Error != nil {
		t.Fatalf("the holder ended %+v, want completed", e.Error)
	}
	if saw := j.seen("two"); !strings.HasPrefix(saw, "agent of lead") {
		t.Errorf("two saw %q, want the holder's caller, the agent", saw)
	}
	if !strings.Contains(g.logged.String(), "wispd: resuming "+id.DisplayID()+" (test/resume of feat-1)") {
		t.Errorf("the log is %q, want the resume", g.logged.String())
	}
}

// A start that meets an interrupted holder, which another process claims
// before wispd's execution of it can, is told what it met: the holder,
// interrupted, as Start gave it.
func TestAStartWhoseHolderAnotherProcessClaimsFirstGetsWhatItMet(t *testing.T) {
	j := newJournal()
	var st *sqlite.Store
	var id run.ID
	var calls atomic.Int32
	g := resumeRig(t, j, func(d *runner.Deps) {
		d.Alive = func(o run.Owner) (bool, error) {
			if o != gone {
				return o == self || o == other, nil
			}
			// Start's look at the holder, then resume's Claimable, then
			// the execution's claim: before that claim, another process
			// takes the run over.
			if calls.Add(1) == 3 {
				if _, err := st.DB.Exec("UPDATE workflow_run SET epoch = epoch + 1, owner_pid = ?, owner_started = ? WHERE id = ?",
					other.PID, other.Started, string(id)); err != nil {
					t.Error(err)
				}
			}
			return false, nil
		}
	})
	st = g.st
	key := qid.NewOf[qid.Task](time.Now())
	id = store(t, g.st, storedRun{task: "feat-1", taskID: key.Qid(), by: user, state: run.Running, owner: gone, pivot: 2,
		one: activity.Done, env: []string{"PATH=" + os.Getenv("PATH")}})

	b := begin(1)
	b.LockKey, b.TaskID = string(key.Qid()), key.Qid()
	_, err := g.r.Start(actor.With(context.Background(), user), b, runner.Command{})
	var busy *run.BusyError
	if !errors.As(err, &busy) || !busy.Interrupted || busy.Holder.ID != id {
		t.Errorf("Start = %v, want the interrupted holder it met", err)
	}
	if got := g.get(id); got.Owner != other {
		t.Errorf("the holder's owner is %+v, want the process that claimed it", got.Owner)
	}
	if did := j.list(); len(did) != 0 {
		t.Errorf("the activities did %q, want nothing here", did)
	}
}

// A holder a start's own lock can't find (an add of a new task's name,
// held by another add's planned task id) is met here: interrupted, it is
// resumed as Start resumes its own, and the start is told the task is
// busy with wispd as its owner, never the dead owner. A live holder is
// busy as it is, and one wispd doesn't run stays interrupted.
func TestMeetResumesAnInterruptedHolderItsLockCantFind(t *testing.T) {
	j := newJournal()
	g := resumeRig(t, j)
	key := qid.NewOf[qid.Task](time.Now())
	id := store(t, g.st, storedRun{task: "feat-1", taskID: key.Qid(), by: user, state: run.Running, owner: gone, pivot: 2,
		one: activity.Done, env: []string{"PATH=" + os.Getenv("PATH")}})

	err := g.r.Meet(actor.With(context.Background(), user), g.get(id), runner.Command{})
	want := fmt.Sprintf("feat-1 is busy: test/resume run %s (pid %d)", id.DisplayID(), self.PID)
	var busy *run.BusyError
	if !errors.As(err, &busy) || busy.Interrupted || err.Error() != want {
		t.Errorf("Meet = %v, want %q", err, want)
	}
	if e := end(t, all(t, g.watch(id))); e.Error != nil {
		t.Fatalf("the holder ended %+v, want completed", e.Error)
	}

	live := store(t, g.st, storedRun{task: "feat-2", taskID: qid.NewOf[qid.Task](time.Now()).Qid(), by: user, state: run.Running,
		owner: other, pivot: 2, one: activity.Done})
	if err := g.r.Meet(context.Background(), g.get(live), runner.Command{}); !errors.As(err, &busy) || busy.Holder.Owner != other {
		t.Errorf("Meet of a live holder = %v, want it busy with its owner", err)
	}

	left := store(t, g.st, storedRun{task: "feat-3", taskID: qid.NewOf[qid.Task](time.Now()).Qid(), by: user, state: run.Running,
		owner: gone, pivot: 2, one: activity.Done, flow: "remove", version: 1})
	if err := g.r.Meet(context.Background(), g.get(left), runner.Command{}); !errors.As(err, &busy) || !busy.Interrupted {
		t.Errorf("Meet of a run wispd doesn't run = %v, want it interrupted", err)
	}
}
