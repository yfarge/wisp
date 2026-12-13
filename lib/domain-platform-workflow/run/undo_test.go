package run

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/probe"
	"wisp/lib/domain-platform-events/log"
	"wisp/lib/domain-platform-workflow/activity"
)

// tape records what a test workflow's activities did, in order.
type tape struct{ did []string }

func (t *tape) add(s string) { t.did = append(t.did, s) }

// undoable is a checked activity that records its Do and its Undo; Undo
// also checks it runs as a caller.
func (t *tape) undoable(name string) activity.Def {
	return activity.Def{Kind: activity.Checked,
		Do: func(context.Context, activity.Call) (any, error) { t.add("do " + name); return nil, nil },
		Probe: func(context.Context, activity.Call) (probe.Outcome, error) {
			return probe.Unknown, nil
		},
		Undo: func(ctx context.Context, _ activity.Call) error {
			if _, ok := actor.From(ctx); !ok {
				return errors.New("undo ran with no caller")
			}
			t.add("undo " + name)
			return nil
		},
	}
}

// didntHappen is the probe of a test activity whose Do failed having
// done nothing: the undo passes it over, failed.
func didntHappen(context.Context, activity.Call) (probe.Outcome, error) {
	return probe.NotHappened, nil
}

// executeSig executes run with sig as its signals.
func (r *rig) executeSig(id ID, sig <-chan Signal) (Run, error) {
	return r.engine().Execute(context.Background(), id, sig)
}

func (r *rig) lockHeld(id ID) bool {
	r.t.Helper()
	return r.count("SELECT count(*) FROM workflow_lock WHERE run_id = ?", string(id)) == 1
}

func TestAFailureBeforeThePivotUndoesInReverse(t *testing.T) {
	tp := &tape{}
	boom := errs.New(errs.Conflict, "the branch is taken")
	r := newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{
		"a": tp.undoable("a"),
		"n": {Kind: activity.Local, Do: func(context.Context, activity.Call) (any, error) { tp.add("do n"); return nil, nil }},
		"b": tp.undoable("b"),
		"c": {Kind: activity.Local,
			Do: func(context.Context, activity.Call) (any, error) { tp.add("do c"); return nil, nil },
			Undo: func(_ context.Context, c activity.Call) error {
				tp.add("undo c")
				_, err := c.Tx.Exec("INSERT INTO scratch (what) VALUES ('c undone')")
				return err
			}},
		"d": {Kind: activity.Checked, Probe: checked(nil).Probe,
			Do: func(context.Context, activity.Call) (any, error) { tp.add("do d"); return nil, boom }},
		"e": tp.undoable("e"),
	}})
	r.sql("CREATE TABLE scratch (what TEXT)")
	plan := steps("a", "n", "b", "c", "d", "e")
	plan.Pivot = "e"
	run := r.start("test", plan)

	got, err := r.execute(run.ID)
	if err != boom {
		t.Errorf("Execute = %v, want d's error as it was", err)
	}
	want := []string{"do a", "do n", "do b", "do c", "do d", "undo c", "undo b", "undo a"}
	if !reflect.DeepEqual(tp.did, want) {
		t.Errorf("did %q\nwant %q", tp.did, want)
	}
	if got.State != Failed || got.Error != boom.Error() || got.EndedAt.IsZero() || r.lockHeld(run.ID) {
		t.Errorf("run = %s (%q), ended %v, lock held %v; want failed with d's error, ended, the lock free",
			got.State, got.Error, got.EndedAt, r.lockHeld(run.ID))
	}
	// n has nothing to undo, so it stays done.
	wantStates := []activity.State{activity.Undone, activity.Done, activity.Undone, activity.Undone, activity.Failed, activity.Pending}
	if !reflect.DeepEqual(states(got), wantStates) {
		t.Errorf("activities = %v, want %v", states(got), wantStates)
	}
	if r.count("SELECT count(*) FROM scratch WHERE what = 'c undone'") != 1 {
		t.Error("a local undo's write didn't commit")
	}
	if want := fmt.Sprintf("wisp: undid the test of T (run %s)\n", run.DisplayID); r.out.String() != want {
		t.Errorf("printed %q, want %q", r.out, want)
	}
}

// A run cut short while a checked activity was started: cancelling it
// probes that activity, and undoes it only if it happened.
func TestUndoProbesAStartedActivityFirst(t *testing.T) {
	for _, c := range []struct {
		outcome probe.Outcome
		undid   []string
		state   State
	}{
		{probe.Happened, []string{"undo b", "undo a"}, Cancelled},
		{probe.NotHappened, []string{"undo a"}, Cancelled},
		{probe.Unknown, nil, Parked},
	} {
		t.Run(c.outcome.String(), func(t *testing.T) {
			tp := &tape{}
			b := tp.undoable("b")
			b.Probe = func(ctx context.Context, _ activity.Call) (probe.Outcome, error) {
				if _, ok := actor.From(ctx); !ok {
					t.Error("the probe ran with no caller")
				}
				return c.outcome, nil
			}
			r := newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{"a": tp.undoable("a"), "b": b}})
			run := r.start("test", steps("a", "b"))
			r.sql("UPDATE workflow_activity SET state = 'done', attempts = 1 WHERE run_id = ? AND seq = 1", string(run.ID))
			r.crashed(run, 2)

			got, err := r.engine().CancelParked(context.Background(), run.ID)
			if !reflect.DeepEqual(tp.did, c.undid) {
				t.Errorf("did %q, want %q", tp.did, c.undid)
			}
			if got.State != c.state {
				t.Fatalf("state = %s (%v), want %s", got.State, err, c.state)
			}
			if c.state == Cancelled {
				if err != nil || r.lockHeld(run.ID) || !got.Cancel {
					t.Errorf("CancelParked = %v, lock held %v, cancel %v; want nil, the lock free, cancel set", err, r.lockHeld(run.ID), got.Cancel)
				}
				if want := []activity.State{activity.Undone, activity.Undone}; !reflect.DeepEqual(states(got), want) {
					t.Errorf("activities = %v, want %v", states(got), want)
				}
				return
			}
			var p *ParkedError
			want := fmt.Sprintf("couldn't tell whether b happened: its probe can't say; clear it and run wisp workflow cancel %[1]s, "+
				"or wisp workflow cancel --abandon %[1]s to leave things as they are", run.DisplayID)
			if !errors.As(err, &p) || got.Reason != want || !r.lockHeld(run.ID) {
				t.Errorf("CancelParked = %v, reason %q; want parked, couldn't tell, the lock held", err, got.Reason)
			}
		})
	}
}

