package run

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"wisp/lib/common/errs"
	"wisp/lib/common/probe"
	"wisp/lib/domain-platform-workflow/activity"
)

// undo puts the run into undoing, then undoes its activities. cancelled
// says the run ends cancelled; else it ends failed with cause, the
// failed activity's error, whose row (if any) is written with the change
// of state. A run that may have passed its pivot, with that row, is never
// undone: it parks, undoing nothing.
func (x *execution) undo(cancelled bool, cause error, row *activity.Row) error {
	now := x.e.o.Now()
	after := x.run
	if row != nil {
		after.Activities = slices.Clone(x.run.Activities)
		after.Activities[row.Seq-1] = *row
	}
	if passedPivot(after) {
		const reason = "won't undo: the run is past its point of no return"
		seq := nextSeq(after.Activities, false)
		stop := x.write(func(tx *sql.Tx) (bool, error) {
			if row != nil {
				if ok, err := setActivity(tx, x.run.ID, x.run.Epoch, now, *row); err != nil || !ok {
					return ok, err
				}
			}
			return park(tx, x.run.ID, x.run.Epoch, reason, seq, now)
		})
		if stop != nil {
			return stop
		}
		x.run.Activities = after.Activities
		x.run.State, x.run.Reason, x.run.ParkedSeq = Parked, reason, seq
		return &ParkedError{Run: x.run}
	}
	errText := ""
	if cause != nil {
		errText = cause.Error()
	}
	stop := x.write(func(tx *sql.Tx) (bool, error) {
		if row != nil {
			if ok, err := setActivity(tx, x.run.ID, x.run.Epoch, now, *row); err != nil || !ok {
				return ok, err
			}
		}
		return startUndo(tx, x.run.ID, x.run.Epoch, cancelled, errText, now)
	})
	if stop != nil {
		return stop
	}
	if row != nil {
		x.run.Activities[row.Seq-1] = *row
	}
	x.run.State, x.run.Undo, x.run.Cancel, x.run.Error = Undoing, true, cancelled, errText
	x.cause = cause
	return x.undoRest()
}

// undoRest undoes, in reverse, each activity that is done or was cut
// short, then ends the run: cancelled, or failed with its error. Each
// undo runs as the run's caller and checks before it destroys anything:
// a conflict means it would lose work, and parks the run. A started
// checked activity is probed first, and undone only if it happened. So is
// a checked one that failed, whose Do may have done its work, or part of
// it; one whose probe says it didn't stays failed. A probe that can't
// tell, or fails, parks the run. An
// activity with no Undo has nothing to undo, nor has a best-effort one
// that failed: each stays as it is.
func (x *execution) undoRest() error {
	x.undoing = true
	w, ok := x.e.reg.Get(x.run.Workflow, x.run.Version)
	if !ok {
		return x.park(fmt.Sprintf("this build has no %s v%d", x.run.Workflow, x.run.Version))
	}
	for _, a := range x.run.Activities {
		if a.State == activity.Done || a.State == activity.Skipped || failedChecked(a) {
			x.outputs[a.Name] = a.Output
		}
	}
	for i := len(x.run.Activities) - 1; i >= 0; i-- {
		a := &x.run.Activities[i]
		if a.State != activity.Done && a.State != activity.Started && !failedChecked(*a) {
			continue
		}
		d, ok := w.def(a.Name)
		if !ok {
			return x.park(fmt.Sprintf("this build's %s v%d has no activity %s", w.Name, w.Version, a.Name))
		}
		// A best-effort activity that failed did nothing to undo.
		if d.Undo == nil || (d.BestEffort && a.State == activity.Done && a.Error != "") {
			continue
		}
		x.drain()
		if stop := x.interrupt(); stop != nil {
			return stop
		}
		var stop error
		x.watch(a, func() { stop = x.undoOne(a, d) })
		if stop != nil {
			return stop
		}
	}
	if x.run.Cancel {
		if stop := x.end(Cancelled, nil, nil); stop != nil {
			return stop
		}
		return &cancelledError{workflow: x.run.Workflow, task: x.run.Task}
	}
	cause := x.cause
	if cause == nil {
		cause = errors.New(x.run.Error)
	}
	if stop := x.end(Failed, cause, nil); stop != nil {
		return stop
	}
	if x.undid {
		x.printf("undid the %s of %s (run %s)", x.run.Workflow, x.run.Task, x.run.DisplayID)
	}
	return cause
}

