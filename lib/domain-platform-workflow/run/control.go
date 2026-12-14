package run

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"sync"

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-platform-workflow/activity"
)

// Signal is what the process executing a run asks of it. The engine says
// at once what it will do, and does it after the current activity.
type Signal int

const (
	Cancel  Signal = iota + 1 // the first Ctrl-C
	Park                      // the second
	Release                   // SIGHUP, SIGTERM
)

// ErrCancelled is in the chain of the error a cancelled run returns, whose
// text is "cancelled: <workflow> of <task> undone".
var ErrCancelled error = errs.New(errs.Internal, "cancelled")

// cancelledError is a cancelled run's error.
type cancelledError struct{ workflow, task string }

func (e *cancelledError) Error() string {
	return fmt.Sprintf("cancelled: %s of %s undone", e.workflow, e.task)
}

func (e *cancelledError) Unwrap() error { return ErrCancelled }

// ErrReleased is Execute's error when a hang-up or a shutdown stopped it:
// the run is left running with no owner, and the next process that needs
// it finishes it.
var ErrReleased error = errs.New(errs.Internal, "stopped by a hang-up or shutdown; the next command finishes the run")

// RequestCancel marks a running run to be cancelled; its owner sees it
// between activities, and ignores it once the pivot has started. Any
// other run is a conflict: a parked one is cancelled with CancelParked
// (so a cancel that races a park isn't lost), an undoing one is being
// undone already, and one past its pivot or ended can't be cancelled.
func (e *Engine) RequestCancel(_ context.Context, id ID) error {
	r, err := Get(e.st.DB, id)
	if err != nil {
		return err
	}
	if err := cancelConflict(r); err != nil {
		return err
	}
	ok, err := requestCancel(e.st.DB, id)
	if err != nil || ok {
		return err
	}
	// It changed since the read.
	if r, err = Get(e.st.DB, id); err != nil {
		return err
	}
	if err := cancelConflict(r); err != nil {
		return err
	}
	return errs.New(errs.Conflict, "run %s changed while wisp asked it to cancel; try again", r.DisplayID)
}

// cancelConflict is why RequestCancel can't ask r to cancel, or nil when
// it can: r is running and hasn't passed its pivot.
func cancelConflict(r Run) error {
	switch {
	case ended(r):
		return endedError(r)
	case r.State == Parked:
		return errs.New(errs.Conflict, "run %[1]s is parked: wisp workflow cancel %[1]s cancels it", r.DisplayID)
	case r.State == Undoing:
		return errs.New(errs.Conflict, "run %s is being undone already", r.DisplayID)
	case passedPivot(r):
		return pastPivotError(r)
	}
	return nil
}

// pastPivotError is the conflict of a cancel past the pivot.
func pastPivotError(r Run) error {
	return errs.New(errs.Conflict, "run %[1]s is past the point of no return: wisp workflow resume %[1]s finishes it, "+
		"or wisp workflow cancel --abandon %[1]s leaves it as it is", r.DisplayID)
}

// CancelParked undoes a parked run that hasn't passed its pivot: a
// conflict past it. An interrupted run (no live owner) is cancelled the
// same way. A run that was being undone (undoing, or parked while
// undoing) finishes that undo, and ends as it would have: failed with its
// stored error after a failure. It returns nil when the run is undone,
// and says so when it undid something; a *ParkedError when an undo parks
// it again.
func (e *Engine) CancelParked(ctx context.Context, id ID) (Run, error) {
	r, err := e.claim(id, func(r Run) error {
		if passedPivot(r) {
			return pastPivotError(r)
		}
		return nil
	})
	if err != nil {
		return r, err
	}
	x := e.newExecution(ctx, r, nil)
	if r.State == Undoing {
		err = x.undoRest()
	} else {
		err = x.undo(true, nil, nil)
	}
	got, err := x.result(err)
	switch {
	case errors.Is(err, ErrLostClaim):
	case got.State == Cancelled:
		if x.undid {
			x.printf("undid the %s of %s (run %s)", r.Workflow, r.Task, r.DisplayID)
		}
		err = nil
	case got.State == Failed:
		err = nil // a failure's undo, finished: undoRest said so
	}
	return got, err
}