// A process cut short while undoing leaves the run undoing; the next one
// to execute it goes on undoing, and ends it as it would have.
func TestAnInterruptedUndoGoesOnUndoing(t *testing.T) {
	for _, cancel := range []bool{true, false} {
		t.Run(fmt.Sprint("cancel=", cancel), func(t *testing.T) {
			tp := &tape{}
			c := tp.undoable("c")
			c.Probe = didntHappen // it failed having done nothing
			r := newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{
				"a": tp.undoable("a"), "b": tp.undoable("b"), "c": c,
			}})
			run := r.start("test", steps("a", "b", "c"))
			r.sql("UPDATE workflow_activity SET state = 'done' WHERE run_id = ? AND seq = 1", string(run.ID))
			r.sql("UPDATE workflow_activity SET state = 'undone' WHERE run_id = ? AND seq = 2", string(run.ID))
			r.sql("UPDATE workflow_activity SET state = 'failed', error = 'boom' WHERE run_id = ? AND seq = 3", string(run.ID))
			r.sql("UPDATE workflow_run SET state = 'undoing', cancel = ?, error = ?, owner_pid = ?, owner_started = ?, epoch = 3 WHERE id = ?",
				cancel, map[bool]any{true: nil, false: "boom"}[cancel], other.PID, other.Started, string(run.ID))

			got, err := r.execute(run.ID)
			if want := []string{"undo a"}; !reflect.DeepEqual(tp.did, want) {
				t.Errorf("did %q, want %q", tp.did, want)
			}
			if cancel {
				if !errors.Is(err, ErrCancelled) || got.State != Cancelled {
					t.Errorf("Execute = %v, state %s; want ErrCancelled, cancelled", err, got.State)
				}
				return
			}
			if err == nil || err.Error() != "boom" || got.State != Failed || got.Error != "boom" {
				t.Errorf("Execute = %v, state %s (%q); want the run's error, failed", err, got.State, got.Error)
			}
		})
	}
}

// A Park that comes before a resumed undo has undone anything stops it
// there, and says resuming finishes the undo, not that it goes on.
func TestAParkBeforeAResumedUndoSaysItFinishesTheUndo(t *testing.T) {
	tp := &tape{}
	r := newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{
		"a": tp.undoable("a"), "b": tp.undoable("b"),
	}})
	run := r.start("test", steps("a", "b"))
	r.sql("UPDATE workflow_activity SET state = 'done' WHERE run_id = ?", string(run.ID))
	r.sql("UPDATE workflow_run SET state = 'undoing', undo = 1, cancel = 1, owner_pid = ?, owner_started = ?, epoch = 3 WHERE id = ?",
		other.PID, other.Started, string(run.ID))
	sig := make(chan Signal, 1)
	sig <- Park

	got, err := r.executeSig(run.ID, sig)
	var p *ParkedError
	if !errors.As(err, &p) || got.State != Parked || !got.Undo {
		t.Fatalf("Execute = %v, state %s, undo %v; want parked while undoing", err, got.State, got.Undo)
	}
	if len(tp.did) != 0 {
		t.Errorf("did %q, want nothing undone", tp.did)
	}
	if want := fmt.Sprintf("wisp: stopping; wisp workflow resume %s finishes the undo\n", run.DisplayID); r.out.String() != want {
		t.Errorf("printed %q\nwant %q", r.out, want)
	}
}

func TestAnUndoThatFindsChangedStateParks(t *testing.T) {
	tp := &tape{}
	a := tp.undoable("a")
	a.Undo = func(context.Context, activity.Call) error { return errs.New(errs.Conflict, "it has changes") }
	r := newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{
		"a": a, "b": tp.undoable("b"),
		"c": {Kind: activity.Local, Do: func(context.Context, activity.Call) (any, error) { return nil, errs.New(errs.Conflict, "c failed") }},
	}})
	run := r.start("test", steps("a", "b", "c"))

	got, err := r.execute(run.ID)
	var p *ParkedError
	if !errors.As(err, &p) || errs.CodeOf(err) != errs.Parked {
		t.Fatalf("Execute = %v, want a *ParkedError", err)
	}
	reason := fmt.Sprintf("undoing a would lose work: it has changes; clear it and run wisp workflow cancel %[1]s, "+
		"or wisp workflow cancel --abandon %[1]s to leave things as they are", run.DisplayID)
	if got.State != Parked || got.Reason != reason || got.Owner != (Owner{}) || !r.lockHeld(run.ID) {
		t.Errorf("run = %s (%q), owner %+v, lock held %v; want parked with %q, unowned, the lock held",
			got.State, got.Reason, got.Owner, r.lockHeld(run.ID), reason)
	}
	if want := fmt.Sprintf("T: test parked at a: %s; wisp workflow show %s", reason, run.DisplayID); err.Error() != want {
		t.Errorf("text = %q, want %q", err.Error(), want)
	}
	if want := []activity.State{activity.Done, activity.Undone, activity.Pending}; !reflect.DeepEqual(states(got), want) {
		t.Errorf("activities = %v, want a kept done, b undone", states(got))
	}
}

func TestAFailureAtThePivotIsUndone(t *testing.T) {
	tp := &tape{}
	boom := errs.New(errs.Conflict, "new work in the worktree")
	r := newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{
		"a": tp.undoable("a"),
		"trash": {Kind: activity.Checked, Probe: checked(nil).Probe,
			Do: func(context.Context, activity.Call) (any, error) { return nil, boom }},
		"b": tp.undoable("b"),
	}})
	plan := steps("a", "trash", "b")
	plan.Pivot = "trash"
	run := r.start("test", plan)

	got, err := r.execute(run.ID)
	if err != boom || got.State != Failed || r.lockHeld(run.ID) {
		t.Errorf("Execute = %v, state %s; want trash's error, failed, the lock free", err, got.State)
	}
	if want := []string{"do a", "undo a"}; !reflect.DeepEqual(tp.did, want) {
		t.Errorf("did %q, want %q", tp.did, want)
	}
}

func TestAFailureAfterThePivotParksAfterItsRetries(t *testing.T) {
	for _, c := range []struct {
		name  string
		err   error
		tries int
	}{
		{"uncoded", errors.New("disk full"), 3},
		{"refused", errs.New(errs.RefusedForAgent, "not its task"), 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			tp := &tape{}
			tries := 0
			r := newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{
				"a":       tp.undoable("a"),
				"p":       tp.undoable("p"),
				"records": {Kind: activity.Local, Do: func(context.Context, activity.Call) (any, error) { tries++; return nil, c.err }},
				"b":       tp.undoable("b"),
			}})
			plan := steps("a", "p", "records", "b")
			plan.Pivot = "p"
			run := r.start("test", plan)

			got, err := r.execute(run.ID)
			var p *ParkedError
			if !errors.As(err, &p) {
				t.Fatalf("Execute = %v, want a *ParkedError", err)
			}
			if want := fmt.Sprintf("T: test parked at records: %s; wisp workflow show %s", c.err, run.DisplayID); err.Error() != want {
				t.Errorf("text = %q, want %q", err.Error(), want)
			}
			if tries != c.tries || len(*r.sleeps) != c.tries-1 {
				t.Errorf("tried %d times, slept %v; want %d tries", tries, *r.sleeps, c.tries)
			}
			if got.State != Parked || got.Reason != c.err.Error() || !r.lockHeld(run.ID) {
				t.Errorf("run = %s (%q); want parked with the error, the lock held", got.State, got.Reason)
			}
			if want := []string{"do a", "do p"}; !reflect.DeepEqual(tp.did, want) {
				t.Errorf("did %q, want %q: nothing undone, b not run", tp.did, want)
			}
			if a := got.Activities[2]; a.State != activity.Pending || a.Error != c.err.Error() || a.Attempts != c.tries {
				t.Errorf("records = %+v; want pending with its error after %d attempts", a, c.tries)
			}
		})
	}
}

