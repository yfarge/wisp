package run

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/probe"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-platform-workflow/activity"
)

// asUser is a context with the user in it.
var asUser = actor.With(context.Background(), user)

// At is the activity a run is at: running, its first that isn't done;
// undoing, the last done or started one, which it undoes next; parked,
// where it parked; ended, none.
func TestAt(t *testing.T) {
	row := func(seq int, name string, s activity.State) activity.Row {
		return activity.Row{Seq: seq, Name: name, State: s}
	}
	for _, c := range []struct {
		name      string
		state     State
		parkedSeq int
		acts      []activity.Row
		want      string
	}{
		{"running, at its start", Running, 0,
			[]activity.Row{row(1, "a", activity.Pending), row(2, "b", activity.Pending)}, "a"},
		{"running, b started", Running, 0,
			[]activity.Row{row(1, "a", activity.Done), row(2, "b", activity.Started), row(3, "c", activity.Pending)}, "b"},
		{"running, a skipped", Running, 0,
			[]activity.Row{row(1, "a", activity.Skipped), row(2, "b", activity.Pending)}, "b"},
		{"undoing, b undone", Undoing, 0,
			[]activity.Row{row(1, "a", activity.Done), row(2, "b", activity.Undone), row(3, "c", activity.Pending)}, "a"},
		{"undoing, b failed", Undoing, 0,
			[]activity.Row{row(1, "a", activity.Done), row(2, "b", activity.Failed), row(3, "c", activity.Pending)}, "a"},
		{"undoing, b started", Undoing, 0,
			[]activity.Row{row(1, "a", activity.Done), row(2, "b", activity.Started), row(3, "c", activity.Pending)}, "b"},
		{"parked where it says", Parked, 1,
			[]activity.Row{row(1, "a", activity.Done), row(2, "b", activity.Done), row(3, "c", activity.Pending)}, "a"},
		{"parked, saying nothing", Parked, 0,
			[]activity.Row{row(1, "a", activity.Done), row(2, "b", activity.Failed), row(3, "c", activity.Pending)}, "b"},
		{"no activities", Running, 0, nil, "its start"},
		{"ended", Completed, 0, []activity.Row{row(1, "a", activity.Done)}, ""},
	} {
		r := Run{State: c.state, ParkedSeq: c.parkedSeq, Activities: c.acts}
		if got := r.At(); got != c.want {
			t.Errorf("%s: At = %q, want %q", c.name, got, c.want)
		}
	}
}

// An undo that parks stores where: read back later, the run says the
// activity whose undo parked it, not the first that isn't done.
func TestAParkedUndoSaysWhereItParked(t *testing.T) {
	for _, c := range []struct {
		name   string
		failAt string // the activity whose undo finds a change
		want   []activity.State
	}{
		// [done a, undone b, pending c]: c is the first that isn't done.
		{"after undoing b", "a", []activity.State{activity.Done, activity.Undone, activity.Pending}},
		// Nothing undone yet: b, the last done.
		{"at its first undo", "b", []activity.State{activity.Done, activity.Done, activity.Pending}},
	} {
		t.Run(c.name, func(t *testing.T) {
			tp := &tape{}
			defs := map[string]activity.Def{
				"a": tp.undoable("a"), "b": tp.undoable("b"),
				"c": {Kind: activity.Local, Do: func(context.Context, activity.Call) (any, error) { return nil, errs.New(errs.Conflict, "c failed") }},
			}
			d := defs[c.failAt]
			d.Undo = func(context.Context, activity.Call) error { return errs.New(errs.Conflict, "it has changes") }
			defs[c.failAt] = d
			r := newRig(t, Workflow{Name: "test", Version: 1, Activities: defs})
			run := r.start("test", steps("a", "b", "c"))
			if _, err := r.execute(run.ID); errs.CodeOf(err) != errs.Parked {
				t.Fatalf("Execute = %v, want parked", err)
			}

			got := r.get(run.ID)
			if fmt.Sprint(states(got)) != fmt.Sprint(c.want) {
				t.Fatalf("activities = %v, want %v", states(got), c.want)
			}
			if got.At() != c.failAt {
				t.Errorf("At = %q, want %q", got.At(), c.failAt)
			}
			reason := fmt.Sprintf("undoing %s would lose work: it has changes; clear it and run wisp workflow cancel %[2]s, "+
				"or wisp workflow cancel --abandon %[2]s to leave things as they are", c.failAt, run.DisplayID)
			want := fmt.Sprintf("T: test parked at %s: %s; wisp workflow show %s", c.failAt, reason, run.DisplayID)
			if text := (&ParkedError{Run: got}).Error(); text != want {
				t.Errorf("read back, the parked text is %q\nwant %q", text, want)
			}
		})
	}
}

