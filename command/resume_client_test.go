package command

import (
	"context"
	"errors"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"wisp/lib/common/errs"
	"wisp/lib/wire"
)

// endedAs is a watch that ends with the run in state, its end err (nil
// for none).
func endedAs(state string, err *wire.Error, lines ...wire.RunUpdate) func(int) ([]wire.RunUpdate, bool) {
	return func(int) ([]wire.RunUpdate, bool) {
		r := wire.Run{ID: started.ID, DisplayID: started.DisplayID, State: state}
		return append(lines, wire.RunUpdate{State: &r}, wire.RunUpdate{End: &wire.End{Error: err}}), false
	}
}

// metHolder is wispd's answer to a resume that met a run of workflow on
// task T cut short holding it: that run to follow, Again, saying so.
func metHolder(workflow string, undoing bool, lines ...string) wire.Started {
	s := started
	s.Following, s.Again, s.Undoing = true, true, undoing
	first := "wisp: finishing the " + workflow + " of T that was cut short (run rrrr1111)"
	if undoing {
		first = "wisp: finishing the undo of the " + workflow + " of T first (run rrrr1111)"
	}
	for _, l := range append([]string{first}, lines...) {
		s.Lines = append(s.Lines, wire.Line{Text: l, Stream: wire.StreamErr})
	}
	return s
}

// holderThen is a fake wispd whose first resume answer is h, the holder;
// the next starts the resume itself, which completes. The holder ends as
// holder says; its read gives it in state.
func holderThen(h wire.Started, workflow, state string, holder func(int) ([]wire.RunUpdate, bool)) *fakeWispd {
	f := &fakeWispd{resume: func(n int) (wire.Started, *wire.Error) {
		if n == 1 {
			return h, nil
		}
		return started, nil
	}}
	f.watch = func(n int) ([]wire.RunUpdate, bool) {
		if n == 1 {
			return holder(n)
		}
		return endedAs("completed", nil, wire.RunUpdate{Line: "wisp: resumed T", Stream: wire.StreamErr})(n)
	}
	f.run = func() wire.Run {
		if w, _ := f.counts(); w == 1 {
			return wire.Run{ID: started.ID, DisplayID: started.DisplayID, Workflow: workflow, Task: "T", State: state}
		}
		return wire.Run{ID: started.ID, DisplayID: started.DisplayID, Workflow: "resume", Task: "T", State: "completed"}
	}
	return f
}

// resumeWith resumes T with f as wispd, and gives what it said.
func resumeWith(t *testing.T, f *fakeWispd) (stderr string, stopped bool, err error) {
	t.Helper()
	c := clientOf(t, f)
	sigs := signals(t)
	_, stderr = captured(t, func() {
		_, stopped, err = resumeTask(context.Background(), c, wire.ResumeTask{RunCommand: runCommand(), TaskRef: wire.TaskRef{Ref: "T"}}, sigs)
	})
	return stderr, stopped, err
}

// A resume that meets a run cut short holding its task follows it, as
// wispd finishes it (F14), of any workflow, saying so; then it resumes the
// task.
func TestAMetHolderIsFollowedThenTheTaskResumed(t *testing.T) {
	for _, workflow := range []string{"archive", "migrate"} {
		f := holderThen(metHolder(workflow, false), workflow, "completed",
			endedAs("completed", nil, wire.RunUpdate{Line: "wisp: archived T", Stream: wire.StreamErr}))
		stderr, _, err := resumeWith(t, f)
		if err != nil {
			t.Errorf("%s: resume = %v, want nil once wispd finished it", workflow, err)
		}
		if want := "wisp: finishing the " + workflow + " of T that was cut short (run rrrr1111)\nwisp: archived T\nwisp: resumed T\n"; stderr != want {
			t.Errorf("%s: said %q, want %q", workflow, stderr, want)
		}
		if f.resumes != 2 {
			t.Errorf("%s: %d resumes asked, want 2: the holder's, then the task's", workflow, f.resumes)
		}
	}
}