// four is a test workflow of four undoable activities, a to d, whose
// Do sends signals while it runs: during[name] are sent, in order, on sig.
func four(tp *tape, sig chan<- Signal, during map[string][]Signal) Workflow {
	w := Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{}}
	for _, name := range []string{"a", "b", "c", "d"} {
		d := tp.undoable(name)
		do := d.Do
		d.Do = func(ctx context.Context, c activity.Call) (any, error) {
			for _, s := range during[name] {
				sig <- s
			}
			return do(ctx, c)
		}
		w.Activities[name] = d
	}
	return w
}

func TestCancelBeforeThePivot(t *testing.T) {
	tp, sig := &tape{}, make(chan Signal)
	r := newRig(t, four(tp, sig, map[string][]Signal{"b": {Cancel}}))
	plan := steps("a", "b", "c", "d")
	plan.Pivot = "d"
	run := r.start("test", plan)

	got, err := r.executeSig(run.ID, sig)
	if !errors.Is(err, ErrCancelled) || errs.CodeOf(err) != errs.Internal {
		t.Fatalf("Execute = %v, want ErrCancelled", err)
	}
	if want := "cancelled: test of T undone"; err.Error() != want {
		t.Errorf("text = %q, want %q", err.Error(), want)
	}
	if want := []string{"do a", "do b", "undo b", "undo a"}; !reflect.DeepEqual(tp.did, want) {
		t.Errorf("did %q, want %q", tp.did, want)
	}
	if got.State != Cancelled || !got.Cancel || r.lockHeld(run.ID) || got.EndedAt.IsZero() {
		t.Errorf("run = %s, cancel %v, lock held %v; want cancelled, ended, the lock free", got.State, got.Cancel, r.lockHeld(run.ID))
	}
	if want := "wisp: cancelling: finishing b, then undoing\n"; r.out.String() != want {
		t.Errorf("printed %q, want %q", r.out, want)
	}
}

func TestCancelAtOrAfterThePivotFinishes(t *testing.T) {
	for _, during := range []string{"c", "d"} {
		t.Run("during "+during, func(t *testing.T) {
			tp, sig := &tape{}, make(chan Signal)
			r := newRig(t, four(tp, sig, map[string][]Signal{during: {Cancel}}))
			plan := steps("a", "b", "c", "d")
			plan.Pivot = "c"
			run := r.start("test", plan)

			got, err := r.executeSig(run.ID, sig)
			if err != nil || got.State != Completed {
				t.Fatalf("Execute = %v, state %s; want completed", err, got.State)
			}
			if want := []string{"do a", "do b", "do c", "do d"}; !reflect.DeepEqual(tp.did, want) {
				t.Errorf("did %q, want %q", tp.did, want)
			}
			if want := "wisp: past the point of no return; finishing\n"; r.out.String() != want {
				t.Errorf("printed %q, want %q", r.out, want)
			}
		})
	}
}

func TestParkStopsAfterTheCurrentActivity(t *testing.T) {
	for _, c := range []struct {
		name, during, lines, at string
	}{
		{"before the pivot", "b",
			"wisp: cancelling: finishing b, then undoing\n" +
				"wisp: stopping after b; wisp workflow resume %[1]s goes on, wisp workflow cancel %[1]s undoes it\n", "c"},
		{"at the pivot", "c",
			"wisp: past the point of no return; finishing\n" +
				"wisp: stopping after c; wisp workflow resume %[1]s goes on\n", "d"},
	} {
		t.Run(c.name, func(t *testing.T) {
			tp, sig := &tape{}, make(chan Signal)
			r := newRig(t, four(tp, sig, map[string][]Signal{c.during: {Cancel, Park}}))
			plan := steps("a", "b", "c", "d")
			plan.Pivot = "c"
			run := r.start("test", plan)

			got, err := r.executeSig(run.ID, sig)
			var p *ParkedError
			if !errors.As(err, &p) || errs.CodeOf(err) != errs.Parked {
				t.Fatalf("Execute = %v, want a *ParkedError", err)
			}
			if want := fmt.Sprintf("T: test parked at %s: stopped by Ctrl-C; wisp workflow show %s", c.at, run.DisplayID); err.Error() != want {
				t.Errorf("text = %q, want %q", err.Error(), want)
			}
			if got.State != Parked || got.Reason != "stopped by Ctrl-C" || got.Owner != (Owner{}) || !r.lockHeld(run.ID) {
				t.Errorf("run = %s (%q), owner %+v; want parked, stopped by Ctrl-C, unowned, the lock held", got.State, got.Reason, got.Owner)
			}
			if last := tp.did[len(tp.did)-1]; last != "do "+c.during {
				t.Errorf("did %q; want to stop after %s, undoing nothing", tp.did, c.during)
			}
			if want := fmt.Sprintf(c.lines, run.DisplayID); r.out.String() != want {
				t.Errorf("printed %q\nwant %q", r.out, want)
			}
		})
	}
}

func TestReleaseLeavesTheRunUnowned(t *testing.T) {
	tp, sig := &tape{}, make(chan Signal)
	r := newRig(t, four(tp, sig, map[string][]Signal{"b": {Release}}))
	run := r.start("test", steps("a", "b", "c", "d"))

	got, err := r.executeSig(run.ID, sig)
	if !errors.Is(err, ErrReleased) {
		t.Fatalf("Execute = %v, want ErrReleased", err)
	}
	if got.State != Running || got.Owner != (Owner{}) || !Interrupted(got, r.o.Alive) || !r.lockHeld(run.ID) {
		t.Errorf("run = %s, owner %+v; want running, unowned, interrupted, the lock held", got.State, got.Owner)
	}
	if want := []string{"do a", "do b"}; !reflect.DeepEqual(tp.did, want) {
		t.Errorf("did %q, want %q", tp.did, want)
	}
	if want := []activity.State{activity.Done, activity.Done, activity.Pending, activity.Pending}; !reflect.DeepEqual(states(got), want) {
		t.Errorf("activities = %v, want %v", states(got), want)
	}
	if r.out.Len() != 0 {
		t.Errorf("printed %q, want nothing", r.out)
	}

	// The next process finishes it.
	if got, err := r.execute(run.ID); err != nil || got.State != Completed {
		t.Errorf("the next Execute = %v, state %s; want completed", err, got.State)
	}
}