// Claiming a parked run forgets where it parked: it is at its first
// activity that isn't done again.
func TestClaimingAParkedRunForgetsWhereItParked(t *testing.T) {
	tp := &tape{}
	r, run := parkedPastThePivot(t, tp)
	if run.ParkedSeq != 3 {
		t.Fatalf("parked at seq %d, want 3 (b)", run.ParkedSeq)
	}
	if _, err := r.engine().claim(run.ID, nil); err != nil {
		t.Fatal(err)
	}
	if got := r.get(run.ID); got.ParkedSeq != 0 || got.Reason != "" {
		t.Errorf("claimed, it says it parked at seq %d (%q), want none", got.ParkedSeq, got.Reason)
	}
}

// RequestCancel asks only a running run before its pivot. A parked one is
// cancelled with CancelParked, so a cancel that races a park isn't lost;
// the rest can't be cancelled.
func TestRequestCancelOnlyAsksARunningRun(t *testing.T) {
	tp := &tape{}
	r, run := parkedPastThePivot(t, tp)
	id := run.DisplayID
	pastPivot := fmt.Sprintf("run %[1]s is past the point of no return: wisp workflow resume %[1]s finishes it, "+
		"or wisp workflow cancel --abandon %[1]s leaves it as it is", id)
	for _, c := range []struct {
		name, set string
		want      string
	}{
		{"parked", "state = 'parked'", fmt.Sprintf("run %[1]s is parked: wisp workflow cancel %[1]s cancels it", id)},
		{"undoing", "state = 'undoing'", fmt.Sprintf("run %s is being undone already", id)},
		{"running past its pivot", "state = 'running'", pastPivot},
		{"ended", "state = 'completed', ended_at = updated_at", fmt.Sprintf("run %s has ended (completed)", id)},
	} {
		r.sql("UPDATE workflow_run SET "+c.set+" WHERE id = ?", string(run.ID))
		err := r.engine().RequestCancel(asUser, run.ID)
		if errs.CodeOf(err) != errs.Conflict || err.Error() != c.want {
			t.Errorf("%s: RequestCancel = %v, want the conflict %q", c.name, err, c.want)
		}
		if r.get(run.ID).Cancel {
			t.Errorf("%s: the run is marked to cancel", c.name)
		}
	}
}

// Abandon is the user's, and only for a run past its pivot: before it,
// cancel undoes the run.
func TestAbandonIsTheUsersOnlyPastThePivot(t *testing.T) {
	tp := &tape{}
	r, run := parkedPastThePivot(t, tp)
	agent := actor.Actor{Kind: actor.Agent, Task: "T", TaskID: key}
	for _, c := range []struct {
		name string
		ctx  context.Context
		want error
	}{
		{"no caller", context.Background(), check.ErrNoCaller},
		{"an agent", actor.With(context.Background(), agent), nil},
	} {
		_, err := r.engine().Abandon(c.ctx, run.ID)
		var refusal *check.Refusal
		switch {
		case c.want != nil && !errors.Is(err, c.want):
			t.Errorf("%s: Abandon = %v, want %v", c.name, err, c.want)
		case c.want == nil && !errors.As(err, &refusal):
			t.Errorf("%s: Abandon = %v, want a refusal", c.name, err)
		}
		if got := r.get(run.ID); got.State != Parked {
			t.Errorf("%s: the run is %s, want it parked still", c.name, got.State)
		}
	}

	r = newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{
		"a": tp.undoable("a"), "p": tp.undoable("p"),
	}})
	plan := steps("a", "p")
	plan.Pivot = "p"
	run = r.start("test", plan)
	r.sql("UPDATE workflow_activity SET state = 'done' WHERE run_id = ? AND seq = 1", string(run.ID))
	r.sql("UPDATE workflow_run SET state = 'parked', reason = 'stopped' WHERE id = ?", string(run.ID))
	_, err := r.engine().Abandon(asUser, run.ID)
	want := fmt.Sprintf("run %[1]s hasn't passed its point of no return and isn't parked in its undo: "+
		"wisp workflow cancel %[1]s undoes it", run.DisplayID)
	if errs.CodeOf(err) != errs.Conflict || err.Error() != want {
		t.Errorf("Abandon(before its pivot) = %v, want the conflict %q", err, want)
	}
	if got := r.get(run.ID); got.State != Parked {
		t.Errorf("the run is %s, want it parked still", got.State)
	}
}