// One cut short while it was undone finishes its undo in wispd: the run
// then ends cancelled or failed, which is the undo done, and the resume
// goes on.
func TestAMetUndoGoesOnOnceUndone(t *testing.T) {
	for state, end := range map[string]*wire.Error{
		"cancelled": {Code: string(errs.Conflict), Message: "cancelled: archive of T undone"},
		"failed":    {Code: string(errs.Internal), Message: "T: archive failed at stop: no tmux"},
	} {
		f := holderThen(metHolder("archive", true), "archive", state, endedAs(state, end))
		stderr, _, err := resumeWith(t, f)
		if err != nil {
			t.Errorf("%s: resume = %v, want nil once the undo ended it", state, err)
		}
		if want := "wisp: finishing the undo of the archive of T first (run rrrr1111)\nwisp: the archive of T is undone; going on\nwisp: resumed T\n"; stderr != want {
			t.Errorf("%s: said %q, want %q", state, stderr, want)
		}
	}
}

// A holder that parks again, or fails going forward, is the resume's
// error, with its own reason and code; the task isn't asked for again.
// So is an undo that parks.
func TestAMetHolderThatDoesntFinishIsTheError(t *testing.T) {
	parked := &wire.Error{Code: string(errs.Parked), Message: "T: archive parked at stop: an agent is working; wisp workflow show rrrr1111"}
	failed := &wire.Error{Code: string(errs.Conflict), Message: "T: archive failed at stop: the folder is gone"}
	for name, c := range map[string]struct {
		undoing bool
		state   string
		end     *wire.Error
	}{
		"parked going forward": {false, "parked", parked},
		"failed going forward": {false, "failed", failed},
		"cancelled by another": {false, "cancelled", &wire.Error{Code: string(errs.Conflict), Message: "cancelled: archive of T undone"}},
		"its undo parked":      {true, "parked", parked},
	} {
		f := holderThen(metHolder("archive", c.undoing), "archive", c.state, endedAs(c.state, c.end))
		_, _, err := resumeWith(t, f)
		if errs.CodeOf(err) != errs.Code(c.end.Code) || !strings.Contains(err.Error(), c.end.Message) {
			t.Errorf("%s: resume = %v, want the holder's own error %q", name, err, c.end.Message)
		}
		if f.resumes != 1 {
			t.Errorf("%s: %d resumes asked, want 1", name, f.resumes)
		}
	}
}

// wispd's refusal is the error, and nothing is watched.
func TestARefusedResumeIsTheError(t *testing.T) {
	refusal := &wire.Error{Code: string(errs.RefusedForAgent), Message: "agents can't resume a task: it restarts every agent in the task; ask the user"}
	f := &fakeWispd{resume: func(int) (wire.Started, *wire.Error) { return wire.Started{}, refusal }}
	stderr, _, err := resumeWith(t, f)
	if errs.CodeOf(err) != errs.RefusedForAgent || stderr != "" {
		t.Errorf("resume = %v, said %q; want the refusal, saying nothing", err, stderr)
	}
	if w, _ := f.counts(); w != 0 {
		t.Errorf("%d watches, want none", w)
	}
}