// cantTell is the reason an undo parks when a's probe can't tell whether
// it happened: what the probe found (its error), the error a failed a
// stored, and the two ways out: clear what it found and cancel again,
// which finishes the undo, or abandon the run, leaving things as they are.
func (x *execution) cantTell(a *activity.Row, err error) string {
	found := "its probe can't say"
	if err != nil {
		found = err.Error()
	}
	if a.State == activity.Failed && a.Error != "" {
		found += " (it failed: " + a.Error + ")"
	}
	return fmt.Sprintf("couldn't tell whether %s happened: %s", a.Name, found) + x.waysOut()
}

// failedChecked reports whether a is a checked activity that failed: its
// Do may have done its work, so the undo probes it.
func failedChecked(a activity.Row) bool {
	return a.State == activity.Failed && a.Kind == activity.Checked
}

// undoOne undoes one activity and marks it undone; an error is the
// engine's own, or the *ParkedError of a run it parked. A started or
// failed checked activity is probed first: it is undone when it happened.
// When it didn't, a started one is marked undone and a failed one stays
// failed. When the probe can't tell, or fails, the run parks there
// (cantTell).
func (x *execution) undoOne(a *activity.Row, d activity.Def) error {
	if (a.State == activity.Started && d.Kind == activity.Checked) || failedChecked(*a) {
		outcome, err := x.probe(a, d)
		switch {
		case err == nil && outcome == probe.NotHappened && a.State == activity.Failed:
			return nil
		case err == nil && outcome == probe.NotHappened:
			return x.undone(a, nil)
		case err != nil || outcome != probe.Happened:
			return x.parkAt(a.Seq, x.cantTell(a, err))
		}
	}
	ctx, err := x.callerCtx()
	if err != nil {
		return x.parkAt(a.Seq, fmt.Sprintf("couldn't undo %s: %v", a.Name, err))
	}
	c := x.call(a)
	if d.Kind != activity.Local || d.UndoFirst != nil {
		// The run may have been taken since the last write (the probe
		// above writes nothing): check the epoch before undoing anything.
		now := x.e.o.Now()
		if stop := x.write(func(tx *sql.Tx) (bool, error) { return Checkpoint(tx, x.run.ID, x.run.Epoch, now) }); stop != nil {
			return stop
		}
	}
	if d.UndoFirst != nil {
		if err := d.UndoFirst(ctx, c); err != nil {
			return x.undoFailed(a, err)
		}
	}
	if d.Kind != activity.Local {
		if err := d.Undo(ctx, c); err != nil {
			return x.undoFailed(a, err)
		}
		x.undid = true
		return x.undone(a, nil)
	}

	tx, err := x.e.st.DB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	ok, err := Checkpoint(tx, x.run.ID, x.run.Epoch, x.e.o.Now())
	if err != nil {
		return err
	}
	if !ok {
		return ErrLostClaim
	}
	c.Tx = tx
	if err := d.Undo(ctx, c); err != nil {
		_ = tx.Rollback()
		return x.undoFailed(a, err)
	}
	x.undid = true
	return x.undone(a, tx)
}

// ReasonError is an undo's failure that is the park's whole reason, as
// the workflow wrote it, its own way out included: the run parks with it
// as it is.
type ReasonError struct{ Reason string }

func (e *ReasonError) Error() string { return e.Reason }

// undoFailed parks the run at a: a conflict means the undo would lose
// work. Its reason names the two ways out, as cantTell's does, unless the
// undo wrote its own (*ReasonError).
func (x *execution) undoFailed(a *activity.Row, err error) error {
	if re, ok := errors.AsType[*ReasonError](err); ok {
		return x.parkAt(a.Seq, re.Reason)
	}
	what := fmt.Sprintf("couldn't undo %s: %v", a.Name, err)
	if errs.CodeOf(err) == errs.Conflict {
		what = fmt.Sprintf("undoing %s would lose work: %v", a.Name, err)
	}
	return x.parkAt(a.Seq, what+x.waysOut())
}

// waysOut ends the reason of a park during the undo: clear what it found
// and cancel again, which finishes the undo, or abandon the run, leaving
// things as they are.
func (x *execution) waysOut() string {
	return fmt.Sprintf("; clear it and run wisp workflow cancel %[1]s, "+
		"or wisp workflow cancel --abandon %[1]s to leave things as they are", x.run.DisplayID)
}

// undone marks a undone. tx is a local undo's open transaction, which it
// commits; nil writes in a transaction of its own.
func (x *execution) undone(a *activity.Row, tx *sql.Tx) error {
	row := *a
	row.State, row.FinishedAt = activity.Undone, x.e.o.Now()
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
	return nil
}