// Abandon ends a parked run past its pivot, or one parked in its undo
// (Run.Undo), as failed without undoing, and frees its lock: it deletes
// nothing, and leaves every activity as it is. An interrupted run (no live
// owner) past its pivot is abandoned the same way. It is the user's alone
// (workflow/abandon), checked as the caller in ctx. Any other run before
// its pivot is a conflict, since cancel undoes it; an undo that parks
// because it can't tell what an activity left is the way out it gives.
func (e *Engine) Abandon(ctx context.Context, id ID) (Run, error) {
	r, err := e.claim(id, func(r Run) error {
		if err := check.Check(ctx, "workflow", "abandon", check.Facts{RunTask: RunTask(r)}); err != nil {
			return err
		}
		if !passedPivot(r) && (r.State != Parked || !r.Undo) {
			return errs.New(errs.Conflict, "run %[1]s hasn't passed its point of no return and isn't parked in its undo: "+
				"wisp workflow cancel %[1]s undoes it", r.DisplayID)
		}
		return nil
	})
	if err != nil {
		return r, err
	}
	x := e.newExecution(ctx, r, nil)
	return x.result(x.end(Failed, errors.New("abandoned"), nil))
}

// EndErr is the error Execute returned for r, as it now reads, for one
// that didn't see it end (wispd's watch of a run it didn't execute): nil
// for a completed run, or one still running or undoing; ErrCancelled's
// for a cancelled one; the stored error for a failed one, as an internal
// error, its code not being stored; and a *ParkedError for a parked one.
func EndErr(r Run) error {
	switch r.State {
	case Cancelled:
		return &cancelledError{workflow: r.Workflow, task: r.Task}
	case Failed:
		return errs.New(errs.Internal, "%s", r.Error)
	case Parked:
		return &ParkedError{Run: r}
	}
	return nil
}

// ended reports whether r is in an end state.
func ended(r Run) bool {
	return r.State == Completed || r.State == Cancelled || r.State == Failed
}

func endedError(r Run) error {
	return errs.New(errs.Conflict, "run %s has ended (%s)", r.DisplayID, r.State)
}

// Claimable is nil when this process could claim r now; else the
// conflict: r has ended, or a live process runs it. An owner alive can't
// check counts as live.
func (e *Engine) Claimable(r Run) error {
	if ended(r) {
		return endedError(r)
	}
	return e.ownerStopped(r)
}

// ReleaseOwn leaves the run id with no owner, in its state, as a Release
// does, when this process owns it and it hasn't ended. It is for a
// process whose Execute stopped on an error of its own, such as a failed
// write, with the run still its own: the run then reads as interrupted,
// so the next start that meets it, or a resume, finishes it. It reports
// whether it released the run. A run another process owns, one with no
// owner, and one that has ended stay as they are.
func (e *Engine) ReleaseOwn(id ID) (bool, error) {
	if err := e.hasSelf(); err != nil {
		return false, err
	}
	r, err := Get(e.st.DB, id)
	if err != nil {
		return false, err
	}
	if ended(r) || r.Owner != e.o.Self {
		return false, nil
	}
	tx, err := e.st.DB.Begin()
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	// The epoch read: a process that claimed the run since leaves it be.
	ok, err := release(tx, id, r.Epoch, e.o.Now())
	if err != nil || !ok {
		return false, err
	}
	return true, tx.Commit()
}

// RunTask is the task id of the agent that started r, as the policy's
// facts take it (check.Facts.RunTask): "" when the user did.
func RunTask(r Run) string {
	if r.Caller.Kind != actor.Agent {
		return ""
	}
	return r.Caller.TaskID
}

// passedPivot reports whether r may have passed its pivot: an activity at
// or after it is done, skipped or started (it may have happened). A
// failed pivot hasn't passed it.
func passedPivot(r Run) bool {
	if r.Pivot == 0 {
		return false
	}
	for _, a := range r.Activities {
		if a.Seq >= r.Pivot && (a.State == activity.Done || a.State == activity.Skipped || a.State == activity.Started) {
			return true
		}
	}
	return false
}