// A signal stops it following the holder: the run goes on in wispd, and
// the resume stops, saying nothing more.
func TestASignalStopsFollowingTheHolder(t *testing.T) {
	f := &fakeWispd{
		resume: func(int) (wire.Started, *wire.Error) { return metHolder("archive", false), nil },
		watch:  func(int) ([]wire.RunUpdate, bool) { return nil, true },
	}
	c := clientOf(t, f)
	sigs := signals(t)
	var err error
	var stopped bool
	_, stderr := captured(t, func() {
		done := make(chan error, 1)
		go func() {
			var e error
			_, stopped, e = resumeTask(context.Background(), c, wire.ResumeTask{RunCommand: runCommand(), TaskRef: wire.TaskRef{Ref: "T"}}, sigs)
			done <- e
		}()
		waitFor(t, "the holder watched", func() bool { w, _ := f.counts(); return w > 0 })
		sigs <- syscall.SIGTERM
		select {
		case err = <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("a signal didn't stop it")
		}
	})
	var e *errs.Error
	if !stopped || !errors.As(err, &e) || !e.Quiet || errs.CodeOf(err) != errs.Internal {
		t.Errorf("resume = stopped %v, %#v; want stopped, a quiet internal error: exit 1, saying nothing more", stopped, err)
	}
	if want := "wisp: finishing the archive of T that was cut short (run rrrr1111)\n"; stderr != want {
		t.Errorf("said %q, want only %q: nothing after the signal", stderr, want)
	}
	if _, cancels := f.counts(); cancels != 0 || f.resumes != 1 {
		t.Errorf("%d cancels, %d resumes; want none and one: it only follows", cancels, f.resumes)
	}
}

// A met run that waits its turn, as a migrate run waits for another's,
// says what wispd answered (wisp: waiting for wisp migrate) before its
// own lines.
func TestAMetRunThatWaitsItsTurnSaysSo(t *testing.T) {
	f := holderThen(metHolder("migrate", false, "wisp: waiting for wisp migrate"), "migrate", "completed",
		endedAs("completed", nil, wire.RunUpdate{Line: "wisp: moved T", Stream: wire.StreamErr}))
	stderr, _, err := resumeWith(t, f)
	if err != nil {
		t.Errorf("resume = %v, want nil", err)
	}
	if want := "wisp: finishing the migrate of T that was cut short (run rrrr1111)\nwisp: waiting for wisp migrate\nwisp: moved T\nwisp: resumed T\n"; stderr != want {
		t.Errorf("said %q, want %q", stderr, want)
	}
}

// restoreOf is a fake wispd whose restore plan is tasks, each restored by
// a run that waits, once a Ctrl-C has asked to cancel it, past its pivot,
// then completes with its session built.
func restoreOf(tasks ...string) *fakeWispd {
	f := &fakeWispd{
		plan:     &wire.RestorePlan{},
		resume:   func(int) (wire.Started, *wire.Error) { return started, nil },
		conflict: &wire.Error{Code: string(errs.Conflict), Message: "run rrrr1111 is past the point of no return"},
	}
	for _, name := range tasks {
		f.plan.Tasks = append(f.plan.Tasks, wire.RestoreTask{TaskID: "qid::task:" + name, Task: name})
	}
	f.watch = func(n int) ([]wire.RunUpdate, bool) {
		for _, cancels := f.counts(); cancels < 1; _, cancels = f.counts() {
			time.Sleep(time.Millisecond)
		}
		return endedAs("completed", nil)(n)
	}
	f.run = func() wire.Run {
		return wire.Run{ID: started.ID, DisplayID: started.DisplayID, Workflow: "resume", State: "completed",
			Result: []byte(`{"session":"T","built":true,"running":true}`)}
	}
	return f
}

// restoreWith runs wisp resume --all with f as wispd, attaching unless
// noAttach, and sends it sigs once its first task's run is watched, each
// after the first Ctrl-C has asked to cancel. It gives what it said,
// and the sessions it attached to.
func restoreWith(t *testing.T, f *fakeWispd, noAttach bool, sigs ...os.Signal) (stdout, stderr string, attached []string, err error) {
	t.Helper()
	c := clientOf(t, f)
	saved := attachTo
	attachTo = func(session string) error { attached = append(attached, session); return nil }
	t.Cleanup(func() { attachTo = saved })
	ch := make(chan os.Signal, 4)
	stdout, stderr = captured(t, func() {
		done := make(chan error, 1)
		go func() { done <- resumeAll(context.Background(), c, ch, noAttach) }()
		waitFor(t, "the first task watched", func() bool { w, _ := f.counts(); return w > 0 })
		for _, sig := range sigs {
			ch <- sig
			if sig == os.Interrupt { // the first asks to cancel; a second stops watching
				waitFor(t, "the cancel", func() bool { _, cancels := f.counts(); return cancels >= 1 })
			}
		}
		err = <-done
	})
	return stdout, stderr, attached, err
}

