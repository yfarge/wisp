package resume

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/probe"
	"wisp/lib/common/qid"
	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-platform-events/log"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-session/snapshot"
	"wisp/lib/domain-task/subtasks"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/sqlite"
)

var (
	self   = run.Owner{PID: os.Getpid(), Started: "Mon Dec 14 09:00:00 2026"}
	asUser = actor.Actor{Kind: actor.User}
)

// fakes stand in for the resume's steps: each records its call with the
// caller from its context, and refuses with no caller, as the real ones
// do. Rebuild answers rebuilt; Agents answers started.
type fakes struct {
	mu      sync.Mutex
	calls   []string
	rebuilt Rebuilt
	started agent.Started
	starts  []agent.ToStart // what Agents was given
	setup   error           // what Setup returns
}

func (f *fakes) call(ctx context.Context, what string) error {
	a, ok := actor.From(ctx)
	if !ok {
		return check.ErrNoCaller
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, what+" as "+a.Kind)
	return nil
}

func (f *fakes) steps() steps {
	return steps{
		Settings: func(ctx context.Context, _ Input, out io.Writer) error { return f.call(ctx, "settings") },
		Rebuild: func(ctx context.Context, _ Input) (Rebuilt, error) {
			return f.rebuilt, f.call(ctx, "rebuild")
		},
		Setup: func(ctx context.Context, _ Input) error {
			if err := f.call(ctx, "setup"); err != nil {
				return err
			}
			return f.setup
		},
		Agents: func(ctx context.Context, starts []agent.ToStart) agent.Started {
			_ = f.call(ctx, "agents")
			f.mu.Lock()
			defer f.mu.Unlock()
			f.starts = starts
			return f.started
		},
	}
}

func (f *fakes) called() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// rig is a temp store, a tasks folder, and the fake steps.
type rig struct {
	t     *testing.T
	st    *sqlite.Store
	tasks string
	f     *fakes
	fail  func(workflow, activity string) error
	sig   chan run.Signal
	out   bytes.Buffer // the engine's lines
}

