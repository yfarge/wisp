package run

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"sync"

	"wisp/lib/common/errs"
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

// RequestCancel marks a run to be cancelled; its owner sees it between
// activities. Past the pivot, it is ignored. An ended run is a conflict.
func (e *Engine) RequestCancel(_ context.Context, id ID) error {
	r, err := Get(e.st.DB, id)
	if err != nil {
		return err
	}
	if ended(r) {
		return endedError(r)
	}
	ok, err := requestCancel(e.st.DB, id)
	if err != nil {
		return err
	}
	if !ok {
		r, _ = Get(e.st.DB, id)
		return endedError(r)
	}
	return nil
}

// CancelParked undoes a parked run that hasn't passed its pivot: a
// conflict past it. An interrupted run (no live owner) is cancelled the
// same way. It returns nil when the run is undone, and says so when it
// undid something; a *ParkedError when an undo parks it again.
func (e *Engine) CancelParked(ctx context.Context, id ID) (Run, error) {
	r, err := e.claim(id, func(r Run) error {
		if passedPivot(r) {
			return errs.New(errs.Conflict, "run %[1]s is past the point of no return: wisp workflow resume %[1]s finishes it, "+
				"or wisp workflow cancel --abandon %[1]s leaves it as it is", r.DisplayID)
		}
		return nil
	})
	if err != nil {
		return r, err
	}
	x := e.newExecution(ctx, r, nil)
	err = x.undo(true, nil, nil)
	if errors.Is(err, ErrCancelled) {
		if x.undid {
			x.printf("undid the %s of %s (run %s)", r.Workflow, r.Task, r.DisplayID)
		}
		err = nil
	}
	return x.result(err)
}

// Abandon ends a parked run as failed without undoing, and frees its lock.
// An interrupted run (no live owner) is abandoned the same way.
func (e *Engine) Abandon(ctx context.Context, id ID) (Run, error) {
	r, err := e.claim(id, nil)
	if err != nil {
		return r, err
	}
	x := e.newExecution(ctx, r, nil)
	return x.result(x.end(Failed, errors.New("abandoned"), nil))
}

// ended reports whether r is in an end state.
func ended(r Run) bool {
	return r.State == Completed || r.State == Cancelled || r.State == Failed
}

func endedError(r Run) error {
	return errs.New(errs.Conflict, "run %s has already ended: %s", r.DisplayID, r.State)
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
	x.current = current{seq: a.Seq, name: a.Name} // f rewrites *a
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
		case x.beforePivot(a.seq):
			x.cancel = true
			x.printf("cancelling: finishing %s, then undoing", a.name)
		default:
			x.printf("past the point of no return; finishing")
		}
	case Park:
		if x.stop {
			return
		}
		x.stop = true
		id := x.run.DisplayID
		if x.beforePivot(a.seq) {
			x.printf("stopping after %s; wisp workflow resume %s goes on, wisp workflow cancel %s undoes it", a.name, id, id)
		} else {
			x.printf("stopping after %s; wisp workflow resume %s goes on", a.name, id)
		}
	case Release:
		x.release = true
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

// cancelled reports whether the run is to be cancelled before the
// activity at next starts: a Cancel while an activity before the pivot
// ran, or another process's RequestCancel while the pivot hasn't started.
func (x *execution) cancelled(next int) (bool, error) {
	if x.cancel {
		return true, nil
	}
	if x.run.Pivot != 0 && next > x.run.Pivot {
		return false, nil
	}
	return cancelRequested(x.e.st.DB, x.run.ID)
}

// current is the activity being run or undone, for the lines a signal
// prints.
type current struct {
	seq  int
	name string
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