// Another process asks a running run to cancel; its owner sees it
// between activities, and ignores it at or past the pivot.
func TestRequestCancelFromAnotherEngineIsSeen(t *testing.T) {
	for _, c := range []struct {
		pivot string
		did   []string
		state State
	}{
		{"", []string{"do a", "do b", "undo b", "undo a"}, Cancelled},
		{"c", []string{"do a", "do b", "undo b", "undo a"}, Cancelled},
		{"b", []string{"do a", "do b", "do c"}, Completed},
	} {
		t.Run("pivot "+c.pivot, func(t *testing.T) {
			tp := &tape{}
			var r *rig
			w := Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{
				"a": tp.undoable("a"), "c": tp.undoable("c"),
			}}
			b := tp.undoable("b")
			do := b.Do
			b.Do = func(ctx context.Context, call activity.Call) (any, error) {
				o := r.o
				o.Self = other
				err := New(r.st, r.reg, o).RequestCancel(context.Background(), runOf(ctx))
				if c.pivot == "b" {
					// The pivot has started: RequestCancel refuses. A
					// request that read the run before then lands anyway,
					// and the owner ignores it.
					if errs.CodeOf(err) != errs.Conflict {
						t.Errorf("RequestCancel at the pivot = %v, want a conflict", err)
					}
					r.sql("UPDATE workflow_run SET cancel = 1 WHERE id = ?", string(runOf(ctx)))
				} else if err != nil {
					return nil, err
				}
				return do(ctx, call)
			}
			w.Activities["b"] = b
			r = newRig(t, w)
			plan := steps("a", "b", "c")
			plan.Pivot = c.pivot
			run := r.start("test", plan)

			got, err := r.execute(run.ID)
			if !reflect.DeepEqual(tp.did, c.did) {
				t.Errorf("did %q, want %q", tp.did, c.did)
			}
			if got.State != c.state || (c.state == Cancelled) != errors.Is(err, ErrCancelled) {
				t.Errorf("Execute = %v, state %s; want %s", err, got.State, c.state)
			}
		})
	}

	r := newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{
		"a": {Kind: activity.Local, Do: func(context.Context, activity.Call) (any, error) { return nil, nil }},
	}})
	run := r.start("test", steps("a"))
	if _, err := r.execute(run.ID); err != nil {
		t.Fatal(err)
	}
	if err := r.engine().RequestCancel(context.Background(), run.ID); errs.CodeOf(err) != errs.Conflict {
		t.Errorf("RequestCancel(an ended run) = %v, want a conflict", err)
	}
}

// parkedPastThePivot is a run parked at b, after its pivot p: a and p done.
func parkedPastThePivot(t *testing.T, tp *tape) (*rig, Run) {
	t.Helper()
	r := newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{
		"a": tp.undoable("a"), "p": tp.undoable("p"),
		"b": {Kind: activity.Local, Do: func(context.Context, activity.Call) (any, error) { return nil, errs.New(errs.Conflict, "b failed") }},
	}})
	plan := steps("a", "p", "b")
	plan.Pivot = "p"
	run := r.start("test", plan)
	if _, err := r.execute(run.ID); errs.CodeOf(err) != errs.Parked {
		t.Fatalf("Execute = %v, want parked", err)
	}
	tp.did = nil
	return r, r.get(run.ID)
}

func TestCancelParkedPastThePivotIsAConflict(t *testing.T) {
	tp := &tape{}
	r, run := parkedPastThePivot(t, tp)

	_, err := r.engine().CancelParked(context.Background(), run.ID)
	if errs.CodeOf(err) != errs.Conflict {
		t.Fatalf("CancelParked = %v, want a conflict", err)
	}
	want := fmt.Sprintf("run %[1]s is past the point of no return: wisp workflow resume %[1]s finishes it, "+
		"or wisp workflow cancel --abandon %[1]s leaves it as it is", run.DisplayID)
	if err.Error() != want {
		t.Errorf("text = %q\nwant %q", err.Error(), want)
	}
	if got := r.get(run.ID); len(tp.did) != 0 || !reflect.DeepEqual(got, run) {
		t.Errorf("did %q; run %+v; want the run untouched", tp.did, got)
	}

	// A run parked before its pivot is undone.
	tp = &tape{}
	r = newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{
		"a": tp.undoable("a"),
		"b": {Kind: activity.Checked, Do: tp.undoable("b").Do,
			Probe: func(context.Context, activity.Call) (probe.Outcome, error) { return probe.Unknown, nil }},
	}})
	run = r.start("test", steps("a", "b"))
	r.sql("UPDATE workflow_activity SET state = 'done' WHERE run_id = ? AND seq = 1", string(run.ID))
	r.crashed(run, 2)
	if _, err := r.execute(run.ID); errs.CodeOf(err) != errs.Parked {
		t.Fatalf("Execute = %v, want parked", err)
	}
	r.sql("UPDATE workflow_activity SET state = 'pending' WHERE run_id = ? AND seq = 2", string(run.ID))
	got, err := r.engine().CancelParked(context.Background(), run.ID)
	if err != nil || got.State != Cancelled || !reflect.DeepEqual(tp.did, []string{"undo a"}) || r.lockHeld(run.ID) {
		t.Errorf("CancelParked = %v, state %s, did %q; want a undone, cancelled, the lock free", err, got.State, tp.did)
	}
	if want := fmt.Sprintf("wisp: undid the test of T (run %s)\n", run.DisplayID); r.out.String() != want {
		t.Errorf("printed %q, want %q", r.out, want)
	}

	// A run another live process owns isn't the caller's to cancel.
	run = r.start("test", steps("a", "b"))
	r.sql("UPDATE workflow_run SET owner_pid = ?, owner_started = ? WHERE id = ?", self.PID, self.Started, string(run.ID))
	r.o.Self = other
	if _, err := r.engine().CancelParked(context.Background(), run.ID); errs.CodeOf(err) != errs.Conflict {
		t.Errorf("CancelParked(a run a live process owns) = %v, want a conflict", err)
	}
}

