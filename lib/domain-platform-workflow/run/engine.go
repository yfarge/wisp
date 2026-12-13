package run

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/probe"
	"wisp/lib/common/qid"
	"wisp/lib/common/stdio"
	"wisp/lib/domain-platform-events/log"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/lock"
	"wisp/lib/gateway/process"
	"wisp/lib/gateway/sqlite"
)

// Options are what an engine needs from the process it runs in. A zero
// field takes its default, but Self, which the process must give.
type Options struct {
	Now   func() time.Time    // default time.Now
	Sleep func(time.Duration) // default time.Sleep
	Self  Owner               // this process: its pid and start time
	// Alive reports whether an owner still runs; an error means it can't
	// tell, and the owner counts as live. Default: process.Alive.
	Alive func(Owner) (bool, error)
	// Scope works out a caller's scope again before each activity.
	// Default: none.
	Scope   func(q sqlite.Tx, a actor.Actor) (actor.Scope, error)
	Out     io.Writer       // stderr's lines: retries, undo, the pivot, parking; default none
	Stdout  io.Writer       // stdout's lines: what a command prints as its result; default this process's
	Verbose bool            // also a line per activity
	Backoff []time.Duration // the waits between tries; default {500 * time.Millisecond, 2 * time.Second}
	Limit   time.Duration   // an activity's deadline after the pivot; default 10 * time.Minute
	// Fail, when set, is called after each activity's Do, before its
	// checkpoint; an error it returns is the activity's. Tests set it.
	// Test builds map WISP_FAIL_ACTIVITY onto it.
	Fail func(workflow, activity string) error
	// Environ is the environment of the run's caller: its activities'
	// programs start with it (stdio.WithEnv), and a test build reads
	// WISP_FAIL_ACTIVITY from it. nil is this process's, as for a run the
	// CLI executes.
	Environ []string
	// Committed, when set, is called with the run's id after each commit
	// of a run this engine executes, cancels or abandons: the run then
	// reads as committed. wispd shows the run's state to its watchers, and
	// wakes the event dispatcher.
	Committed func(ID)
}

// Engine executes workflow runs stored in one database. It has no state
// of its own: everything it knows about a run is in the run's rows.
type Engine struct {
	st   *sqlite.Store
	reg  *Registry
	o    Options
	fail func(r Run, name string, kind activity.Kind) error // nil: no failpoint
}

// New is an engine over st that runs reg's workflows.
func New(st *sqlite.Store, reg *Registry, o Options) *Engine {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Sleep == nil {
		o.Sleep = time.Sleep
	}
	if o.Alive == nil {
		o.Alive = func(w Owner) (bool, error) { return process.Alive(w.PID, w.Started) }
	}
	if o.Out == nil {
		o.Out = io.Discard
	}
	if o.Stdout == nil {
		o.Stdout = os.Stdout
	}
	if o.Backoff == nil {
		o.Backoff = []time.Duration{500 * time.Millisecond, 2 * time.Second}
	}
	if o.Limit == 0 {
		o.Limit = 10 * time.Minute
	}
	e := &Engine{st: st, reg: reg, o: o, fail: envFail(filepath.Dir(st.Path), o.Environ)}
	if o.Fail != nil {
		e.fail = func(r Run, name string, _ activity.Kind) error { return o.Fail(r.Workflow, name) }
	}
	return e
}

// ErrLostClaim is Execute's error when another process claimed the run
// while this one ran it: this one stopped and wrote nothing more.
var ErrLostClaim error = errs.New(errs.Internal, "another process took over this workflow run; stopped")

// BusyError is Start's error when another unfinished run holds the task.
// Interrupted says the holder has no live owner (Decision 12): the caller
// decides whether to finish it first.
type BusyError struct {
	Holder      Run
	Interrupted bool
}

func (e *BusyError) Error() string {
	h := e.Holder
	if e.Interrupted {
		return fmt.Sprintf("%s has an interrupted %s run %s", h.Task, h.Workflow, h.DisplayID)
	}
	return fmt.Sprintf("%s is busy: %s run %s (pid %d)", h.Task, h.Workflow, h.DisplayID, h.Owner.PID)
}