// beforePivot reports whether the activity at seq comes before the run's
// pivot, so a cancel while it runs undoes the run. A run with no pivot is
// always before it.
func (x *execution) beforePivot(seq int) bool {
	return x.run.Pivot == 0 || seq < x.run.Pivot
}

// pastPivot reports whether the activity at seq comes after the pivot:
// its failure parks the run, and it runs under a time limit.
func (x *execution) pastPivot(seq int) bool {
	return x.run.Pivot != 0 && seq > x.run.Pivot
}

// watch runs f, an activity's step or undo, while it handles the signals
// that arrive. f runs on another goroutine; this one handles each signal
// as it comes, and returns once f has, so every signal received before f
// returned has been handled.
func (x *execution) watch(a *activity.Row, f func()) {
	// f rewrites *a and the run's activities, so what handle reads of them
	// is taken now, before f starts.
	x.current = current{seq: a.Seq, name: a.Name, passed: passedPivot(x.run)}
	if x.sig == nil {
		f()
		return
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		f()
	}()
	sig := x.sig
	for {
		select {
		case s, ok := <-sig:
			if !ok {
				sig, x.sig = nil, nil
				continue
			}
			x.handle(s)
		case <-done:
			return
		}
	}
}

// handle says what the engine will do about s, and marks it to be done
// after the current activity.
func (x *execution) handle(s Signal) {
	a := x.current
	switch s {
	case Cancel:
		switch {
		case x.undoing || x.cancel:
		case x.beforePivot(a.seq) && !a.passed:
			x.cancel = true
			if a.name == "" { // before the first activity this process ran
				x.printf("cancelling: undoing")
			} else {
				x.printf("cancelling: finishing %s, then undoing", a.name)
			}
		default:
			x.printf("past the point of no return; finishing")
		}
	case Park:
		if x.stop {
			return
		}
		x.stop = true
		id := x.run.DisplayID
		switch {
		case x.undoing && a.name == "": // a resumed or cancelled undo, before its first
			x.printf("stopping; wisp workflow resume %s finishes the undo", id)
		case a.name == "": // before the first activity this process ran
			x.printf("stopping; wisp workflow resume %s goes on", id)
		case x.undoing:
			x.printf("stopping after undoing %s; wisp workflow resume %s finishes the undo", a.name, id)
		case x.beforePivot(a.seq) && !a.passed:
			x.printf("stopping after %s; wisp workflow resume %s goes on, wisp workflow cancel %s undoes it", a.name, id, id)
		default:
			x.printf("stopping after %s; wisp workflow resume %s goes on", a.name, id)
		}
	case Release:
		x.release = true
	}
}

// drain handles each signal already sent, without waiting for more. No
// activity runs meanwhile, so it reads the run as it is now.
func (x *execution) drain() {
	x.current.passed = passedPivot(x.run)
	for x.sig != nil {
		select {
		case s, ok := <-x.sig:
			if !ok {
				x.sig = nil
				return
			}
			x.handle(s)
		default:
			return
		}
	}
}

// interrupt is what a Park or Release asked for, between activities: the
// run parked or released, or nil to go on.
func (x *execution) interrupt() error {
	switch {
	case x.release:
		now := x.e.o.Now()
		if stop := x.write(func(tx *sql.Tx) (bool, error) { return release(tx, x.run.ID, x.run.Epoch, now) }); stop != nil {
			return stop
		}
		return ErrReleased
	case x.stop:
		return x.park("stopped by Ctrl-C")
	}
	return nil
}

// cancelled reports whether the run is to be cancelled now: a Cancel
// while an activity before the pivot ran, or another process's
// RequestCancel, stored. Neither counts once the run may have passed its
// pivot (passedPivot: a started pivot counts), even when the request was
// stored before the pivot started.
func (x *execution) cancelled() (bool, error) {
	if passedPivot(x.run) {
		return false, nil
	}
	if x.cancel {
		return true, nil
	}
	return cancelRequested(x.e.st.DB, x.run.ID)
}

// current is the activity being run or undone, for the lines a signal
// prints; passed is passedPivot of the run as it was when it began.
type current struct {
	seq    int
	name   string
	passed bool
}

// syncWriter is a writer several goroutines share: an activity's and the
// one handling signals.
type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}