func TestAbandonEndsAsFailedWithoutUndo(t *testing.T) {
	tp := &tape{}
	r, run := parkedPastThePivot(t, tp)

	got, err := r.engine().Abandon(asUser, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != Failed || got.Error != "abandoned" || got.EndedAt.IsZero() || got.Env != nil || got.Owner != (Owner{}) {
		t.Errorf("run = %+v; want failed, abandoned, ended, no env and no owner", got)
	}
	if len(tp.did) != 0 || r.lockHeld(run.ID) {
		t.Errorf("did %q, lock held %v; want nothing undone, the lock free", tp.did, r.lockHeld(run.ID))
	}
	if want := []activity.State{activity.Done, activity.Done, activity.Pending}; !reflect.DeepEqual(states(got), want) {
		t.Errorf("activities = %v, want them left as they were", states(got))
	}
	if _, err := r.engine().Abandon(asUser, run.ID); errs.CodeOf(err) != errs.Conflict {
		t.Errorf("Abandon(an ended run) = %v, want a conflict", err)
	}

	run = r.start("test", steps("a"))
	r.sql("UPDATE workflow_run SET owner_pid = ?, owner_started = ? WHERE id = ?", self.PID, self.Started, string(run.ID))
	r.o.Self = other
	if _, err := r.engine().Abandon(asUser, run.ID); errs.CodeOf(err) != errs.Conflict {
		t.Errorf("Abandon(a run a live process owns) = %v, want a conflict", err)
	}
}

func TestAnActivityPastItsLimitAfterThePivotParks(t *testing.T) {
	for _, c := range []struct {
		name        string
		engine, own time.Duration
		reason      string
	}{
		{"the engine's", 20 * time.Millisecond, 0, "ran past its 20ms limit"},
		{"its own", time.Hour, 30 * time.Millisecond, "ran past its 30ms limit"},
	} {
		t.Run(c.name, func(t *testing.T) {
			tries := 0
			r := newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{
				"p": {Kind: activity.Local, Do: func(ctx context.Context, _ activity.Call) (any, error) {
					if _, ok := ctx.Deadline(); ok {
						t.Error("the pivot ran with a deadline")
					}
					return nil, nil
				}},
				"slow": {Kind: activity.Checked, Probe: checked(nil).Probe, Limit: c.own,
					Do: func(ctx context.Context, _ activity.Call) (any, error) {
						tries++
						<-ctx.Done()
						return nil, ctx.Err()
					}},
			}})
			r.o.Limit = c.engine
			plan := steps("p", "slow")
			plan.Pivot = "p"
			run := r.start("test", plan)

			got, err := r.execute(run.ID)
			var p *ParkedError
			if !errors.As(err, &p) || got.State != Parked || got.Reason != c.reason {
				t.Fatalf("Execute = %v, run %s (%q); want parked, %q", err, got.State, got.Reason, c.reason)
			}
			if tries != 1 || got.Activities[1].State != activity.Failed {
				t.Errorf("tried %d times, slow %s; want one try, failed", tries, got.Activities[1].State)
			}
		})
	}
}

func TestLimitsReadAsTheyAreWritten(t *testing.T) {
	for d, want := range map[time.Duration]string{
		10 * time.Minute:            "10m",
		20 * time.Millisecond:       "20ms",
		time.Hour:                   "1h",
		90 * time.Minute:            "1h30m",
		90 * time.Second:            "1m30s",
		2*time.Hour + 5*time.Second: "2h0m5s",
	} {
		if got := limitText(d); got != want {
			t.Errorf("limitText(%v) = %q, want %q", d, got, want)
		}
	}
}

// runOf is the run an activity's context names.
func runOf(ctx context.Context) ID { return ID(log.RunOf(ctx)) }

// A cancel asked of a run that parked before its owner saw it is
// forgotten when the run is resumed: resuming a parked run goes on. An
// interrupted run keeps it.
func TestResumingAParkedRunForgetsAnOldCancel(t *testing.T) {
	for _, c := range []struct {
		state State
		want  State
	}{
		{Parked, Completed},
		{Running, Cancelled},
	} {
		t.Run(string(c.state), func(t *testing.T) {
			tp := &tape{}
			r := newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{"a": tp.undoable("a"), "b": tp.undoable("b")}})
			run := r.start("test", steps("a", "b"))
			r.sql("UPDATE workflow_activity SET state = 'done' WHERE run_id = ? AND seq = 1", string(run.ID))
			r.sql("UPDATE workflow_run SET state = ?, cancel = 1 WHERE id = ?", string(c.state), string(run.ID))

			got, _ := r.execute(run.ID)
			if got.State != c.want {
				t.Errorf("state = %s (did %q), want %s", got.State, tp.did, c.want)
			}
		})
	}
}

// The second Ctrl-C during the last activity parks the run, as its line
// says, rather than let it complete; resuming it then completes it.
func TestParkDuringTheLastActivityParks(t *testing.T) {
	for _, c := range []struct {
		name, pivot, lines string
	}{
		{"no pivot", "",
			"wisp: cancelling: finishing d, then undoing\n" +
				"wisp: stopping after d; wisp workflow resume %[1]s goes on, wisp workflow cancel %[1]s undoes it\n"},
		{"past the pivot", "b",
			"wisp: past the point of no return; finishing\n" +
				"wisp: stopping after d; wisp workflow resume %[1]s goes on\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			tp, sig := &tape{}, make(chan Signal)
			r := newRig(t, four(tp, sig, map[string][]Signal{"d": {Cancel, Park}}))
			plan := steps("a", "b", "c", "d")
			plan.Pivot = c.pivot
			run := r.start("test", plan)

			got, err := r.executeSig(run.ID, sig)
			var p *ParkedError
			if !errors.As(err, &p) || got.State != Parked || got.Reason != "stopped by Ctrl-C" || !r.lockHeld(run.ID) {
				t.Fatalf("Execute = %v, run %s (%q); want parked, stopped by Ctrl-C, the lock held", err, got.State, got.Reason)
			}
			if want := []string{"do a", "do b", "do c", "do d"}; !reflect.DeepEqual(tp.did, want) {
				t.Errorf("did %q, want %q: nothing undone", tp.did, want)
			}
			if want := fmt.Sprintf(c.lines, run.DisplayID); r.out.String() != want {
				t.Errorf("printed %q\nwant %q", r.out, want)
			}
			if got, err := r.execute(run.ID); err != nil || got.State != Completed {
				t.Errorf("resuming = %v, state %s; want completed", err, got.State)
			}
		})
	}
}

// A hang-up during the last activity releases the run too.
func TestReleaseDuringTheLastActivityReleases(t *testing.T) {
	tp, sig := &tape{}, make(chan Signal)
	r := newRig(t, four(tp, sig, map[string][]Signal{"d": {Release}}))
	run := r.start("test", steps("a", "b", "c", "d"))

	got, err := r.executeSig(run.ID, sig)
	if !errors.Is(err, ErrReleased) || got.State != Running || got.Owner != (Owner{}) {
		t.Errorf("Execute = %v, run %s, owner %+v; want ErrReleased, running, unowned", err, got.State, got.Owner)
	}
}

// undoParks is test workflow a to d, with its pivot d. c fails when fail
// is set. b's first Undo finds a change (a conflict) when conflict is
// set; its later ones succeed. during[name] are sent on sig while that
// activity's Do runs, and undoing[name] while its first Undo runs.
func undoParks(tp *tape, sig chan<- Signal, fail, conflict bool, during, undoing map[string][]Signal) (Workflow, Plan) {
	w := four(tp, sig, during)
	if fail {
		c := w.Activities["c"]
		c.Do = func(context.Context, activity.Call) (any, error) {
			tp.add("do c")
			return nil, errs.New(errs.Conflict, "c failed")
		}
		c.Probe = didntHappen // it failed having done nothing
		w.Activities["c"] = c
	}
	for _, name := range []string{"a", "b", "c", "d"} {
		d := w.Activities[name]
		undo := d.Undo
		tries := 0
		d.Undo = func(ctx context.Context, c activity.Call) error {
			tries++
			if tries == 1 {
				for _, s := range undoing[name] {
					sig <- s
				}
			}
			if name == "b" && conflict && tries == 1 {
				return errs.New(errs.Conflict, "b has changes")
			}
			return undo(ctx, c)
		}
		w.Activities[name] = d
	}
	plan := steps("a", "b", "c", "d")
	plan.Pivot = "d"
	return w, plan
}