// ErrCode marks a busy task as a conflict.
func (e *BusyError) ErrCode() errs.Code { return errs.Conflict }

// ParkedError is a parked run: Execute's when the run parked, and Start's
// (Held) when a parked run holds the task.
type ParkedError struct {
	Run  Run
	Held bool
}

func (e *ParkedError) Error() string {
	r := e.Run
	if e.Held {
		return fmt.Sprintf("%s has a parked %s run: wisp workflow show %s", r.Task, r.Workflow, r.DisplayID)
	}
	return fmt.Sprintf("%s: %s parked at %s: %s; wisp workflow show %s", r.Task, r.Workflow, e.Activity(), r.Reason, r.DisplayID)
}

// Activity is the activity the run parked at (Run.At).
func (e *ParkedError) Activity() string { return e.Run.At() }

// ErrCode marks a parked run's error.
func (e *ParkedError) ErrCode() errs.Code { return errs.Parked }

// Interrupted reports whether a running or undoing run has no live owner.
// An owner alive can't check counts as live.
func Interrupted(r Run, alive func(Owner) (bool, error)) bool {
	if r.State != Running && r.State != Undoing {
		return false
	}
	if r.Owner == (Owner{}) {
		return true
	}
	live, err := alive(r.Owner)
	return err == nil && !live
}

// Begin is what Start needs to start a run.
type Begin struct {
	Workflow  string // the latest version is used
	Plan      Plan
	LockKey   string // a task's qid: TaskID's, which Start checks
	TaskID    qid.Qid
	Task      string
	Input     any
	Env       []string // the starting process's environment; Storable's part is stored
	MakesTask bool     // Decision 10: TaskID is in the caller's scope from the start
}