// heldRestoreOf is restoreOf whose run's watch holds until the client
// stops it.
func heldRestoreOf(tasks ...string) *fakeWispd {
	f := restoreOf(tasks...)
	f.watch = func(int) ([]wire.RunUpdate, bool) { return nil, true }
	return f
}

// endedStopped reports whether wisp resume --all ended as stopped: the
// summary first, on stdout, then the stopped line last, and a quiet exit 1.
func endedStopped(t *testing.T, stdout, stderr string, err error, summary string) {
	t.Helper()
	var e *errs.Error
	if !errors.As(err, &e) || !e.Quiet || errs.CodeOf(err) != errs.Internal || !strings.HasSuffix(stderr, "wisp: stopped; run wisp resume --all again to restore the rest\n") {
		t.Errorf("resume --all = %v, said %q; want it stopped, exit 1", err, stderr)
	}
	if want := "wisp: " + summary + "\n"; stdout != want {
		t.Errorf("printed %q, want %q: what it restored before it stopped", stdout, want)
	}
}

// Any stop during wisp resume --all ends it as stopped, during its last
// task too: a Ctrl-C, which finishes the task in hand; a second one, or a
// hang-up, which stops watching it. It says what it restored, then that
// it stopped, exits 1, and attaches to nothing (Ruling M10).
func TestAnyStopDuringTheLastTaskEndsTheRestoreStopped(t *testing.T) {
	for name, c := range map[string]struct {
		f       *fakeWispd
		sigs    []os.Signal
		summary string
	}{
		"a Ctrl-C":        {restoreOf("T"), []os.Signal{os.Interrupt}, "1 session, 0 agents resumed"},
		"a hang-up":       {heldRestoreOf("T"), []os.Signal{syscall.SIGHUP}, "0 sessions, 0 agents resumed"},
		"a second Ctrl-C": {heldRestoreOf("T"), []os.Signal{os.Interrupt, os.Interrupt}, "0 sessions, 0 agents resumed"},
	} {
		t.Run(name, func(t *testing.T) {
			stdout, stderr, attached, err := restoreWith(t, c.f, false, c.sigs...)
			endedStopped(t, stdout, stderr, err, c.summary)
			if len(attached) != 0 {
				t.Errorf("attached to %q, want nothing", attached)
			}
		})
	}
}

// A second Ctrl-C stops watching the task in hand, whose run goes on: the
// restore says so, and doesn't list the task as skipped.
func TestASecondCtrlCIsNotASkippedTask(t *testing.T) {
	stdout, stderr, _, err := restoreWith(t, heldRestoreOf("T", "U"), true, os.Interrupt, os.Interrupt)
	endedStopped(t, stdout, stderr, err, "0 sessions, 0 agents resumed")
	if strings.Contains(stdout, "skipped") {
		t.Errorf("printed %q, want T not skipped: its run goes on", stdout)
	}
	if !strings.Contains(stderr, "wisp: stopped watching; the run goes on: wisp workflow show rrrr1111\n") {
		t.Errorf("said %q, want where T's run goes on", stderr)
	}
}

// A Ctrl-C with tasks left stops the restore once the task in hand is
// done: it says what it restored, then that it stopped, and exits 1.
func TestAStoppedRestoreSaysWhatItRestored(t *testing.T) {
	f := restoreOf("T", "U")
	stdout, stderr, _, err := restoreWith(t, f, true, os.Interrupt)
	endedStopped(t, stdout, stderr, err, "1 session, 0 agents resumed")
	if f.resumes != 1 {
		t.Errorf("%d tasks asked for, want only the first", f.resumes)
	}
}