// A run that parks while it is undone, after a failure, a cancel or a
// second Ctrl-C, keeps undoing when it is resumed: it never goes forward,
// and it ends as the undo would have, failed with the first error or
// cancelled.
func TestAResumedUndoFinishesTheUndo(t *testing.T) {
	for _, c := range []struct {
		name            string
		fail, conflict  bool
		during, undoing map[string][]Signal
		parkedAt, lines string
		resumed         []string // what resuming did
		state           State
	}{
		{name: "a failure's undo, parked by a conflict", fail: true, conflict: true,
			parkedAt: "b", resumed: []string{"undo b", "undo a"}, state: Failed},
		{name: "a cancel's undo, parked by a conflict", conflict: true, during: map[string][]Signal{"b": {Cancel}},
			parkedAt: "b", resumed: []string{"undo b", "undo a"}, state: Cancelled},
		{name: "a failure's undo, parked by Ctrl-C", fail: true, undoing: map[string][]Signal{"b": {Park}},
			parkedAt: "a", resumed: []string{"undo a"}, state: Failed,
			lines: "wisp: stopping after undoing b; wisp workflow resume %[1]s finishes the undo\n"},
	} {
		for _, how := range []string{"resume", "cancel"} {
			t.Run(c.name+", then "+how, func(t *testing.T) {
				tp, sig := &tape{}, make(chan Signal)
				w, plan := undoParks(tp, sig, c.fail, c.conflict, c.during, c.undoing)
				r := newRig(t, w)
				run := r.start("test", plan)

				parked, err := r.executeSig(run.ID, sig)
				if errs.CodeOf(err) != errs.Parked || parked.At() != c.parkedAt {
					t.Fatalf("Execute = %v, at %q; want parked at %s", err, parked.At(), c.parkedAt)
				}
				if c.lines != "" && !strings.Contains(r.out.String(), fmt.Sprintf(c.lines, run.DisplayID)) {
					t.Errorf("printed %q\nwant it to say %q", r.out, fmt.Sprintf(c.lines, run.DisplayID))
				}
				tp.did = nil

				var got Run
				if how == "resume" {
					got, err = r.execute(run.ID)
					switch {
					case c.state == Cancelled && !errors.Is(err, ErrCancelled):
						t.Errorf("resuming = %v, want ErrCancelled", err)
					case c.state == Failed && (err == nil || err.Error() != "c failed"):
						t.Errorf("resuming = %v, want c's error", err)
					}
				} else {
					got, err = r.engine().CancelParked(context.Background(), run.ID)
					if err != nil {
						t.Errorf("CancelParked = %v, want nil", err)
					}
				}
				if !reflect.DeepEqual(tp.did, c.resumed) {
					t.Errorf("did %q, want %q: the undo finished, nothing run", tp.did, c.resumed)
				}
				if got.State != c.state || got.Cancel != (c.state == Cancelled) || r.lockHeld(run.ID) {
					t.Errorf("run = %s, cancel %v, lock held %v; want %s, the lock free", got.State, got.Cancel, r.lockHeld(run.ID), c.state)
				}
				if c.state == Failed && got.Error != "c failed" {
					t.Errorf("error = %q, want c's", got.Error)
				}
			})
		}
	}
}

// A cancel stored before the owner stopped doesn't undo a run whose pivot
// has started: resuming it probes the pivot and goes forward.
func TestAStoredCancelDoesntUndoAStartedPivot(t *testing.T) {
	tp := &tape{}
	c := tp.undoable("c")
	c.Probe = func(context.Context, activity.Call) (probe.Outcome, error) { return probe.Happened, nil }
	r := newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{
		"a": tp.undoable("a"), "b": tp.undoable("b"), "c": c, "d": tp.undoable("d"),
	}})
	plan := steps("a", "b", "c", "d")
	plan.Pivot = "c"
	run := r.start("test", plan)
	r.sql("UPDATE workflow_activity SET state = 'done', attempts = 1 WHERE run_id = ? AND seq <= 2", string(run.ID))
	r.crashed(run, 3)
	r.sql("UPDATE workflow_run SET cancel = 1 WHERE id = ?", string(run.ID))

	got, err := r.execute(run.ID)
	if err != nil || got.State != Completed {
		t.Errorf("Execute = %v, state %s; want completed", err, got.State)
	}
	if want := []string{"do d"}; !reflect.DeepEqual(tp.did, want) {
		t.Errorf("did %q, want %q: nothing undone", tp.did, want)
	}
}

// Once the pivot has started, the cancel request's own write refuses, so
// a RequestCancel that read the run before then can't land.
func TestTheCancelRequestRefusesAStartedPivot(t *testing.T) {
	r := newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{
		"a": checked(nil), "p": checked(nil), "b": checked(nil),
	}})
	plan := steps("a", "p", "b")
	plan.Pivot = "p"
	run := r.start("test", plan)
	for _, c := range []struct {
		pivot string
		asked bool
	}{{"pending", true}, {"failed", true}, {"started", false}, {"done", false}, {"skipped", false}} {
		r.sql("UPDATE workflow_run SET cancel = 0 WHERE id = ?", string(run.ID))
		r.sql("UPDATE workflow_activity SET state = ? WHERE run_id = ? AND seq = 2", c.pivot, string(run.ID))
		ok, err := requestCancel(r.st.DB, run.ID)
		if err != nil || ok != c.asked || r.get(run.ID).Cancel != c.asked {
			t.Errorf("pivot %s: requestCancel = %v, %v; want %v", c.pivot, ok, err, c.asked)
		}
	}
}

// undo refuses a run past its pivot: it parks it, undoing nothing.
func TestUndoRefusesARunPastItsPivot(t *testing.T) {
	tp := &tape{}
	r := newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{
		"a": tp.undoable("a"), "p": tp.undoable("p"), "b": tp.undoable("b"),
	}})
	plan := steps("a", "p", "b")
	plan.Pivot = "p"
	run := r.start("test", plan)
	r.sql("UPDATE workflow_activity SET state = 'done' WHERE run_id = ? AND seq <= 2", string(run.ID))
	claimed, err := r.engine().claim(run.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	x := r.engine().newExecution(context.Background(), claimed, nil)
	err = x.undo(true, nil, nil)
	var p *ParkedError
	if !errors.As(err, &p) {
		t.Fatalf("undo = %v, want a *ParkedError", err)
	}
	got := r.get(run.ID)
	if len(tp.did) != 0 || got.State != Parked || got.Undo || got.Cancel {
		t.Errorf("did %q, run %s (undo %v, cancel %v); want nothing undone, parked, not undoing", tp.did, got.State, got.Undo, got.Cancel)
	}
	if want := "won't undo: the run is past its point of no return"; got.Reason != want {
		t.Errorf("reason = %q, want %q", got.Reason, want)
	}
}

