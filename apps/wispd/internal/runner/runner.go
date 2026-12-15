// Package runner executes wispd's workflow runs and streams their
// progress to whoever watches them.
//
// Start stores a run as the request's caller and executes it in a
// goroutine on the runner's own context, never the request's, so a run
// outlives the command that started it. Each execution has its own engine:
// the run's caller's environment and config, and a broadcast for its
// lines (each with its stream, stdout or stderr) and its state at each
// commit. Watch gives a run's updates; ReleaseAll stops each run after
// its current activity, for wispd to restart.
//
// ResumeUnfinished, when wispd starts, executes again every running or
// undoing run whose owner has stopped, and Start does the same for one
// that holds the task it meets: each as its stored caller, with its
// stored environment, which has no secret-named variable (resumeEnv). A
// parked run waits for you.
//
// Resume, Cancel and Abandon are a command's: Resume executes a parked or
// interrupted run again, its secret-named variables the resumer's; Cancel
// sends Cancel to a run executing here, asks one another process runs to
// cancel, and undoes a parked or interrupted one in an execution of its
// own, to watch; Abandon ends a run past its pivot failed, undoing
// nothing.
package runner

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"wisp/apps/wispd/internal/compose"
	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/stdio"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-task/subtasks"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/process"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/wire"
)

// forbidVar is the CLI's assertion that it opens no store. It is the CLI
// process's only: a wisp that a run's activity spawns needs the store.
const forbidVar = "WISP_FORBID_STORE"

// Deps is what a runner needs. Store, Workflows and Self are required.
type Deps struct {
	Store *sqlite.Store
	// Workflows is the registry for a run under cfg, the config the
	// request that started it loaded.
	Workflows func(cfg compose.Config) *run.Registry
	Self      run.Owner                                             // wispd: its pid and start time
	Alive     func(run.Owner) (bool, error)                         // default process.Alive
	Scope     func(q sqlite.Tx, a actor.Actor) (actor.Scope, error) // default the caller's task and its sub tasks
	Now       func() time.Time                                      // default time.Now
	Wake      func()                                                // wakes the event dispatcher; default none
	Logf      func(format string, args ...any)                      // wispd's log; default none
	PollEvery time.Duration                                         // a watch's poll of a run another process runs; default 250ms
	// KeepEnded is how long a run's lines and end are kept once its
	// execution here ends, for a watch that comes late: a client posts a
	// start, then opens the watch, and a quick run may end between.
	// Default keepEnded, 60 s.
	KeepEnded time.Duration
	// Config is the config a run wispd resumes on its own runs under
	// (ResumeUnfinished): config.toml as it reads now. nil is the defaults.
	Config func() (compose.Config, error)
}

// Command is what the request that starts, resumes or cancels a run sends
// with it.
type Command struct {
	Config  compose.Config // loaded for the request
	Verbose bool           // the client's -v: a line per activity
	// Env is the environment of whoever resumes or cancels a run: the
	// run's secret-named variables come from it (run.ResumeEnv). A start
	// sends its own as run.Begin.Env.
	Env []string
}

// Runner executes runs in wispd. Its zero value isn't usable: use New.
type Runner struct {
	d   Deps
	ctx context.Context // the executions': the runner's own

	mu        sync.Mutex
	live      map[run.ID]*execution
	releasing bool
	// turns hold, for each OneAtATime workflow, the turn of the one run
	// of it that executes; inLine counts its runs executing or queued.
	turns  map[string]chan struct{}
	inLine map[string]int
	// ended holds, for KeepEnded, each execution here that ended with an
	// end: its broadcast, closed, for a watch that comes late.
	ended map[run.ID]endedExecution
}

// execution is a run this wispd executes.
type execution struct {
	b    *broadcast
	sig  chan run.Signal // the engine's: signal and release put each in it, waiting
	done chan struct{}   // closed once the execution has stopped

	sigMu    sync.Mutex    // held to put a signal in sig
	sentRel  bool          // the Release is in sig; set under sigMu
	released chan struct{} // closed by release
	once     sync.Once

	claimed   chan struct{} // closed at the execution's first commit: its claim
	claimOnce sync.Once
	first     run.Run // the run as its claim left it, when it could be read; set before claimed closes
	err       error   // Execute's; set before done closes

	// A run of a OneAtATime workflow waits its turn, queued: waiting
	// closes once it does, and cancelled once a Cancel comes meanwhile.
	// queued is set as begin counts the run in line behind another, and
	// once takeTurn has run, only while it waits.
	queued     atomic.Bool
	waiting    chan struct{}
	waitOnce   sync.Once
	cancelled  chan struct{}
	cancelOnce sync.Once
}