// Start writes the run, its whole plan and its lock in one transaction,
// as the caller in ctx, owned by this process (Options.Self), so it never
// reads as interrupted while this process lives: this process executes
// it next, or releases it (Release) for another to. It returns
// check.ErrNoCaller with no actor, a *BusyError (a conflict) when the key is held by a running or
// undoing run, and a *ParkedError when it is held by a parked one. The
// caller decides about an interrupted holder (Decision 12): the
// *BusyError says whether it is. The environment is stored without its
// secret-named variables (Insert applies Storable).
func (e *Engine) Start(ctx context.Context, b Begin) (Run, error) {
	a, ok := actor.From(ctx)
	if !ok {
		return Run{}, check.ErrNoCaller
	}
	if err := e.hasSelf(); err != nil {
		return Run{}, err
	}
	w, ok := e.reg.Latest(b.Workflow)
	if !ok {
		return Run{}, errs.New(errs.Internal, "this build has no workflow %s", b.Workflow)
	}
	if b.LockKey == "" {
		return Run{}, errs.New(errs.Internal, "a %s run needs a key to lock", b.Workflow)
	}
	// The run locks the task it acts on: workflow_run allows one unfinished
	// run per task, and another key would meet that as a raw error, not a
	// *BusyError.
	if b.LockKey != string(b.TaskID) {
		return Run{}, errs.New(errs.Internal, "a %s run locks %s but acts on task %q", b.Workflow, b.LockKey, b.TaskID)
	}
	acts, pivot, err := planRows(w, b.Plan)
	if err != nil {
		return Run{}, err
	}
	now := e.o.Now()
	id := qid.NewOf[qid.Run](now)
	r := Run{
		ID: id, DisplayID: id.DisplayID(), Workflow: w.Name, Version: w.Version, TaskID: b.TaskID, Task: b.Task,
		Caller: actor.Actor{Kind: a.Kind, Task: a.Task, TaskID: a.TaskID, Pane: a.Pane},
		Env:    b.Env, State: Running, Pivot: pivot, MakesTask: b.MakesTask, Owner: e.o.Self,
		StartedAt: now, UpdatedAt: now, Activities: acts,
	}
	if r.Input, err = toJSON(b.Input); err != nil {
		return Run{}, fmt.Errorf("%s's input: %w", b.Workflow, err)
	}

	tx, err := e.st.DB.Begin()
	if err != nil {
		return Run{}, err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	// The holder is read before the run is written: the table allows one
	// unfinished run per task, so writing a second would fail first. The
	// transaction is immediate, so no other process takes the key between.
	holderID, err := lock.Holder(tx, b.LockKey)
	if err != nil {
		return Run{}, err
	}
	if holderID == "" {
		if err := Insert(tx, r); err != nil {
			return Run{}, err
		}
		if holderID, err = lock.Take(tx, b.LockKey, id.Qid()); err != nil {
			return Run{}, err
		}
	}
	if holderID != "" {
		holder, err := Get(tx, ID(holderID))
		if err != nil {
			return Run{}, err
		}
		_ = tx.Rollback() // before asking ps, which may be slow
		if holder.State == Parked {
			return Run{}, &ParkedError{Run: holder, Held: true}
		}
		return Run{}, &BusyError{Holder: holder, Interrupted: Interrupted(holder, e.o.Alive)}
	}
	if err := tx.Commit(); err != nil {
		return Run{}, err
	}
	return Get(e.st.DB, id)
}

// planRows is a plan's activities as rows, all pending, and the pivot's
// seq (0 for none). A step the workflow hasn't, an activity with no Do, a
// checked activity with no probe, a step named twice or a pivot that
// isn't a step is wisp's bug.
func planRows(w Workflow, p Plan) ([]activity.Row, int, error) {
	var rows []activity.Row
	pivot := 0
	seen := map[string]bool{}
	for i, s := range p.Steps {
		d, ok := w.def(s.Name)
		switch {
		case !ok:
			return nil, 0, errs.New(errs.Internal, "%s v%d has no activity %s", w.Name, w.Version, s.Name)
		case d.Do == nil:
			return nil, 0, errs.New(errs.Internal, "%s's activity %s has no Do", w.Name, s.Name)
		case d.Kind == activity.Checked && d.Probe == nil:
			return nil, 0, errs.New(errs.Internal, "%s's activity %s is checked but has no probe", w.Name, s.Name)
		case seen[s.Name]:
			return nil, 0, errs.New(errs.Internal, "%s's plan names %s twice", w.Name, s.Name)
		}
		seen[s.Name] = true
		args, err := toJSON(s.Args)
		if err != nil {
			return nil, 0, fmt.Errorf("%s's args: %w", s.Name, err)
		}
		rows = append(rows, activity.Row{Seq: i + 1, Name: s.Name, Kind: d.Kind, Args: args, State: activity.Pending})
		if s.Name == p.Pivot {
			pivot = i + 1
		}
	}
	if p.Pivot != "" && pivot == 0 {
		return nil, 0, errs.New(errs.Internal, "%s's pivot %s isn't one of its steps", w.Name, p.Pivot)
	}
	return rows, pivot, nil
}

// toJSON is v as JSON: nil for none, and a json.RawMessage as it is.
func toJSON(v any) (json.RawMessage, error) {
	switch v := v.(type) {
	case nil:
		return nil, nil
	case json.RawMessage:
		return v, nil
	}
	return json.Marshal(v)
}

// Execute claims the run and runs it until it ends or parks. It returns
// nil when the run completes; the activity's error, as it was, when it
// fails (after undoing it, before the pivot); a *ParkedError when it
// parks; an error in ErrCancelled's chain when it is cancelled;
// ErrReleased when a Release stopped it; ErrLostClaim when another
// process takes it over; and a conflict when a live process owns it.
// Each activity runs as the run's caller, never as ctx's. A parked run
// keeps its lock: Execute releases it only at an end state. sig carries
// the process's signals (nil for none); each is acted on after the
// current activity. A run that was undoing, or parked while undoing,
// goes on undoing, and ends as the undo would have.
func (e *Engine) Execute(ctx context.Context, id ID, sig <-chan Signal) (Run, error) {
	r, err := e.claim(id, nil)
	if err != nil {
		return r, err
	}
	x := e.newExecution(ctx, r, sig)
	if r.State == Undoing {
		return x.result(x.undoRest())
	}
	return x.result(x.forward())
}

// newExecution is an execution of r, which this process has claimed. Its
// context carries the run's id, its caller's environment (Options.Environ)
// and the engine's writers (package stdio), so what the activities' gateways
// run and print is the run's. A writer that is a file goes as the file, so
// a program a gateway runs writes to it directly, a terminal included.
func (e *Engine) newExecution(ctx context.Context, r Run, sig <-chan Signal) *execution {
	x := &execution{e: e, run: r, outputs: map[string]json.RawMessage{},
		sig: sig, out: &syncWriter{w: e.o.Out}, stdout: &syncWriter{w: e.o.Stdout}}
	ctx = stdio.WithOutput(stdio.WithEnv(ctx, e.o.Environ), fileOr(e.o.Stdout, x.stdout), fileOr(e.o.Out, x.out))
	x.ctx = log.WithRun(ctx, r.ID.Qid())
	return x
}

// fileOr is w when it is a file, which needs no lock and which a program
// a gateway runs can write to itself (the CLI's terminal), else locked.
func fileOr(w io.Writer, locked io.Writer) io.Writer {
	if f, ok := w.(*os.File); ok {
		return f
	}
	return locked
}

// committed tells Options.Committed that the run id's change is committed.
func (e *Engine) committed(id ID) {
	if e.o.Committed != nil {
		e.o.Committed(id)
	}
}

// result is the run as it now reads, with err; a *ParkedError gets that
// run. After ErrLostClaim the run is another process's, and isn't read.
func (x *execution) result(err error) (Run, error) {
	if errors.Is(err, ErrLostClaim) {
		return x.run, err
	}
	got, rerr := Get(x.e.st.DB, x.run.ID)
	if rerr != nil {
		return x.run, errors.Join(err, rerr)
	}
	var p *ParkedError
	if errors.As(err, &p) {
		p.Run = got
	}
	return got, err
}

// claim makes this process the run's owner by compare-and-set on its
// epoch. It may claim a run with no owner, one it owns already, or one
// whose owner has stopped; never an ended one. An owner alive can't check
// counts as live. check, when set, may refuse the run as read: the
// compare-and-set then fails if the run changed after that read. A run
// parked while undoing is claimed undoing, keeping its cancel and error.
func (e *Engine) claim(id ID, check func(Run) error) (Run, error) {
	if err := e.hasSelf(); err != nil {
		return Run{}, err
	}
	// ps runs before the transaction, which then holds the write lock
	// only for the compare-and-set.
	r, err := Get(e.st.DB, id)
	if err != nil {
		return r, err
	}
	if ended(r) {
		return r, endedError(r)
	}
	if err := e.ownerStopped(r); err != nil {
		return r, err
	}
	if check != nil {
		if err := check(r); err != nil {
			return r, err
		}
	}
	// A parked run goes on as it was going: undoing, or forward.
	state := r.State
	switch {
	case state == Parked && r.Undo:
		state = Undoing
	case state == Parked:
		state = Running
	}
	tx, err := e.st.DB.Begin()
	if err != nil {
		return r, err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	ok, err := claim(tx, id, r.Epoch, e.o.Self, state, e.o.Now())
	if err != nil {
		return r, err
	}
	if !ok {
		// Another process claimed it between the read and the write.
		_ = tx.Rollback()
		if now, err := Get(e.st.DB, id); err == nil && now.Owner.PID != 0 {
			return now, errs.New(errs.Conflict, "run %s is being run by pid %d", now.DisplayID, now.Owner.PID)
		}
		return r, errs.New(errs.Conflict, "run %s changed while wisp claimed it; try again", r.DisplayID)
	}
	// Read in the claim's transaction: read after it commits, the run
	// could carry another process's epoch, which claimed it since.
	claimed, err := Get(tx, id)
	if err != nil {
		return r, err
	}
	if err := tx.Commit(); err != nil {
		return r, err
	}
	e.committed(id)
	return claimed, nil
}

// hasSelf is nil when the engine knows this process's pid and start time.
// process.Alive takes an owner with no start time as stopped, so another
// process could claim a run this one starts or runs.
func (e *Engine) hasSelf() error {
	if e.o.Self.PID == 0 || e.o.Self.Started == "" {
		return errs.New(errs.Internal, "the engine has no pid and start time to own a run as")
	}
	return nil
}

// ownerStopped is nil when the run has no owner but this process, or its
// owner has stopped; else the conflict to return.
func (e *Engine) ownerStopped(r Run) error {
	if r.Owner == (Owner{}) || r.Owner == e.o.Self {
		return nil
	}
	live, err := e.o.Alive(r.Owner)
	if err != nil {
		return errs.New(errs.Conflict, "couldn't tell whether pid %d, which ran run %s, still runs (%v); try again",
			r.Owner.PID, r.DisplayID, err)
	}
	if live {
		return errs.New(errs.Conflict, "run %s is being run by pid %d", r.DisplayID, r.Owner.PID)
	}
	return nil
}

// execution is one Execute of a run this process has claimed: run holds
// the epoch every write carries.
type execution struct {
	e       *Engine
	ctx     context.Context // carries the run's id
	run     Run
	outputs map[string]json.RawMessage // done activities', by name
	out     io.Writer                  // Options.Out, shared with the goroutine that handles signals
	stdout  io.Writer                  // Options.Stdout, shared with the activity's goroutines
	sig     <-chan Signal

	// Set while the run runs, only by the goroutine that called Execute
	// (which handles the signals), but undid: the goroutine an undo runs
	// on sets it before watch returns.
	current current
	cancel  bool // a Cancel came while an activity before the pivot ran
	stop    bool // a Park came
	release bool // a Release came
	undoing bool
	undid   bool  // an Undo ran
	cause   error // the failure being undone, as it was; nil when resumed, which reads it from the run
	// failedOutput is the output of the last try of a checked or
	// unchecked activity whose Do gave one before the failpoint failed
	// it; failed stores it with the failure, for the undo.
	failedOutput json.RawMessage
}

func (x *execution) printf(format string, args ...any) {
	fmt.Fprintf(x.out, "wisp: "+format+"\n", args...)
}

// forward runs each activity that isn't done, in order, then completes
// the run. Before each, it acts on what signals asked: a release, a park,
// or a cancel, which undoes the run. A failure before the pivot, or at
// it, undoes the run; after it, the run parks.
func (x *execution) forward() error {
	w, ok := x.e.reg.Get(x.run.Workflow, x.run.Version)
	if !ok {
		return x.park(fmt.Sprintf("this build has no %s v%d", x.run.Workflow, x.run.Version))
	}
	for i := range x.run.Activities {
		a := &x.run.Activities[i]
		if a.State == activity.Done || a.State == activity.Skipped {
			x.outputs[a.Name] = a.Output
			continue
		}
		d, ok := w.def(a.Name)
		if !ok {
			return x.park(fmt.Sprintf("this build's %s v%d has no activity %s", w.Name, w.Version, a.Name))
		}
		if stop := x.between(); stop != nil {
			return stop
		}
		if x.e.o.Verbose {
			x.printf("%s", a.Name)
		}
		var failure, stop error
		x.watch(a, func() { failure, stop = x.step(a, d) })
		if stop != nil {
			return stop
		}
		if failure != nil {
			if err := x.failed(a, d, failure); err != nil {
				return err
			}
		}
	}
	// What came during the last activity is acted on as before any other:
	// a Park parks the run, as its line said, and a cancel undoes it.
	if stop := x.between(); stop != nil {
		return stop
	}
	return x.end(Completed, nil, nil)
}

// between acts on what signals and other processes asked, before the
// next activity: a release, a park or a cancel. A signal sent since the
// last activity ended is handled first, as of that activity, so a Ctrl-C
// just before the pivot cancels rather than wait for the pivot.
func (x *execution) between() error {
	x.drain()
	if stop := x.interrupt(); stop != nil {
		return stop
	}
	cancel, err := x.cancelled()
	if err != nil {
		return err
	}
	if cancel {
		return x.undo(true, nil, nil)
	}
	return nil
}

// step runs one activity that isn't done. A started one was cut short: a
// checked one is probed first, and an unchecked one runs again. failure
// is the activity's error after its tries; stop is the engine's own, or
// a parked run's.
func (x *execution) step(a *activity.Row, d activity.Def) (failure, stop error) {
	again := false
	if a.State == activity.Started {
		switch d.Kind {
		case activity.Checked:
			outcome, err := x.probe(a, d)
			switch {
			case err != nil:
				return nil, x.park(fmt.Sprintf("couldn't tell whether %s happened: %v", a.Name, err) + x.forwardWaysOut(a.Seq))
			case outcome == probe.Happened:
				return nil, x.done(a, nil, nil)
			case outcome != probe.NotHappened:
				return nil, x.park(fmt.Sprintf("couldn't tell whether %s happened", a.Name) + x.forwardWaysOut(a.Seq))
			}
		case activity.Unchecked:
			again = true
		}
	}
	tries := len(x.e.o.Backoff) + 1
	for n := 1; ; n++ {
		err, stop := x.try(a, d)
		if stop != nil {
			return nil, stop
		}
		if again {
			x.printf("ran %s again: it may have run before", a.Name)
			again = false
		}
		if err == nil {
			return nil, nil
		}
		if n < tries && x.retryable(d, err) {
			wait := x.e.o.Backoff[n-1]
			x.printf("%s failed (%v); trying again in %s (%d of %d)", a.Name, err, wait, n+1, tries)
			x.e.o.Sleep(wait)
			continue
		}
		return err, nil
	}
}

// retryable reports whether a failure is tried again: only a local or
// checked activity's, only with no code anywhere in its chain (a refusal,
// ErrNoCaller and ErrLostClaim all have one), not past its time limit,
// and not once ctx is done. A script may not be safe to run twice in a
// row.
func (x *execution) retryable(d activity.Def, err error) bool {
	var coded errs.Coded
	var limit *pastLimit
	return d.Kind != activity.Unchecked && !errors.As(err, &coded) && !errors.As(err, &limit) && x.ctx.Err() == nil
}

// pastLimit is the failure of an activity after the pivot that ran past
// its time limit.
type pastLimit struct{ limit time.Duration }

func (e *pastLimit) Error() string { return fmt.Sprintf("ran past its %s limit", limitText(e.limit)) }

// limitText is d as a person writes it: 10m, not 10m0s.
func limitText(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

// try makes one attempt at an activity. failure is the activity's;
// stop is the engine's own (the run was lost, or a write failed), after
// which it writes nothing more. A local activity runs inside the
// transaction its checkpoint commits in; a checked or unchecked one is
// marked started first, in a checkpoint of its own.
func (x *execution) try(a *activity.Row, d activity.Def) (failure, stop error) {
	ctx, err := x.callerCtx()
	a.Attempts++
	if err != nil {
		return err, nil
	}
	// After the pivot an activity can't be cancelled, so it has a time
	// limit; past it, it fails and the run parks.
	if x.pastPivot(a.Seq) {
		limit := d.Limit
		if limit == 0 {
			limit = x.e.o.Limit
		}
		lctx, cancel := context.WithTimeout(ctx, limit)
		defer cancel()
		defer func() {
			if failure != nil && errors.Is(lctx.Err(), context.DeadlineExceeded) && x.ctx.Err() == nil {
				failure = &pastLimit{limit: limit}
			}
		}()
		ctx = lctx
	}
	now := x.e.o.Now()
	x.failedOutput = nil
	c := x.call(a)
	if d.Kind != activity.Local {
		row := *a
		row.State, row.StartedAt, row.Error = activity.Started, now, ""
		if stop := x.write(func(tx *sql.Tx) (bool, error) { return setActivity(tx, x.run.ID, x.run.Epoch, now, row) }); stop != nil {
			return nil, stop
		}
		*a = row
		out, err := x.do(ctx, a, d, c)
		if err != nil {
			x.failedOutput = out
			return err, nil
		}
		return nil, x.done(a, out, nil)
	}

	tx, err := x.e.st.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	ok, err := Checkpoint(tx, x.run.ID, x.run.Epoch, now)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrLostClaim
	}
	c.Tx = tx
	out, err := x.do(ctx, a, d, c)
	if err != nil {
		return err, nil
	}
	return nil, x.done(a, out, tx)
}

// do is the activity's Do, its output as JSON, then the failpoint. When
// the failpoint fails it, the output is given with the failure: the Do
// did its work.
func (x *execution) do(ctx context.Context, a *activity.Row, d activity.Def, c activity.Call) (json.RawMessage, error) {
	out, err := d.Do(ctx, c)
	if err != nil {
		return nil, err
	}
	j, err := toJSON(out)
	if err != nil {
		return nil, errs.New(errs.Internal, "%s's output: %w", a.Name, err)
	}
	if x.e.fail != nil {
		if err := x.e.fail(x.run, a.Name, d.Kind); err != nil {
			return j, err
		}
	}
	return j, nil
}

// probe asks a started checked activity whether it happened, as the
// run's caller.
func (x *execution) probe(a *activity.Row, d activity.Def) (probe.Outcome, error) {
	ctx, err := x.callerCtx()
	if err != nil {
		return 0, err
	}
	return d.Probe(ctx, x.call(a))
}

// call is what the activity a gets: its args, the run's input, the
// outputs so far and the run's writers.
func (x *execution) call(a *activity.Row) activity.Call {
	return activity.Call{Args: a.Args, Input: x.run.Input, Outputs: x.outputs, Out: x.out, Stdout: x.stdout}
}

// done records an activity as done with output. tx is a local
// activity's open transaction, which done commits; nil writes in a
// transaction of its own.
func (x *execution) done(a *activity.Row, output json.RawMessage, tx *sql.Tx) error {
	row := *a
	row.State, row.Output, row.Error, row.FinishedAt = activity.Done, output, "", x.e.o.Now()
	set := func(tx *sql.Tx) (bool, error) { return setActivity(tx, x.run.ID, x.run.Epoch, row.FinishedAt, row) }
	if tx == nil {
		if stop := x.write(set); stop != nil {
			return stop
		}
	} else {
		ok, err := set(tx)
		if err != nil {
			return err
		}
		if !ok {
			return ErrLostClaim
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		x.e.committed(x.run.ID)
	}
	*a = row
	x.outputs[a.Name] = output
	return nil
}

// failed handles an activity's failure after its tries. A best-effort
// activity's is a warning, and the activity counts as done. Else, after
// the pivot, the run parks with the error as its reason; before it, or
// at it, the run is undone and ends failed, and failed returns err as it
// was, unless a cancel came meanwhile: then it ends cancelled. A local
// activity that failed stays pending: nothing of it was committed.
func (x *execution) failed(a *activity.Row, d activity.Def, err error) error {
	now := x.e.o.Now()
	row := *a
	row.Error = err.Error()
	if d.BestEffort {
		x.printf("warning: %s failed: %v", a.Name, err)
		row.State, row.FinishedAt = activity.Done, now
		if stop := x.write(func(tx *sql.Tx) (bool, error) { return setActivity(tx, x.run.ID, x.run.Epoch, now, row) }); stop != nil {
			return stop
		}
		*a = row
		x.outputs[a.Name] = nil
		return nil
	}
	if d.Kind == activity.Local {
		row.State = activity.Pending
	} else {
		row.State, row.FinishedAt, row.Output = activity.Failed, now, x.failedOutput
	}
	if x.pastPivot(a.Seq) {
		stop := x.write(func(tx *sql.Tx) (bool, error) {
			if ok, err := setActivity(tx, x.run.ID, x.run.Epoch, now, row); err != nil || !ok {
				return ok, err
			}
			return park(tx, x.run.ID, x.run.Epoch, err.Error(), a.Seq, now)
		})
		if stop != nil {
			return stop
		}
		*a = row
		x.run.State, x.run.Reason, x.run.ParkedSeq = Parked, err.Error(), a.Seq
		return &ParkedError{Run: x.run}
	}
	// A cancel that came while it ran may be what failed it, as a Ctrl-C
	// to the terminal's process group stops a foreground teardown: the
	// run is undone as cancelled, after a line with the error, which the
	// cancelled run doesn't return. The signal may be read only now.
	x.drain()
	cancel, cerr := x.cancelled()
	if cerr != nil {
		return cerr
	}
	if cancel {
		x.printf("%s failed: %v", a.Name, err)
		return x.undo(true, nil, &row)
	}
	return x.undo(false, err, &row)
}

// end puts the run in an end state in one transaction: the failed
// activity's row (if any), ended_at, no environment, no owner, the lock
// released, and every run that ended more than 30 days before swept.
func (x *execution) end(state State, cause error, row *activity.Row) error {
	now := x.e.o.Now()
	errText := ""
	if cause != nil {
		errText = cause.Error()
	}
	return x.write(func(tx *sql.Tx) (bool, error) {
		if row != nil {
			if ok, err := setActivity(tx, x.run.ID, x.run.Epoch, now, *row); err != nil || !ok {
				return ok, err
			}
		}
		if ok, err := end(tx, x.run.ID, x.run.Epoch, state, errText, now); err != nil || !ok {
			return ok, err
		}
		if err := lock.Release(tx, x.run.ID.Qid()); err != nil {
			return false, err
		}
		_, err := Sweep(tx, now)
		return err == nil, err
	})
}

// forwardWaysOut ends the reason of a park on a probe that can't tell
// whether the activity at seq happened, going forward: resume probes it
// again; before the pivot, cancel undoes the run, and at the pivot or
// past it, which a cancel can't undo (passedPivot), abandon leaves things
// as they are.
func (x *execution) forwardWaysOut(seq int) string {
	if x.run.Pivot == 0 || seq < x.run.Pivot {
		return fmt.Sprintf("; wisp workflow resume %[1]s goes on, wisp workflow cancel %[1]s undoes it", x.run.DisplayID)
	}
	return fmt.Sprintf("; wisp workflow resume %[1]s goes on, "+
		"or wisp workflow cancel --abandon %[1]s leaves it as it is", x.run.DisplayID)
}

// park parks the run with reason, keeping its lock, at the activity it
// would do next: undoing, the one it undoes next; else the one it runs
// next. It returns the *ParkedError Execute fills in.
func (x *execution) park(reason string) error {
	return x.parkAt(nextSeq(x.run.Activities, x.undoing), reason)
}

// parkAt parks the run at the activity whose seq is seq, with reason. The
// run stores where, so it reads back parked there.
func (x *execution) parkAt(seq int, reason string) error {
	now := x.e.o.Now()
	if stop := x.write(func(tx *sql.Tx) (bool, error) { return park(tx, x.run.ID, x.run.Epoch, reason, seq, now) }); stop != nil {
		return stop
	}
	x.run.State, x.run.Reason, x.run.ParkedSeq = Parked, reason, seq
	return &ParkedError{Run: x.run}
}

// write runs f in a transaction and commits it. f reports false when the
// run's epoch moved: write then rolls back and returns ErrLostClaim.
func (x *execution) write(f func(tx *sql.Tx) (bool, error)) error {
	tx, err := x.e.st.DB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	ok, err := f(tx)
	if err != nil {
		return err
	}
	if !ok {
		return ErrLostClaim
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	x.e.committed(x.run.ID)
	return nil
}

// callerCtx is the execution's context with the run's caller in it, its
// scope worked out again now. A run that makes its task has that task in
// scope from the start.
func (x *execution) callerCtx() (context.Context, error) {
	a := x.run.Caller
	if x.e.o.Scope != nil {
		s, err := x.e.o.Scope(x.e.st.DB, a)
		if err != nil {
			return nil, fmt.Errorf("working out %s's scope: %w", a.Kind, err)
		}
		a.Scope = s
	}
	if x.run.MakesTask && !a.Scope.HasTask(string(x.run.TaskID)) {
		a.Scope.Tasks = append(slices.Clone(a.Scope.Tasks), string(x.run.TaskID))
	}
	return actor.With(x.ctx, a), nil
}