func newRig(t *testing.T) *rig {
	t.Helper()
	root := t.TempDir()
	st, err := sqlite.Open(filepath.Join(root, "state", "wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return &rig{t: t, st: st, tasks: filepath.Join(root, "tasks"), f: &fakes{}, sig: make(chan run.Signal, 4)}
}

// made is a task the rig recorded, as wisp add records one.
type made struct {
	id   task.ID
	name string
}

// makeTask records the task name, with a worktree per repo, each folder
// made, and its session, under parent ("" for none).
func (r *rig) makeTask(name string, parent task.ID, repos ...string) made {
	r.t.Helper()
	now := time.Now().UTC()
	m := made{id: qid.NewOf[qid.Task](now), name: name}
	folder := filepath.Join(r.tasks, name)
	recs := task.NewRecords{TaskID: m.id, Name: name, Folder: folder, Parent: parent, CreatedAt: now}
	for _, repo := range repos {
		path := filepath.Join(folder, repo)
		if err := os.MkdirAll(path, 0o755); err != nil {
			r.t.Fatal(err)
		}
		recs.Worktrees = append(recs.Worktrees, worktree.Worktree{ID: worktree.NewID(time.Now()), Repo: "github.com/acme/" + repo,
			RepoName: repo, Name: name, Path: path, CreatedAt: now})
	}
	ctx := actor.With(context.Background(), asUser)
	r.inTx(func(tx sqlite.Tx) error {
		if _, err := task.CreateRecords(ctx, tx, recs); err != nil {
			return err
		}
		return session.CreateRecord(ctx, tx, m.id.Qid(), name)
	})
	return m
}

func (r *rig) inTx(f func(tx sqlite.Tx) error) {
	r.t.Helper()
	tx, err := r.st.DB.Begin()
	if err != nil {
		r.t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	if err := f(tx); err != nil {
		r.t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) engine() *run.Engine {
	return run.New(r.st, run.NewRegistry(workflow(r.st, r.f.steps())), run.Options{
		Self:    self,
		Alive:   func(o run.Owner) (bool, error) { return o == self, nil },
		Scope:   scope,
		Backoff: []time.Duration{},
		Sleep:   func(time.Duration) {},
		Out:     &r.out,
		Fail:    r.fail,
	})
}

func scope(q sqlite.Tx, a actor.Actor) (actor.Scope, error) {
	if a.Kind != actor.Agent || a.TaskID == "" {
		return actor.Scope{}, nil
	}
	id, err := task.ParseID(a.TaskID)
	if err != nil {
		return actor.Scope{}, err
	}
	return subtasks.Scope(q, id)
}

// resume starts and executes a resume of m as by.
func (r *rig) resume(by actor.Actor, m made) (run.Run, error) {
	r.t.Helper()
	e := r.engine()
	in := Input{TaskID: m.id, Task: m.name}
	got, err := e.Start(actor.With(context.Background(), by), run.Begin{
		Workflow: Name, Plan: Plan(), LockKey: string(in.TaskID), TaskID: in.TaskID.Qid(), Task: in.Task, Input: in,
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return e.Execute(context.Background(), got.ID, r.sig)
}

func (r *rig) setArchived(m made, archived bool) {
	r.t.Helper()
	r.inTx(func(tx sqlite.Tx) error {
		return task.SetArchivedIn(actor.With(context.Background(), asUser), tx, m.id, archived)
	})
}

// archived reports whether every worktree of m is archived.
func (r *rig) archived(m made) bool {
	r.t.Helper()
	ms, err := task.Members(r.st, m.id)
	if err != nil {
		r.t.Fatal(err)
	}
	var rows []worktree.Worktree
	for _, w := range ms {
		rows = append(rows, w.WorktreeRow())
	}
	return task.Archived(rows)
}

// kinds are the kinds of m's events, oldest first.
func (r *rig) kinds(m made) []string {
	r.t.Helper()
	es, err := log.Find(r.st.DB, "", "", "", m.id.Qid())
	if err != nil {
		r.t.Fatal(err)
	}
	slices.Reverse(es)
	var out []string
	for _, e := range es {
		out = append(out, e.Kind)
	}
	return out
}

// resultOf is the run's result, as its workflow reads it.
func (r *rig) resultOf(got run.Run) Result {
	r.t.Helper()
	outputs := map[string]json.RawMessage{}
	for _, a := range got.Activities {
		outputs[a.Name] = a.Output
	}
	res, ok := workflow(r.st, r.f.steps()).Result(outputs).(Result)
	if !ok {
		r.t.Fatalf("the result of %+v isn't a resume's", got)
	}
	return res
}

var resumedOne = agent.ToStart{TmuxPane: "%3", PaneID: "p3", Plan: snapshot.Plan{Kind: snapshot.Resume, Command: "claude --resume c"}}

// The steps, in order: the task's settings, the pivot, then the task
// brought back from its archive, its session, a failed setup run again,
// and its agents.
func TestPlanIsSettingsThenTheRest(t *testing.T) {
	p := Plan()
	var names []string
	for _, s := range p.Steps {
		names = append(names, s.Name)
		if s.Args != nil {
			t.Errorf("%s has args %v; a step reads the run's input", s.Name, s.Args)
		}
	}
	if want := []string{"settings", "unarchive", "rebuild", "setup", "agents"}; !reflect.DeepEqual(names, want) || p.Pivot != "settings" {
		t.Errorf("steps %q, pivot %q; want %q, pivot settings", names, p.Pivot, want)
	}
}

// A resume of an archived task brings it back and records task_resumed
// once, as the run; its session is built and its agents start, and the
// run's result says so.
func TestAResumeBringsBackAnArchivedTask(t *testing.T) {
	r := newRig(t)
	x := r.makeTask("X", "", "backend", "frontend")
	r.setArchived(x, true)
	r.f.rebuilt = Rebuilt{Session: "X", Built: true, Running: true, Starts: []agent.ToStart{resumedOne}}
	r.f.started = agent.Started{Resumed: 1}

	got, err := r.resume(asUser, x)
	if err != nil || got.State != run.Completed {
		t.Fatalf("resume = %v, state %s; want completed", err, got.State)
	}
	if r.archived(x) {
		t.Error("X is still archived")
	}
	// A session it built has its setup windows already.
	if want := []string{"settings as user", "rebuild as user", "agents as user"}; !reflect.DeepEqual(r.f.called(), want) {
		t.Errorf("steps called %q, want %q", r.f.called(), want)
	}
	if !reflect.DeepEqual(r.f.starts, []agent.ToStart{resumedOne}) {
		t.Errorf("agents started %+v, want the one the rebuild planned", r.f.starts)
	}
	if want := []string{log.TaskResumed}; !reflect.DeepEqual(r.kinds(x), want) {
		t.Errorf("events %q, want %q", r.kinds(x), want)
	}
	if want := (Result{Session: "X", Built: true, Running: true, Resumed: 1}); !reflect.DeepEqual(r.resultOf(got), want) {
		t.Errorf("result %+v, want %+v", r.resultOf(got), want)
	}
}

// A resume of a task that runs, unarchived, changes nothing worth
// recording: no task_resumed.
func TestAResumeOfARunningTaskRecordsNothing(t *testing.T) {
	r := newRig(t)
	x := r.makeTask("X", "", "backend")
	r.f.rebuilt = Rebuilt{Session: "mine", Running: true}

	got, err := r.resume(asUser, x)
	if err != nil || got.State != run.Completed {
		t.Fatalf("resume = %v, state %s; want completed", err, got.State)
	}
	if len(r.kinds(x)) != 0 {
		t.Errorf("events %q, want none", r.kinds(x))
	}
	if want := (Result{Session: "mine", Running: true}); !reflect.DeepEqual(r.resultOf(got), want) {
		t.Errorf("result %+v, want %+v", r.resultOf(got), want)
	}
}

// A rebuild that fails partway still has its agents started: their
// records are marked tried, so a later resume would start them fresh,
// without their conversations. The run completes, and its result carries
// the rebuild's error for the command to say.
func TestAFailedRebuildStillStartsItsAgents(t *testing.T) {
	r := newRig(t)
	x := r.makeTask("X", "", "backend")
	r.f.rebuilt = Rebuilt{Session: "X", Built: true, Running: true, Error: "tagging X: refused", Code: string(errs.Internal),
		Starts: []agent.ToStart{resumedOne}}
	r.f.started = agent.Started{Resumed: 1}

	got, err := r.resume(asUser, x)
	if err != nil || got.State != run.Completed {
		t.Fatalf("resume = %v, state %s; want completed", err, got.State)
	}
	if !reflect.DeepEqual(r.f.starts, []agent.ToStart{resumedOne}) {
		t.Errorf("agents started %+v, want the one the rebuild planned", r.f.starts)
	}
	if len(r.kinds(x)) != 0 {
		t.Errorf("events %q, want none: the build failed", r.kinds(x))
	}
	res := r.resultOf(got)
	if res.Error != "tagging X: refused" || res.Code != string(errs.Internal) || res.Resumed != 1 {
		t.Errorf("result %+v, want the rebuild's error and one agent resumed", res)
	}
}

// The settings are the pivot: a Ctrl-C once the resume began finishes
// it, saying so, as a session left without its agents would never get
// them.
func TestACtrlCDuringAResumeFinishesIt(t *testing.T) {
	r := newRig(t)
	x := r.makeTask("X", "", "backend")
	r.f.rebuilt = Rebuilt{Session: "X", Running: true}
	r.fail = func(_, name string) error {
		if name == "rebuild" {
			r.sig <- run.Cancel
		}
		return nil
	}

	got, err := r.resume(asUser, x)
	if err != nil || got.State != run.Completed {
		t.Fatalf("resume = %v, state %s; want completed", err, got.State)
	}
	if !strings.Contains(r.out.String(), "past the point of no return; finishing") {
		t.Errorf("the engine said %q, want it to say it finishes", r.out.String())
	}
	if want := []string{"settings as user", "rebuild as user", "setup as user", "agents as user"}; !reflect.DeepEqual(r.f.called(), want) {
		t.Errorf("steps called %q, want %q", r.f.called(), want)
	}
}

// An agent resumes only its own sub tasks (task/resume): its resume of
// another task is refused at the first step, before anything changes.
func TestAnAgentResumesOnlyItsSubTasks(t *testing.T) {
	r := newRig(t)
	mine := r.makeTask("mine", "", "backend")
	sub := r.makeTask("sub", mine.id, "backend")
	other := r.makeTask("other", "", "backend")
	r.setArchived(other, true)
	r.f.rebuilt = Rebuilt{Session: "sub", Running: true}
	agentOf := actor.Actor{Kind: actor.Agent, Task: "mine", TaskID: string(mine.id)}

	got, err := r.resume(agentOf, other)
	if errs.CodeOf(err) != errs.RefusedForAgent || got.State == run.Completed {
		t.Fatalf("the agent's resume of other = %v, state %s; want refused", err, got.State)
	}
	if len(r.f.called()) != 0 || !r.archived(other) {
		t.Errorf("steps called %q, archived %v; want none, and other archived still", r.f.called(), r.archived(other))
	}

	if got, err := r.resume(agentOf, sub); err != nil || got.State != run.Completed {
		t.Fatalf("the agent's resume of its sub task = %v, state %s; want completed", err, got.State)
	}
}

// The agents are typed into their panes once: a run cut short as it
// started them doesn't start them again, so no pane gets a second
// agent's line.
func TestTheAgentsAreNeverStartedTwice(t *testing.T) {
	r := newRig(t)
	d := workflow(r.st, r.f.steps()).Activities["agents"]
	if d.Kind != activity.Checked || d.Probe == nil {
		t.Fatalf("agents is %s, want checked with a probe", d.Kind)
	}
	if got, err := d.Probe(context.Background(), activity.Call{}); got != probe.Happened || err != nil {
		t.Errorf("agents' probe = %v, %v; want it happened", got, err)
	}
}

// A setup that fails to run again is the resume's error, as it was
// before wispd ran resumes: the run completes, holding no lock, and its
// result says why, with the error's code, for wisp resume to exit with.
func TestASetupThatFailsIsTheResumesError(t *testing.T) {
	r := newRig(t)
	x := r.makeTask("X", "", "backend")
	r.f.rebuilt = Rebuilt{Session: "X", Running: true}
	r.f.setup = errs.New(errs.Conflict, "no setup runs")

	got, err := r.resume(asUser, x)
	if err != nil || got.State != run.Completed {
		t.Fatalf("resume = %v, state %s; want completed", err, got.State)
	}
	if want := (Result{Session: "X", Running: true, Error: "no setup runs", Code: string(errs.Conflict)}); !reflect.DeepEqual(r.resultOf(got), want) {
		t.Errorf("result %+v, want %+v", r.resultOf(got), want)
	}
}

// The agents step types a line into a pane only while it is the pane the
// rebuild tagged: a tmux server that restarted since may give its %N to
// another session's pane, which gets nothing, and the start's problem
// says why.
func TestAnAgentsLineGoesOnlyToItsOwnPane(t *testing.T) {
	starts := []agent.ToStart{{TmuxPane: "%1", PaneID: "p1"}, {TmuxPane: "%2", PaneID: "p2"}}
	tags := map[string]string{"%1": "p1", "%2": "someone-else"}
	var sent []string
	send := sendToItsPane(starts, func(tp string) (string, error) { return tags[tp], nil },
		func(tp, line string) error { sent = append(sent, tp+" "+line); return nil })
	if err := send("%1", "claude --resume a"); err != nil {
		t.Errorf("send to its own pane: %v", err)
	}
	if err := send("%2", "claude --resume b"); err == nil || !strings.Contains(err.Error(), "%2") {
		t.Errorf("send to a pane tagged otherwise = %v, want refused", err)
	}
	if want := []string{"%1 claude --resume a"}; !slices.Equal(sent, want) {
		t.Errorf("sent %q, want %q", sent, want)
	}
}