// maxSignals is how many Cancels wait for the engine; more are dropped,
// as the engine would make nothing more of them. sig holds one more, for
// the Release.
const maxSignals = 4

func newExecution() *execution {
	return &execution{b: newBroadcast(), sig: make(chan run.Signal, maxSignals+1), done: make(chan struct{}),
		released: make(chan struct{}), claimed: make(chan struct{}),
		waiting: make(chan struct{}), cancelled: make(chan struct{})}
}

// waitClaim waits until the execution has claimed its run, or waits its
// turn to (queued), or has stopped without (another process claimed it
// first), or ctx ends. It reports whether the execution claimed the run,
// or waits its turn.
func (x *execution) waitClaim(ctx context.Context) bool {
	select {
	case <-x.claimed:
		return true
	case <-x.waiting:
		return true
	case <-x.done:
		select {
		case <-x.claimed:
			return true
		default:
			return false
		}
	case <-ctx.Done():
		return false
	}
}

// signal puts a Cancel in sig for the engine (Runner.Cancel), dropping it
// when maxSignals wait already; a Release is release's. The Cancel is in
// sig when signal returns, so the engine sees it at its next read of sig:
// one sent while an activity runs is handled as of that activity, even
// when the activity ends first. A Cancel after the Release is dropped
// too: the engine releases the run, and the cancel request Runner.Cancel
// stored is the next wispd's.
func (x *execution) signal(s run.Signal) {
	if s == run.Release {
		x.release()
		return
	}
	x.sigMu.Lock()
	defer x.sigMu.Unlock()
	if !x.sentRel && len(x.sig) < maxSignals {
		x.sig <- s
	}
}

// release asks the engine to release the run; asking again changes
// nothing. No number of Cancels crowds the Release out: they leave room
// in sig for it. It is the last signal sent (signal).
func (x *execution) release() {
	x.once.Do(func() {
		close(x.released)
		x.sigMu.Lock()
		defer x.sigMu.Unlock()
		x.sig <- run.Release
		x.sentRel = true
	})
}