// A Ctrl-C that comes between activities, just before the pivot starts,
// is acted on there: it cancels the run, as it would during an activity
// before the pivot, rather than wait for the pivot and finish.
func TestACtrlCJustBeforeThePivotCancels(t *testing.T) {
	tp := &tape{}
	r := newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{"p": tp.undoable("p"), "b": tp.undoable("b")}})
	plan := steps("p", "b")
	plan.Pivot = "p"
	run := r.start("test", plan)
	sig := make(chan Signal, 1)
	sig <- Cancel // sent before the pivot starts

	got, err := r.executeSig(run.ID, sig)
	if !errors.Is(err, ErrCancelled) || got.State != Cancelled || len(tp.did) != 0 {
		t.Errorf("Execute = %v, state %s, did %q; want cancelled before the pivot ran", err, got.State, tp.did)
	}
	if want := "wisp: cancelling: undoing\n"; r.out.String() != want {
		t.Errorf("printed %q, want %q", r.out, want)
	}
}

// A checked or unchecked activity's Undo runs only after a write that
// checks the epoch: once another process has claimed the run, it doesn't.
func TestAnUndoChecksTheEpochFirst(t *testing.T) {
	tp := &tape{}
	var r *rig
	b := tp.undoable("b")
	b.Probe = func(ctx context.Context, _ activity.Call) (probe.Outcome, error) {
		_, err := r.st.DB.Exec("UPDATE workflow_run SET epoch = epoch + 1, owner_pid = ?, owner_started = ? WHERE id = ?",
			other.PID, other.Started, string(runOf(ctx)))
		return probe.Happened, err
	}
	r = newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{"a": tp.undoable("a"), "b": b}})
	run := r.start("test", steps("a", "b"))
	r.sql("UPDATE workflow_activity SET state = 'done' WHERE run_id = ? AND seq = 1", string(run.ID))
	r.crashed(run, 2)

	_, err := r.engine().CancelParked(context.Background(), run.ID)
	if !errors.Is(err, ErrLostClaim) || len(tp.did) != 0 {
		t.Errorf("CancelParked = %v, did %q; want ErrLostClaim, nothing undone", err, tp.did)
	}
}

// A best-effort activity that failed counts as done, but did nothing to
// undo: its Undo is skipped.
func TestAFailedBestEffortActivityIsntUndone(t *testing.T) {
	tp := &tape{}
	b := tp.undoable("b")
	b.BestEffort = true
	b.Do = func(context.Context, activity.Call) (any, error) { return nil, errs.New(errs.Conflict, "b couldn't") }
	r := newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{
		"a": tp.undoable("a"), "b": b,
		"c": {Kind: activity.Local, Do: func(context.Context, activity.Call) (any, error) { return nil, errs.New(errs.Conflict, "c failed") }},
	}})
	run := r.start("test", steps("a", "b", "c"))

	got, err := r.execute(run.ID)
	if err == nil || got.State != Failed {
		t.Fatalf("Execute = %v, state %s; want failed", err, got.State)
	}
	if want := []string{"do a", "undo a"}; !reflect.DeepEqual(tp.did, want) {
		t.Errorf("did %q, want %q: b's Undo skipped", tp.did, want)
	}
	if b := got.Activities[1]; b.State != activity.Done || b.Error != "b couldn't" {
		t.Errorf("b = %+v; want done with its warning's error, left as it is", b)
	}
}

// Resumed past its pivot, a run told to cancel before its first activity
// says it is past the point of no return, and finishes.
func TestACtrlCBeforeAResumedRunPastItsPivotFinishes(t *testing.T) {
	tp := &tape{}
	r := newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{"p": tp.undoable("p"), "b": tp.undoable("b")}})
	plan := steps("p", "b")
	plan.Pivot = "p"
	run := r.start("test", plan)
	r.sql("UPDATE workflow_activity SET state = 'done' WHERE run_id = ? AND seq = 1", string(run.ID))
	sig := make(chan Signal, 1)
	sig <- Cancel

	got, err := r.executeSig(run.ID, sig)
	if err != nil || got.State != Completed || !reflect.DeepEqual(tp.did, []string{"do b"}) {
		t.Errorf("Execute = %v, state %s, did %q; want b run, completed", err, got.State, tp.did)
	}
	if want := "wisp: past the point of no return; finishing\n"; r.out.String() != want {
		t.Errorf("printed %q, want %q", r.out, want)
	}
}

// A checked activity that failed may have done its work, or part of it:
// the undo probes it, and undoes it only when it happened, with the output
// its Do gave before the failpoint failed it. One whose probe says it
// didn't happen stays failed, and the undo goes on. One whose probe can't
// tell, or fails, parks the run there, as a started one does (Decision 6):
// wisp won't guess what it left.
func TestUndoProbesAFailedCheckedActivity(t *testing.T) {
	for _, c := range []struct {
		name     string
		outcome  probe.Outcome
		probeErr error
		undid    []string
		bState   activity.State
		state    State
		reason   string
	}{
		{name: "happened", outcome: probe.Happened, undid: []string{`undo b {"made":true}`, "undo a"}, bState: activity.Undone, state: Failed},
		{name: "not happened", outcome: probe.NotHappened, undid: []string{"undo a"}, bState: activity.Failed, state: Failed},
		{name: "unknown", outcome: probe.Unknown, bState: activity.Failed, state: Parked,
			reason: "couldn't tell whether b happened: its probe can't say (it failed: failpoint: b failed)"},
		{name: "unknown, saying what it found", outcome: probe.Unknown, probeErr: errors.New("/x isn't a worktree"), bState: activity.Failed,
			state: Parked, reason: "couldn't tell whether b happened: /x isn't a worktree (it failed: failpoint: b failed)"},
		{name: "a probe error", probeErr: errors.New("no git"), bState: activity.Failed, state: Parked,
			reason: "couldn't tell whether b happened: no git (it failed: failpoint: b failed)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			tp := &tape{}
			b := activity.Def{Kind: activity.Checked,
				Do: func(context.Context, activity.Call) (any, error) { return map[string]bool{"made": true}, nil },
				Probe: func(ctx context.Context, _ activity.Call) (probe.Outcome, error) {
					if _, ok := actor.From(ctx); !ok {
						t.Error("the probe ran with no caller")
					}
					return c.outcome, c.probeErr
				},
				Undo: func(_ context.Context, call activity.Call) error {
					tp.add("undo b " + string(call.Outputs["b"]))
					return nil
				},
			}
			r := newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{
				"a": tp.undoable("a"), "b": b, "c": tp.undoable("c"),
			}})
			boom := errs.New(errs.Conflict, "failpoint: b failed")
			r.o.Fail = func(_, name string) error {
				if name == "b" {
					return boom
				}
				return nil
			}
			run := r.start("test", steps("a", "b", "c"))

			got, err := r.execute(run.ID)
			if got.State != c.state {
				t.Fatalf("Execute = %v, state %s; want %s", err, got.State, c.state)
			}
			if c.state == Failed && err != boom {
				t.Errorf("Execute = %v, want b's failure", err)
			}
			reason := c.reason + fmt.Sprintf("; clear it and run wisp workflow cancel %[1]s, "+
				"or wisp workflow cancel --abandon %[1]s to leave things as they are", run.DisplayID)
			if c.state == Parked && (errs.CodeOf(err) != errs.Parked || got.Reason != reason || got.At() != "b") {
				t.Errorf("Execute = %v, reason %q, at %q; want parked at b with %q", err, got.Reason, got.At(), reason)
			}
			want := append([]string{"do a"}, c.undid...)
			if !reflect.DeepEqual(tp.did, want) {
				t.Errorf("did %q\nwant %q", tp.did, want)
			}
			if s := got.Activities[1].State; s != c.bState {
				t.Errorf("b is %s, want %s", s, c.bState)
			}
		})
	}
}

