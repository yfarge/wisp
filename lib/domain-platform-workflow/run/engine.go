package run

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/probe"
	"wisp/lib/common/qid"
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
	Verbose bool            // also a line per activity
	Backoff []time.Duration // the waits between tries; default {500 * time.Millisecond, 2 * time.Second}
	Limit   time.Duration   // an activity's deadline after the pivot; default 10 * time.Minute
	// Fail, when set, is called after each activity's Do, before its
	// checkpoint; an error it returns is the activity's. Tests set it.
	// Test builds map WISP_FAIL_ACTIVITY onto it.
	Fail func(workflow, activity string) error
}

// Engine executes workflow runs stored in one database. It has no state
// of its own: everything it knows about a run is in the run's rows.
type Engine struct {
	st   *sqlite.Store
	reg  *Registry
	o    Options
	fail func(r Run, activity string) error // nil: no failpoint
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
	if o.Backoff == nil {
		o.Backoff = []time.Duration{500 * time.Millisecond, 2 * time.Second}
	}
	if o.Limit == 0 {
		o.Limit = 10 * time.Minute
	}
	e := &Engine{st: st, reg: reg, o: o, fail: envFail(filepath.Dir(st.Path))}
	if o.Fail != nil {
		e.fail = func(r Run, name string) error { return o.Fail(r.Workflow, name) }
	}
	return e
}

// Signal is what the process executing a run asks of it, between
// activities.
type Signal int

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
	return fmt.Sprintf("%s: %s parked at %s: %s; wisp workflow show %s", r.Task, r.Workflow, parkedAt(r), r.Reason, r.DisplayID)
}

// ErrCode marks a parked run's error.
func (e *ParkedError) ErrCode() errs.Code { return errs.Parked }

// parkedAt is the activity a run stopped at: its first that isn't done.
func parkedAt(r Run) string {
	for _, a := range r.Activities {
		if a.State != activity.Done && a.State != activity.Skipped && a.State != activity.Undone {
			return a.Name
		}
	}
	if len(r.Activities) > 0 {
		return r.Activities[len(r.Activities)-1].Name
	}
	return "its start"
}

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
	LockKey   string // a task's qid
	TaskID    qid.Qid
	Task      string
	Input     any
	Env       []string // the starting process's environment; Storable's part is stored
	MakesTask bool     // Decision 10: TaskID is in the caller's scope from the start
}