// New is a runner over d.
func New(d Deps) *Runner {
	if d.Alive == nil {
		d.Alive = func(o run.Owner) (bool, error) { return process.Alive(o.PID, o.Started) }
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Wake == nil {
		d.Wake = func() {}
	}
	if d.Logf == nil {
		d.Logf = func(string, ...any) {}
	}
	if d.PollEvery == 0 {
		d.PollEvery = 250 * time.Millisecond
	}
	if d.KeepEnded == 0 {
		d.KeepEnded = keepEnded
	}
	if d.Scope == nil {
		d.Scope = scopeOf(d.Logf)
	}
	return &Runner{d: d, ctx: context.Background(), live: map[run.ID]*execution{},
		turns: map[string]chan struct{}{}, inLine: map[string]int{}, ended: map[run.ID]endedExecution{}}
}

// scopeOf is a run's caller's scope, worked out again: an agent's task
// and its sub tasks, and none for the user. An agent's task id that
// doesn't parse is logged, and an empty scope: the agent may act on
// nothing.
func scopeOf(logf func(string, ...any)) func(q sqlite.Tx, a actor.Actor) (actor.Scope, error) {
	return func(q sqlite.Tx, a actor.Actor) (actor.Scope, error) {
		if a.Kind != actor.Agent || a.TaskID == "" {
			return actor.Scope{}, nil
		}
		id, err := task.ParseID(a.TaskID)
		if err != nil {
			logf("wispd: reading a run's caller's task: %v", err)
			return actor.Scope{}, nil
		}
		return subtasks.Scope(q, id)
	}
}

// Start checks, plans and starts a run as the context's actor, with b.Env
// as its environment less WISP_FORBID_STORE, then executes it in a
// goroutine. It returns once the run is stored, with Start's errors (a
// *run.BusyError, a *run.ParkedError, a refusal). An interrupted run that
// holds the task is resumed (resume), and the start is told the task is
// busy, as with a run wispd executes already; one wispd doesn't run, as a
// newer build's, stays interrupted. While ReleaseAll runs it starts
// nothing: a conflict.
func (r *Runner) Start(ctx context.Context, b run.Begin, c Command) (run.ID, error) {
	id, holder, err := r.start(ctx, b, c)
	if holder != nil {
		return "", r.busy(ctx, holder, err)
	}
	return id, err
}

// start is Start but for the wait for a holder it resumed: that holder's
// execution, and the *run.BusyError that met it.
func (r *Runner) start(ctx context.Context, b run.Begin, c Command) (run.ID, *execution, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.releasing {
		return "", nil, errs.New(errs.Conflict, "wispd is restarting; try again in a moment")
	}
	b.Env = without(b.Env, forbidVar)
	x := newExecution()
	reg := r.d.Workflows(c.Config)
	e := r.engine(reg, x, b.Env, c.Verbose)
	started, err := e.Start(ctx, b)
	var busy *run.BusyError
	if errors.As(err, &busy) && busy.Interrupted {
		if h := r.resume(busy.Holder, reg); h != nil {
			return "", h, err
		}
	}
	if err != nil {
		return "", nil, err
	}
	x.b.add(wire.RunUpdate{State: ptr(RunOf(started, false))})
	r.d.Wake()
	w, _ := reg.Get(started.Workflow, started.Version)
	r.begin(e, w, x, started.ID, b.Env, func() (run.Run, error) { return e.Execute(r.ctx, started.ID, x.sig) })
	return started.ID, nil, nil
}

// Meet is what a start is told that met holder outside its own lock, as
// an add of a new task's name meets another add of that name, which
// locks the task id its own plan gave (add.Prepare): an interrupted
// holder is resumed, as Start resumes one that holds its task, and the
// start is told the task is busy once wispd's execution claims it; any
// other holder is busy as it is. A holder wispd doesn't run, as a newer
// build's, stays interrupted. While ReleaseAll runs it resumes nothing.
func (r *Runner) Meet(ctx context.Context, holder run.Run, c Command) error {
	met := &run.BusyError{Holder: holder, Interrupted: run.Interrupted(holder, r.d.Alive)}
	if !met.Interrupted {
		return met
	}
	r.mu.Lock()
	if r.releasing {
		r.mu.Unlock()
		return errs.New(errs.Conflict, "wispd is restarting; try again in a moment")
	}
	h := r.resume(holder, r.d.Workflows(c.Config))
	r.mu.Unlock()
	if h == nil {
		return met
	}
	return r.busy(ctx, h, met)
}

// busy is what a start that met h, the holder it resumed, is told once h's
// execution has claimed it: the task is busy, with wispd as its owner.
// When another process claimed h first, or ctx (the request's) ends
// first, it is met, the *run.BusyError as Start gave it.
func (r *Runner) busy(ctx context.Context, h *execution, met error) error {
	if !h.waitClaim(ctx) {
		return met
	}
	holder := h.first
	if holder.ID == "" { // the claim couldn't be read back
		var busy *run.BusyError
		errors.As(met, &busy)
		holder = busy.Holder
		holder.Owner = r.d.Self
	}
	return &run.BusyError{Holder: holder}
}

// ResumeUnfinished executes again, when wispd starts, every running or
// undoing run whose owner has stopped (run.Engine.Claimable), oldest
// first, under the config Deps.Config reads. Each runs as its stored
// caller, its scope worked out again before each activity, with its
// stored environment (resumeEnv): the run's row holds no secret-named
// variable, and none is added. A parked run waits for you, and an
// interrupted run of a workflow or version wispd doesn't run, as a newer
// build's, is logged and left. It returns once each has been
// claimed, with how many were; a run another process claimed first isn't
// counted.
func (r *Runner) ResumeUnfinished(ctx context.Context) (int, error) {
	cfg := compose.Config{}
	if r.d.Config != nil {
		var err error
		if cfg, err = r.d.Config(); err != nil {
			return 0, err
		}
	}
	unfinished, err := run.Unfinished(r.d.Store.DB)
	if err != nil {
		return 0, err
	}
	runs := slices.SortedFunc(maps.Values(unfinished), func(a, b run.Run) int { return a.StartedAt.Compare(b.StartedAt) })
	reg := r.d.Workflows(cfg)
	n := 0
	for _, got := range runs {
		if err := ctx.Err(); err != nil {
			return n, err
		}
		// Only one left interrupted: a live process runs the rest.
		if _, ok := reg.Get(got.Workflow, got.Version); !ok && resumable(got) && run.Interrupted(got, r.d.Alive) {
			r.d.Logf("wispd: leaving %s (%s of %s): this wispd doesn't run %s v%d", got.DisplayID, got.Workflow, got.Task,
				got.Workflow, got.Version)
			continue
		}
		r.mu.Lock()
		var x *execution
		if !r.releasing {
			x = r.resume(got, reg)
		}
		r.mu.Unlock()
		if x == nil {
			continue
		}
		if !x.waitClaim(ctx) {
			if err := ctx.Err(); err != nil {
				return n, err
			}
			// The execution stopped without its claim: x.err is set.
			r.d.Logf("wispd: resuming %s: %v", got.DisplayID, x.err)
			continue
		}
		n++
	}
	return n, nil
}

// resumable reports whether wispd executes got again on its own: it is
// running or undoing. A parked run waits for you.
func resumable(got run.Run) bool { return got.State == run.Running || got.State == run.Undoing }

// resume executes got again, in a goroutine, as its stored caller, with
// its stored environment (resumeEnv), with reg's workflows:
// got is running or undoing, of a workflow reg has, no execution here
// holds it, and its owner has stopped (run.Engine.Claimable). It gives
// the execution, which claims the run first, or nil, leaving the run as
// it is. r.mu is held.
func (r *Runner) resume(got run.Run, reg *run.Registry) *execution {
	if !resumable(got) || r.live[got.ID] != nil {
		return nil
	}
	w, ok := reg.Get(got.Workflow, got.Version)
	if !ok {
		return nil
	}
	env := resumeEnv(got.Env)
	x := newExecution()
	e := r.engine(reg, x, env, false)
	if e.Claimable(got) != nil {
		return nil
	}
	r.d.Logf("wispd: resuming %s (%s of %s)", got.DisplayID, got.Workflow, got.Task)
	r.begin(e, w, x, got.ID, env, func() (run.Run, error) { return e.Execute(r.ctx, got.ID, x.sig) })
	return x
}

// begin registers x, an execution of the run id, and starts it: do, then
// its end to its watchers. A run of a OneAtATime workflow is queued when
// another executes or waits. r.mu is held.
func (r *Runner) begin(e *run.Engine, w run.Workflow, x *execution, id run.ID, env []string, do func() (run.Run, error)) {
	r.live[id] = x
	delete(r.ended, id) // the run goes on: its last end here is over
	if w.OneAtATime {
		x.queued.Store(r.inLine[w.Name] > 0)
		r.inLine[w.Name]++
		if r.turns[w.Name] == nil {
			r.turns[w.Name] = make(chan struct{}, 1)
		}
	}
	go r.execute(e, w, x, id, env, do)
}

// resumeEnv is the environment of a run wispd resumes, stored as stored:
// that, adding none of wispd's variables (run.ResumeEnv); for a run
// stored with none, nil or empty, wispd's own less what no run stores
// (run.Storable: secret-named variables, an agent's token, the failpoint)
// and an agent's variables. Never wispd's environment as it is, and never
// nil, which the engine would take for it. WISP_FORBID_STORE is dropped.
func resumeEnv(stored []string) []string {
	env := run.ResumeEnv(stored, nil)
	if len(stored) == 0 {
		env = run.ResumeEnv(nil, run.Storable(os.Environ()))
	}
	if env = without(env, forbidVar); env == nil {
		env = []string{}
	}
	return env
}

// engine is an execution's engine: the run's caller's environment, the
// client's -v, and the broadcast's writers; each commit shows the run's
// state to its watchers.
func (r *Runner) engine(reg *run.Registry, x *execution, env []string, verbose bool) *run.Engine {
	return run.New(r.d.Store, reg, run.Options{
		Self: r.d.Self, Alive: r.d.Alive, Scope: r.d.Scope, Now: r.d.Now,
		Out: x.b.writer(wire.StreamErr), Stdout: x.b.writer(wire.StreamOut),
		Verbose: verbose, Environ: env,
		Committed: func(id run.ID) { r.committed(x, id) },
	})
}

// committed shows the run's state, as committed, to its watchers, and
// wakes the dispatcher for the events the commit wrote. The first commit
// is the execution's claim.
func (r *Runner) committed(x *execution, id run.ID) {
	got, err := run.Get(r.d.Store.DB, id)
	if err == nil {
		x.b.add(wire.RunUpdate{State: ptr(RunOf(got, false))})
	}
	x.claimOnce.Do(func() {
		if err == nil {
			x.first = got
		}
		close(x.claimed)
	})
	r.d.Wake()
}

// execute runs do, which takes the run id to its end (Execute, or
// CancelParked's undo), then Completed when the run completed, and gives
// its watchers its end. A run released or taken over has no end here:
// its watchers' streams stop, and they read it again. A run do left
// unended and this wispd's, after an error of the engine's own, is
// released (unstrand). A run of a
// OneAtATime workflow waits its turn first (takeTurn), and gives it back
// before its end goes, so the next run a watcher starts at that end
// doesn't wait.
func (r *Runner) execute(e *run.Engine, w run.Workflow, x *execution, id run.ID, env []string, do func() (run.Run, error)) {
	ended := false // its end went to its watchers
	defer func() {
		r.mu.Lock()
		delete(r.live, id)
		if ended {
			r.keep(id, x)
		}
		r.mu.Unlock()
		close(x.done)
	}()
	defer x.b.close()
	leave := func() {}
	if w.OneAtATime {
		turn, goOn, cancelNow := r.takeTurn(w.Name, x, id)
		var once sync.Once
		leave = func() {
			once.Do(func() {
				if turn != nil {
					<-turn
				}
				r.mu.Lock()
				r.inLine[w.Name]--
				r.mu.Unlock()
			})
		}
		defer leave()
		if !goOn {
			x.err = run.ErrReleased
			r.d.Logf("wispd: run %s, queued, stopped: %v", id.DisplayID(), run.ErrReleased)
			return
		}
		if cancelNow {
			do = r.cancelQueued(e, id, do)
		}
	}
	got, err := do()
	x.err = err
	stranded := r.unstrand(e, id, err)
	r.d.Wake()
	if errors.Is(err, run.ErrReleased) || errors.Is(err, run.ErrLostClaim) {
		r.d.Logf("wispd: run %s stopped: %v", got.DisplayID, err)
		return
	}
	if err == nil && got.State == run.Completed && w.Completed != nil {
		r.completed(w, x, got, env)
	}
	leave()
	end := endOf(err)
	if stranded {
		// A run unstrand released has no end in the store: it is
		// interrupted, its end says so, and a late watch reads it so.
		end.Error.Message += "; the run is interrupted: wisp workflow resume " + id.DisplayID() + " finishes it"
	}
	x.b.add(wire.RunUpdate{End: end})
	ended = !stranded
}

// unstrand releases the run id when do stopped on err with the run still
// unended and this wispd's: an error of the engine's own, as a failed
// write, rather than an end, a park, a release or a lost claim. Left so,
// the run would read as running in wispd, which executes it no more,
// until wispd restarts. Released, it is interrupted: the next start that
// meets its task, or a resume, finishes it. A release that fails is
// logged; a resume still takes the run. It reports whether the run did
// not end: released, or left as it was after a release failed.
func (r *Runner) unstrand(e *run.Engine, id run.ID, err error) bool {
	if err == nil || errors.Is(err, run.ErrReleased) || errors.Is(err, run.ErrLostClaim) {
		return false
	}
	released, rerr := e.ReleaseOwn(id)
	switch {
	case rerr != nil:
		r.d.Logf("wispd: run %s stopped (%v), and couldn't be left interrupted: %v", id.DisplayID(), err, rerr)
		return true
	case released:
		r.d.Logf("wispd: run %s stopped (%v); it is interrupted, for the next start or resume", id.DisplayID(), err)
		return true
	}
	return false
}

// takeTurn waits until x, an execution of the run id of the OneAtATime
// workflow name, may execute: its turn, once the run executing ends. It
// gives the turn it took (nil for none), to give back once the run ends.
// A run released meanwhile goes no further (goOn false). A run cancelled
// meanwhile is undone now (cancelNow): one that has done nothing at once,
// without its turn, and one parked, not claimed yet, once its turn comes.
func (r *Runner) takeTurn(name string, x *execution, id run.ID) (turn chan struct{}, goOn, cancelNow bool) {
	r.mu.Lock()
	turns := r.turns[name]
	r.mu.Unlock()
	defer x.queued.Store(false)
	select {
	case turns <- struct{}{}:
		return turns, true, false
	default:
	}
	x.queued.Store(true)
	x.waitOnce.Do(func() { close(x.waiting) })
	cancelled := x.cancelled
	for {
		select {
		case turns <- struct{}{}:
			got, err := run.Get(r.d.Store.DB, id)
			return turns, true, isClosed(x.cancelled) && err == nil && got.State == run.Parked
		case <-x.released:
			return nil, false, false
		case <-cancelled:
			if got, err := run.Get(r.d.Store.DB, id); err == nil && nothingStarted(got) {
				return nil, true, true
			}
			cancelled = nil // it waits its turn to undo what it did
		}
	}
}

// isClosed reports whether ch is closed.
func isClosed(ch chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// cancelQueued is do for a run cancelled while it waited its turn: it is
// undone as a parked or interrupted one is (CancelParked), its end as
// Execute's would be. One past its pivot, which a cancel doesn't undo,
// runs do, to its end.
func (r *Runner) cancelQueued(e *run.Engine, id run.ID, do func() (run.Run, error)) func() (run.Run, error) {
	return func() (run.Run, error) {
		got, err := e.CancelParked(r.ctx, id)
		if err == nil {
			return got, run.EndErr(got)
		}
		now, gerr := run.Get(r.d.Store.DB, id)
		going := now.State == run.Running || now.State == run.Undoing || now.State == run.Parked
		if gerr == nil && errs.CodeOf(err) == errs.Conflict && going && now.Owner != r.d.Self {
			return do() // past its pivot: CancelParked claimed nothing
		}
		return got, err
	}
}

// nothingStarted reports whether none of got's activities has started.
func nothingStarted(got run.Run) bool {
	for _, a := range got.Activities {
		if a.State != activity.Pending {
			return false
		}
	}
	return true
}

// Result is the result of x, a completed run, as its workflow reads it
// from its done activities' outputs (run.Workflow.Result): nil for a run
// that hasn't completed, or of a workflow that gives none. It reads no
// config: the outputs are all a result reads.
func (r *Runner) Result(x run.Run) json.RawMessage {
	if x.State != run.Completed {
		return nil
	}
	w, ok := r.d.Workflows(compose.Config{}).Get(x.Workflow, x.Version)
	if !ok || w.Result == nil {
		return nil
	}
	outputs := map[string]json.RawMessage{}
	for _, a := range x.Activities {
		if a.State == activity.Done {
			outputs[a.Name] = a.Output
		}
	}
	raw, err := json.Marshal(w.Result(outputs))
	if err != nil {
		r.d.Logf("wispd: the result of run %s: %v", x.DisplayID, err)
		return nil
	}
	return raw
}

// Runs reports whether this wispd has the run id: executing it, or
// queued to.
func (r *Runner) Runs(id run.ID) bool { return r.executing(id) != nil }

// Queued reports whether the run id waits its turn in this wispd: a run
// of a OneAtATime workflow while another executes. It first waits until
// the execution has claimed the run, or waits its turn, or has stopped
// (waitClaim), so a run counted in line that takes its turn at once, as
// the run ahead of it ended meanwhile, isn't queued.
func (r *Runner) Queued(id run.ID) bool {
	x := r.executing(id)
	if x == nil {
		return false
	}
	x.waitClaim(r.ctx)
	return x.queued.Load()
}

// completed runs w.Completed for got, which completed: as its caller, its
// scope worked out again as for each activity (an empty one when that
// fails: it may act on nothing), with its environment, writing to its
// watchers.
func (r *Runner) completed(w run.Workflow, x *execution, got run.Run, env []string) {
	caller := got.Caller
	scope, err := r.d.Scope(r.d.Store.DB, caller)
	if err != nil {
		r.d.Logf("wispd: working out the scope of run %s's caller: %v", got.DisplayID, err)
		scope = actor.Scope{}
	}
	caller.Scope = scope
	stdout, stderr := x.b.writer(wire.StreamOut), x.b.writer(wire.StreamErr)
	ctx := actor.With(stdio.WithOutput(stdio.WithEnv(r.ctx, env), stdout, stderr), caller)
	w.Completed(ctx, r.d.Store, got, stderr, stdout)
}

// endOf is the end of a run whose execution returned err.
func endOf(err error) *wire.End {
	if err == nil {
		return &wire.End{}
	}
	return &wire.End{Error: &wire.Error{Code: string(errs.CodeOf(err)), Message: err.Error()}}
}

// Watch streams a run's updates. Of a run this wispd executes: its
// updates since its execution began (the last maxKept, 10000), then each
// new one, then its end; a line goes once it ends, at a \n or a \r. Of
// one whose execution here ended with an end within KeepEnded: the same,
// kept, so a watch that comes late, as a client's after it posted the
// start of a quick run, misses no line. Of one that has ended or is
// parked otherwise: its state and its end (a parked run's
// is the park's error). Of one running or undoing elsewhere, or with no
// owner: its state, then each change, polled, until it ends here or
// there. The channel closes after the end, when ctx ends, or with no end
// when the run is released. While ReleaseAll runs, a run released has no
// update: its channel closes, with none, when ctx ends (wispd stopping
// serving ends it), and the next wispd resumes it. A run that isn't one is
// not found.
func (r *Runner) Watch(ctx context.Context, id run.ID) (<-chan wire.RunUpdate, error) {
	if x := r.executing(id); x != nil {
		return x.b.watch(ctx), nil
	}
	// Checked after executing: an execution that ends moves from live to
	// ended in one step.
	if b := r.endedHere(id); b != nil {
		return b.watch(ctx), nil
	}
	got, err := run.Get(r.d.Store.DB, id)
	if err != nil {
		return nil, err
	}
	out := make(chan wire.RunUpdate)
	if r.restarting() && run.Interrupted(got, r.d.Alive) {
		// Released for the next wispd, which resumes it: no update, and
		// the stream stops when wispd stops serving or the watcher goes,
		// so the watcher reads it again from the next wispd.
		go func() {
			<-ctx.Done()
			close(out)
		}()
		return out, nil
	}
	go r.poll(ctx, got, out)
	return out, nil
}

// restarting reports whether ReleaseAll has begun.
func (r *Runner) restarting() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.releasing
}

func (r *Runner) executing(id run.ID) *execution {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.live[id]
}

// keepEnded is KeepEnded's default.
const keepEnded = 60 * time.Second

// maxEnded bounds how many ended executions are kept at once; past it the
// oldest goes first.
const maxEnded = 64

// endedExecution is an execution that ended here, kept for a late watch.
type endedExecution struct {
	b  *broadcast
	at time.Time
}

// keep keeps x, an execution of the run id that ended with an end, for
// KeepEnded, dropping what has been kept longer, and the oldest past
// maxEnded. A run released, or taken over, has no end here and isn't
// kept; nor is one unstrand released after an error of the engine's own,
// which is interrupted. Abandon, and a new execution of the run, drop
// what is kept. r.mu is held.
func (r *Runner) keep(id run.ID, x *execution) {
	now := r.d.Now()
	r.pruneEnded(now)
	for len(r.ended) >= maxEnded {
		var oldest run.ID
		for k, e := range r.ended {
			if oldest == "" || e.at.Before(r.ended[oldest].at) {
				oldest = k
			}
		}
		delete(r.ended, oldest)
	}
	r.ended[id] = endedExecution{b: x.b, at: now}
}

// pruneEnded drops each ended execution kept for KeepEnded or longer.
// r.mu is held.
func (r *Runner) pruneEnded(now time.Time) {
	for id, e := range r.ended {
		if now.Sub(e.at) >= r.d.KeepEnded {
			delete(r.ended, id)
		}
	}
}

// endedHere is the broadcast of the run id's execution here that ended
// within KeepEnded, or nil.
func (r *Runner) endedHere(id run.ID) *broadcast {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pruneEnded(r.d.Now())
	if e, ok := r.ended[id]; ok {
		return e.b
	}
	return nil
}

// poll gives got's state, then each change, until it ends or parks, or
// an execution here takes it over: from then on its broadcast's.
func (r *Runner) poll(ctx context.Context, got run.Run, out chan<- wire.RunUpdate) {
	defer close(out)
	send := func(u wire.RunUpdate) bool {
		select {
		case out <- u:
			return true
		case <-ctx.Done():
			return false
		}
	}
	last := RunOf(got, run.Interrupted(got, r.d.Alive))
	// A copy: last changes as the run does, while a watcher may still be
	// writing the update out.
	if !send(wire.RunUpdate{State: ptr(last)}) {
		return
	}
	tick := time.NewTicker(r.d.PollEvery)
	defer tick.Stop()
	for {
		if got.State != run.Running && got.State != run.Undoing {
			send(wire.RunUpdate{End: endOf(run.EndErr(got))})
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if x := r.executing(got.ID); x != nil {
			for u := range x.b.watch(ctx) {
				if !send(u) {
					return
				}
			}
			return
		}
		var err error
		if got, err = run.Get(r.d.Store.DB, got.ID); err != nil {
			r.d.Logf("wispd: watching a run: %v", err)
			return
		}
		if now := RunOf(got, run.Interrupted(got, r.d.Alive)); !reflect.DeepEqual(now, last) {
			last = now
			if !send(wire.RunUpdate{State: &now}) {
				return
			}
		}
	}
}

// ReleaseAll releases every run this wispd executes and waits until each
// has stopped after its current activity, or ctx ends: one still running
// then is left to the next wispd, which finds it interrupted. From the
// call on, Start starts nothing.
func (r *Runner) ReleaseAll(ctx context.Context) {
	r.mu.Lock()
	r.releasing = true
	xs := make([]*execution, 0, len(r.live))
	for _, x := range r.live {
		xs = append(xs, x)
	}
	r.mu.Unlock()
	for _, x := range xs {
		x.release()
	}
	for _, x := range xs {
		select {
		case <-x.done:
		case <-ctx.Done():
			return
		}
	}
}

// RunOf is a run as `wisp workflow` prints it. It leaves out the input, the
// environment and each activity's arguments and output. interrupted makes the
// state wire.RunInterrupted.
func RunOf(r run.Run, interrupted bool) wire.Run {
	w := wire.Run{
		ID: string(r.ID.Qid()), DisplayID: r.DisplayID, Workflow: r.Workflow, Version: r.Version,
		TaskID: string(r.TaskID), Task: r.Task, State: string(r.State),
		Reason: r.Reason, Error: r.Error, At: r.At(), OwnerPID: r.Owner.PID,
		Caller: wire.Caller{Kind: r.Caller.Kind, Task: r.Caller.Task, TaskID: r.Caller.TaskID, Pane: r.Caller.Pane,
			AgentID: r.Caller.AgentID},
		StartedAt: r.StartedAt, UpdatedAt: r.UpdatedAt, EndedAt: r.EndedAt,
		Activities: []wire.Activity{},
	}
	if interrupted {
		w.State = wire.RunInterrupted
		w.Undoing = r.State == run.Undoing
	}
	for _, a := range r.Activities {
		w.Activities = append(w.Activities, wire.Activity{
			Seq: a.Seq, Name: a.Name, Kind: string(a.Kind), State: string(a.State),
			Attempts: a.Attempts, Error: a.Error,
		})
	}
	return w
}

// without is env less the variable name.
func without(env []string, name string) []string {
	if env == nil {
		return nil
	}
	return slices.DeleteFunc(slices.Clone(env), func(pair string) bool { return strings.HasPrefix(pair, name+"=") })
}

func ptr[T any](v T) *T { return &v }