// An undo that fails for any other reason parks the run too, and names
// both ways out, as a conflict's park does.
func TestAnUndoThatFailsParksAndNamesTheWaysOut(t *testing.T) {
	tp := &tape{}
	a := tp.undoable("a")
	a.Undo = func(context.Context, activity.Call) error { return errors.New("tmux went away") }
	r := newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{
		"a": a,
		"b": {Kind: activity.Local, Do: func(context.Context, activity.Call) (any, error) { return nil, errs.New(errs.Conflict, "b failed") }},
	}})
	run := r.start("test", steps("a", "b"))

	got, err := r.execute(run.ID)
	if errs.CodeOf(err) != errs.Parked {
		t.Fatalf("Execute = %v, want parked", err)
	}
	reason := fmt.Sprintf("couldn't undo a: tmux went away; clear it and run wisp workflow cancel %[1]s, "+
		"or wisp workflow cancel --abandon %[1]s to leave things as they are", run.DisplayID)
	if got.Reason != reason {
		t.Errorf("reason %q\nwant   %q", got.Reason, reason)
	}
}

// A Ctrl-C that also stops the activity it came during, as one sent to the
// terminal's whole process group stops a foreground teardown, is still a
// cancel: the activity's failure before the pivot undoes the run as
// cancelled, not failed. The signal comes in before the activity returns,
// though the engine may see the activity end first.
func TestACancelThatFailsTheActivityBeforeThePivotCancels(t *testing.T) {
	tp := &tape{}
	sig := make(chan Signal, 1)
	b := activity.Def{Kind: activity.Unchecked, Do: func(context.Context, activity.Call) (any, error) {
		sig <- Cancel
		return nil, errors.New("teardown command failed: signal: interrupt")
	}}
	r := newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{
		"a": tp.undoable("a"), "b": b, "p": tp.undoable("p"),
	}})
	plan := steps("a", "b", "p")
	plan.Pivot = "p"
	run := r.start("test", plan)

	got, err := r.executeSig(run.ID, sig)
	if !errors.Is(err, ErrCancelled) || got.State != Cancelled {
		t.Fatalf("Execute = %v, state %s; want cancelled", err, got.State)
	}
	if want := []string{"do a", "undo a"}; !reflect.DeepEqual(tp.did, want) {
		t.Errorf("did %q, want %q", tp.did, want)
	}
	if b := got.Activities[1]; b.State != activity.Failed || b.Error != "teardown command failed: signal: interrupt" {
		t.Errorf("b = %s (%q), want failed with its error", b.State, b.Error)
	}
	if want := "wisp: b failed: teardown command failed: signal: interrupt\n"; !strings.HasSuffix(r.out.String(), want) {
		t.Errorf("printed %q, want it to end %q", r.out.String(), want)
	}
}

// A Local activity's UndoFirst runs before its Undo, outside the undo's
// transaction, so it may take its time (a teardown script) without
// holding the store's write lock; one that fails parks the run there, and
// its Undo doesn't run.
func TestALocalUndoFirstRunsOutsideItsTransaction(t *testing.T) {
	for _, fails := range []bool{false, true} {
		tp := &tape{}
		var r *rig
		boom := errors.New("the database is still up")
		r = newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{
			"a": {Kind: activity.Local,
				Do: func(context.Context, activity.Call) (any, error) { tp.add("do a"); return nil, nil },
				UndoFirst: func(_ context.Context, c activity.Call) error {
					if c.Tx != nil {
						return errors.New("UndoFirst got a transaction")
					}
					// The store takes a write: no transaction holds it.
					if _, err := r.st.DB.Exec("INSERT INTO scratch (what) VALUES ('first')"); err != nil {
						return err
					}
					tp.add("first a")
					if fails {
						return boom
					}
					return nil
				},
				Undo: func(_ context.Context, c activity.Call) error { tp.add("undo a"); return nil }},
			"b": {Kind: activity.Local, Do: func(context.Context, activity.Call) (any, error) { return nil, errs.New(errs.Conflict, "b failed") }},
		}})
		r.sql("CREATE TABLE scratch (what TEXT)")
		run := r.start("test", steps("a", "b"))
		got, err := r.execute(run.ID)
		if !fails {
			if want := []string{"do a", "first a", "undo a"}; !reflect.DeepEqual(tp.did, want) || got.State != Failed {
				t.Errorf("did %q, run %s (%v); want %q, failed", tp.did, got.State, err, want)
			}
			continue
		}
		reason := fmt.Sprintf("couldn't undo a: the database is still up; clear it and run wisp workflow cancel %[1]s, "+
			"or wisp workflow cancel --abandon %[1]s to leave things as they are", run.DisplayID)
		if got.State != Parked || got.Reason != reason || errs.CodeOf(err) != errs.Parked {
			t.Errorf("run %s (%q), %v; want parked with %q", got.State, got.Reason, err, reason)
		}
		if want := []string{"do a", "first a"}; !reflect.DeepEqual(tp.did, want) {
			t.Errorf("did %q, want %q: no undo after UndoFirst failed", tp.did, want)
		}
	}
}

// An undo that fails with a *ReasonError parks the run with its reason as
// the workflow wrote it, ways out and all, and nothing added.
func TestAnUndoThatGivesItsReasonParksWithIt(t *testing.T) {
	r := newRig(t, Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{
		"a": {Kind: activity.Local,
			Do: func(context.Context, activity.Call) (any, error) { return nil, nil },
			UndoFirst: func(context.Context, activity.Call) error {
				return &ReasonError{Reason: "teardown failed: exit 1; wisp workflow show x"}
			},
			Undo: func(context.Context, activity.Call) error { return nil }},
		"b": {Kind: activity.Local, Do: func(context.Context, activity.Call) (any, error) { return nil, errs.New(errs.Conflict, "b failed") }},
	}})
	run := r.start("test", steps("a", "b"))
	got, err := r.execute(run.ID)
	if want := "teardown failed: exit 1; wisp workflow show x"; got.State != Parked || got.Reason != want || errs.CodeOf(err) != errs.Parked {
		t.Errorf("run %s (%q), %v; want parked with %q", got.State, got.Reason, err, want)
	}
}