// Start writes the run, its whole plan and its lock in one transaction,
// as the caller in ctx, unowned. It returns check.ErrNoCaller with no
// actor, a *BusyError (a conflict) when the key is held by a running or
// undoing run, and a *ParkedError when it is held by a parked one. The
// caller decides about an interrupted holder (Decision 12): the
// *BusyError says whether it is. The environment is stored without its
// secret-named variables (Storable).
func (e *Engine) Start(ctx context.Context, b Begin) (Run, error) {
	a, ok := actor.From(ctx)
	if !ok {
		return Run{}, check.ErrNoCaller
	}
	w, ok := e.reg.Latest(b.Workflow)
	if !ok {
		return Run{}, errs.New(errs.Internal, "this build has no workflow %s", b.Workflow)
	}
	if b.LockKey == "" {
		return Run{}, errs.New(errs.Internal, "a %s run needs a key to lock", b.Workflow)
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
		Env:    Storable(b.Env), State: Running, Pivot: pivot, MakesTask: b.MakesTask,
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
	if err := Insert(tx, r); err != nil {
		return Run{}, err
	}
	holderID, err := lock.Take(tx, b.LockKey, id.Qid())
	if err != nil {
		return Run{}, err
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
// seq (0 for none). A step the workflow hasn't, a checked activity with no
// probe, a step named twice or a pivot that isn't a step is wisp's bug.
func planRows(w Workflow, p Plan) ([]activity.Row, int, error) {
	var rows []activity.Row
	pivot := 0
	seen := map[string]bool{}
	for i, s := range p.Steps {
		d, ok := w.def(s.Name)
		switch {
		case !ok:
			return nil, 0, errs.New(errs.Internal, "%s v%d has no activity %s", w.Name, w.Version, s.Name)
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
// fails; a *ParkedError when it parks; ErrLostClaim when another process
// takes it over; and a conflict when a live process owns it. Each
// activity runs as the run's caller, never as ctx's. A parked run keeps
// its lock: Execute releases it only at an end state. sig carries signals
// from the process; none is acted on yet.
func (e *Engine) Execute(ctx context.Context, id ID, sig <-chan Signal) (Run, error) {
	r, err := e.claim(id)
	if err != nil {
		return r, err
	}
	x := &execution{e: e, ctx: log.WithRun(ctx, id.Qid()), run: r, outputs: map[string]json.RawMessage{}}
	err = x.forward()
	if errors.Is(err, ErrLostClaim) {
		return x.run, err
	}
	got, rerr := Get(e.st.DB, id)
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
// whose owner has stopped. An owner alive can't check counts as live.
func (e *Engine) claim(id ID) (Run, error) {
	if e.o.Self.PID == 0 {
		return Run{}, errs.New(errs.Internal, "the engine has no owner to claim run %s as", id)
	}
	// ps runs before the transaction, which then holds the write lock
	// only for the compare-and-set.
	r, err := Get(e.st.DB, id)
	if err != nil {
		return r, err
	}
	switch r.State {
	case Completed, Cancelled, Failed:
		return r, errs.New(errs.Conflict, "run %s has already ended: %s", r.DisplayID, r.State)
	}
	if err := e.ownerStopped(r); err != nil {
		return r, err
	}
	state := r.State
	if state == Parked {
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
	if err := tx.Commit(); err != nil {
		return r, err
	}
	return Get(e.st.DB, id)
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
}

func (x *execution) printf(format string, args ...any) {
	fmt.Fprintf(x.e.o.Out, "wisp: "+format+"\n", args...)
}

// forward runs each activity that isn't done, in order, then completes
// the run.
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
		if x.e.o.Verbose {
			x.printf("%s", a.Name)
		}
		if err := x.step(a, d); err != nil {
			return err
		}
	}
	return x.end(Completed, nil, nil)
}

// step runs one activity that isn't done. A started one was cut short: a
// checked one is probed first, and an unchecked one runs again.
func (x *execution) step(a *activity.Row, d activity.Def) error {
	again := false
	if a.State == activity.Started {
		switch d.Kind {
		case activity.Checked:
			outcome, err := x.probe(a, d)
			switch {
			case err != nil:
				return x.park(fmt.Sprintf("couldn't tell whether %s happened: %v", a.Name, err))
			case outcome == probe.Happened:
				return x.done(a, nil, nil)
			case outcome != probe.NotHappened:
				return x.park(fmt.Sprintf("couldn't tell whether %s happened", a.Name))
			}
		case activity.Unchecked:
			again = true
		}
	}
	tries := len(x.e.o.Backoff) + 1
	for n := 1; ; n++ {
		err, stop := x.try(a, d)
		if stop != nil {
			return stop
		}
		if again {
			x.printf("ran %s again: it may have run before", a.Name)
			again = false
		}
		if err == nil {
			return nil
		}
		if n < tries && x.retryable(d, err) {
			wait := x.e.o.Backoff[n-1]
			x.printf("%s failed (%v); trying again in %s (%d of %d)", a.Name, err, wait, n+1, tries)
			x.e.o.Sleep(wait)
			continue
		}
		return x.failed(a, d, err)
	}
}

// retryable reports whether a failure is tried again: only a local or
// checked activity's, only with no code anywhere in its chain (a refusal,
// ErrNoCaller and ErrLostClaim all have one), and not once ctx is done.
// A script may not be safe to run twice in a row.
func (x *execution) retryable(d activity.Def, err error) bool {
	var coded errs.Coded
	return d.Kind != activity.Unchecked && !errors.As(err, &coded) && x.ctx.Err() == nil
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
	now := x.e.o.Now()
	c := activity.Call{Args: a.Args, Outputs: x.outputs, Out: x.e.o.Out}
	if d.Kind != activity.Local {
		row := *a
		row.State, row.StartedAt, row.Error = activity.Started, now, ""
		if stop := x.write(func(tx *sql.Tx) (bool, error) { return setActivity(tx, x.run.ID, x.run.Epoch, now, row) }); stop != nil {
			return nil, stop
		}
		*a = row
		out, err := x.do(ctx, a, d, c)
		if err != nil {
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

// do is the activity's Do, then the failpoint, then its output as JSON.
func (x *execution) do(ctx context.Context, a *activity.Row, d activity.Def, c activity.Call) (json.RawMessage, error) {
	out, err := d.Do(ctx, c)
	if err == nil && x.e.fail != nil {
		err = x.e.fail(x.run, a.Name)
	}
	if err != nil {
		return nil, err
	}
	j, err := toJSON(out)
	if err != nil {
		return nil, errs.New(errs.Internal, "%s's output: %w", a.Name, err)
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
	return d.Probe(ctx, activity.Call{Args: a.Args, Outputs: x.outputs, Out: x.e.o.Out})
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
	}
	*a = row
	x.outputs[a.Name] = output
	return nil
}

// failed ends the run as failed with err, which it returns as it was. A
// best-effort activity's failure is instead a warning, and the activity
// counts as done. A local activity that failed stays pending: nothing of
// it was committed.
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
		row.State, row.FinishedAt = activity.Failed, now
	}
	if stop := x.end(Failed, err, &row); stop != nil {
		return stop
	}
	return err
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

// park parks the run with reason, keeping its lock, and returns the
// *ParkedError Execute fills in.
func (x *execution) park(reason string) error {
	now := x.e.o.Now()
	if stop := x.write(func(tx *sql.Tx) (bool, error) { return park(tx, x.run.ID, x.run.Epoch, reason, now) }); stop != nil {
		return stop
	}
	x.run.State, x.run.Reason = Parked, reason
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
	return tx.Commit()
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