// Claimable says whether this process could claim a run now: not an
// ended one, nor one a live process runs.
func TestClaimable(t *testing.T) {
	r := newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{"a": checked(nil)}})
	run := r.start("test", steps("a"))
	if err := r.engine().Claimable(r.get(run.ID)); err != nil {
		t.Errorf("Claimable(an unowned run) = %v", err)
	}
	r.sql("UPDATE workflow_run SET owner_pid = ?, owner_started = ? WHERE id = ?", self.PID, self.Started, string(run.ID))
	r.o.Self = other
	want := fmt.Sprintf("run %s is being run by pid %d", run.DisplayID, self.PID)
	if err := r.engine().Claimable(r.get(run.ID)); errs.CodeOf(err) != errs.Conflict || err.Error() != want {
		t.Errorf("Claimable(a live process's run) = %v, want %q", err, want)
	}
	r.sql("UPDATE workflow_run SET state = 'failed', ended_at = updated_at WHERE id = ?", string(run.ID))
	want = fmt.Sprintf("run %s has ended (failed)", run.DisplayID)
	if err := r.engine().Claimable(r.get(run.ID)); errs.CodeOf(err) != errs.Conflict || err.Error() != want {
		t.Errorf("Claimable(an ended run) = %v, want %q", err, want)
	}
}

// A run parked in its undo, as when a probe can't tell whether an
// activity happened, may be abandoned before its pivot: by you, not an
// agent. Abandon undoes nothing more and deletes nothing: the run ends
// failed, abandoned, its activities as they were, its lock free.
func TestAbandonEndsARunParkedInItsUndo(t *testing.T) {
	tp := &tape{}
	b := tp.undoable("b")
	b.Probe = func(context.Context, activity.Call) (probe.Outcome, error) {
		return probe.Unknown, errors.New("/x is odd")
	}
	r := newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{"a": tp.undoable("a"), "b": b}})
	run := r.start("test", steps("a", "b"))
	r.sql("UPDATE workflow_activity SET state = 'done', attempts = 1 WHERE run_id = ? AND seq = 1", string(run.ID))
	r.crashed(run, 2)
	if got, err := r.engine().CancelParked(asUser, run.ID); got.State != Parked || !got.Undo {
		t.Fatalf("CancelParked = %v, state %s, undo %v; want parked in its undo", err, got.State, got.Undo)
	}
	tp.did = nil

	agent := actor.With(context.Background(), actor.Actor{Kind: actor.Agent, Task: "T", TaskID: key})
	var refusal *check.Refusal
	if _, err := r.engine().Abandon(agent, run.ID); !errors.As(err, &refusal) {
		t.Errorf("Abandon as an agent = %v, want a refusal", err)
	}
	if got := r.get(run.ID); got.State != Parked {
		t.Fatalf("after the agent's Abandon the run is %s, want parked still", got.State)
	}

	got, err := r.engine().Abandon(asUser, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != Failed || got.Error != "abandoned" || r.lockHeld(run.ID) || len(tp.did) != 0 {
		t.Errorf("run %s (%q), lock held %v, did %q; want failed, abandoned, the lock free, nothing undone",
			got.State, got.Error, r.lockHeld(run.ID), tp.did)
	}
	if want := []activity.State{activity.Done, activity.Started}; !reflect.DeepEqual(states(got), want) {
		t.Errorf("activities = %v, want %v, as they were", states(got), want)
	}
}

// ReleaseOwn leaves a run this process owns, and executes no more, with
// no owner, so it reads as interrupted; a run another process owns, one
// with no owner, and one that has ended stay as they are.
func TestReleaseOwnLeavesOnlyThisProcesssUnendedRunUnowned(t *testing.T) {
	tp := &tape{}
	r := newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{"a": tp.undoable("a")}})
	mine := r.start("test", steps("a"))
	ok, err := r.engine().ReleaseOwn(mine.ID)
	if err != nil || !ok {
		t.Fatalf("ReleaseOwn = %v, %v; want it released", ok, err)
	}
	if got := r.get(mine.ID); got.State != Running || got.Owner != (Owner{}) || !Interrupted(got, r.o.Alive) || !r.lockHeld(mine.ID) {
		t.Errorf("run = %s, owner %+v; want running, unowned, interrupted, the lock held", got.State, got.Owner)
	}
	if ok, err := r.engine().ReleaseOwn(mine.ID); err != nil || ok {
		t.Errorf("ReleaseOwn of a run with no owner = %v, %v; want nothing done", ok, err)
	}

	r.sql("UPDATE workflow_run SET owner_pid = ?, owner_started = ? WHERE id = ?", other.PID, other.Started, string(mine.ID))
	if ok, err := r.engine().ReleaseOwn(mine.ID); err != nil || ok || r.get(mine.ID).Owner != other {
		t.Errorf("ReleaseOwn of another's run = %v, %v, owner %+v; want it left as it is", ok, err, r.get(mine.ID).Owner)
	}

	r.sql("UPDATE workflow_run SET owner_pid = ?, owner_started = ? WHERE id = ?", self.PID, self.Started, string(mine.ID))
	if _, err := r.execute(mine.ID); err != nil {
		t.Fatal(err)
	}
	if ok, err := r.engine().ReleaseOwn(mine.ID); err != nil || ok || r.get(mine.ID).State != Completed {
		t.Errorf("ReleaseOwn of an ended run = %v, %v; want it left as it is", ok, err)
	}
}
