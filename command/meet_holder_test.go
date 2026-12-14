package command

import (
	"context"
	"errors"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"wisp/lib/client"
	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/gateway/process"
	"wisp/lib/wire"
)

// cutShort is a run of workflow on task T, as the fake wispd knows it
// (started), whose owner has stopped: interrupted.
func cutShort(workflow string) run.Run {
	return run.Run{ID: run.ID(started.ID), DisplayID: started.DisplayID, Workflow: workflow, Task: "T",
		Caller: actor.Actor{Kind: actor.User}, State: run.Running,
		Owner: run.Owner{PID: os.Getpid(), Started: "Thu Jan  1 00:00:00 1970"}}
}

// meetWith meets h with f as wispd, and gives what it said.
func meetWith(t *testing.T, f *fakeWispd, h run.Run) (stdout, stderr string, err error) {
	t.Helper()
	c := clientOf(t, f)
	signals(t)
	stdout, stderr = captured(t, func() {
		err = meetHolder(context.Background(), h, func(context.Context) (*client.Client, error) { return c, nil })
	})
	return stdout, stderr, err
}

// endedAs is a watch that ends with the run in state, its end err (nil
// for none).
func endedAs(state string, err *wire.Error, lines ...wire.RunUpdate) func(int) ([]wire.RunUpdate, bool) {
	return func(int) ([]wire.RunUpdate, bool) {
		r := wire.Run{ID: started.ID, DisplayID: started.DisplayID, State: state}
		return append(lines, wire.RunUpdate{State: &r}, wire.RunUpdate{End: &wire.End{Error: err}}), false
	}
}

// wisp resume meets a run cut short holding its task by having wispd
// finish it (F14), whoever started it, and follows it to its end, saying
// so; then it goes on. A run of any workflow: a migrate run's too.
func TestAnInterruptedHolderIsFinishedInWispd(t *testing.T) {
	for _, workflow := range []string{"archive", "migrate"} {
		f := &fakeWispd{
			watch: endedAs("completed", nil, wire.RunUpdate{Line: "wisp: archived T", Stream: wire.StreamErr}),
			run:   func() wire.Run { return wire.Run{ID: started.ID, DisplayID: started.DisplayID, State: "completed"} },
		}
		_, stderr, err := meetWith(t, f, cutShort(workflow))
		if err != nil {
			t.Errorf("%s: meetHolder = %v, want nil once wispd finished it", workflow, err)
		}
		if want := "wisp: finishing the " + workflow + " of T that was cut short (run rrrr1111)\nwisp: archived T\n"; stderr != want {
			t.Errorf("%s: said %q, want %q", workflow, stderr, want)
		}
		if f.meets != 1 || len(f.body.Env) == 0 {
			t.Errorf("%s: %d meets, with env %v; want one, with this command's environment, whose secret-named variables wispd fills in for the run's own caller", workflow, f.meets, f.body.Env)
		}
	}
}

// One cut short while it was undone finishes its undo in wispd: the run
// then ends cancelled, which is the undo done, and the command goes on.
func TestAnInterruptedUndoIsFinishedInWispd(t *testing.T) {
	cancelled := &wire.Error{Code: string(errs.Conflict), Message: "cancelled: archive of T undone"}
	f := &fakeWispd{
		watch: endedAs("cancelled", cancelled),
		run:   func() wire.Run { return wire.Run{ID: started.ID, DisplayID: started.DisplayID, State: "cancelled"} },
	}
	h := cutShort("archive")
	h.Undo = true
	_, stderr, err := meetWith(t, f, h)
	if err != nil {
		t.Errorf("meetHolder = %v, want nil once the undo ended it", err)
	}
	if want := "wisp: finishing the undo of the archive of T first (run rrrr1111)\nwisp: the archive of T is undone; going on\n"; stderr != want {
		t.Errorf("said %q, want %q", stderr, want)
	}
}

// A holder that parks again is the command's error.
func TestAHolderThatParksInWispdIsTheError(t *testing.T) {
	parked := &wire.Error{Code: string(errs.Parked), Message: "T: archive parked at stop: an agent is working; wisp workflow show rrrr1111"}
	f := &fakeWispd{
		watch: endedAs("parked", parked),
		run:   func() wire.Run { return wire.Run{ID: started.ID, DisplayID: started.DisplayID, State: "parked"} },
	}
	_, _, err := meetWith(t, f, cutShort("archive"))
	if errs.CodeOf(err) != errs.Parked || !strings.Contains(err.Error(), "parked at stop") {
		t.Errorf("meetHolder = %v, want the parked error", err)
	}
}

// wispd's refusal is the error, and nothing is watched.
func TestARefusedMeetIsTheError(t *testing.T) {
	f := &fakeWispd{refuse: &wire.Error{Code: string(errs.RefusedForAgent), Message: "agents can't resume a task: it restarts every agent in the task; ask the user"}}
	_, stderr, err := meetWith(t, f, cutShort("archive"))
	if errs.CodeOf(err) != errs.RefusedForAgent || stderr != "" {
		t.Errorf("meetHolder = %v, said %q; want the refusal, saying nothing", err, stderr)
	}
	if w, _ := f.counts(); w != 0 {
		t.Errorf("%d watches, want none", w)
	}
}

// A parked holder, or one a live process runs, is the error, as Start
// gives it; wispd isn't asked.
func TestAParkedOrBusyHolderIsTheError(t *testing.T) {
	asked := false
	wispd := func(context.Context) (*client.Client, error) { asked = true; return nil, errors.New("no wispd") }
	parked := cutShort("archive")
	parked.State, parked.Owner = run.Parked, run.Owner{}
	if err := meetHolder(context.Background(), parked, wispd); !errors.As(err, new(*run.ParkedError)) {
		t.Errorf("meetHolder of a parked run = %v, want a ParkedError", err)
	}
	at, err := process.Started(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	busy := cutShort("archive")
	busy.Owner = run.Owner{PID: os.Getpid(), Started: at} // this process: it runs
	if err := meetHolder(context.Background(), busy, wispd); !errors.As(err, new(*run.BusyError)) {
		t.Errorf("meetHolder of a live run = %v, want a BusyError", err)
	}
	if asked {
		t.Error("wispd was asked")
	}
}

// A signal stops it following: the run goes on in wispd.
func TestASignalStopsFollowingTheHolder(t *testing.T) {
	f := &fakeWispd{watch: func(int) ([]wire.RunUpdate, bool) { return nil, true }}
	c := clientOf(t, f)
	sigs := signals(t)
	var err error
	_, stderr := captured(t, func() {
		done := make(chan error, 1)
		go func() {
			done <- meetHolder(context.Background(), cutShort("archive"), func(context.Context) (*client.Client, error) { return c, nil })
		}()
		deadline := time.Now().Add(5 * time.Second)
		for w, _ := f.counts(); w == 0 && time.Now().Before(deadline); w, _ = f.counts() {
			time.Sleep(10 * time.Millisecond)
		}
		sigs <- syscall.SIGTERM
		select {
		case err = <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("a signal didn't stop it")
		}
	})
	var e *errs.Error
	if !errors.As(err, &e) || !e.Quiet || errs.CodeOf(err) != errs.Internal {
		t.Errorf("meetHolder = %#v, want a quiet internal error: exit 1, saying nothing more", err)
	}
	if want := "wisp: finishing the archive of T that was cut short (run rrrr1111)\n"; stderr != want {
		t.Errorf("said %q, want only %q: nothing after the signal", stderr, want)
	}
	if _, cancels := f.counts(); cancels != 0 {
		t.Errorf("%d cancels, want none: it only follows", cancels)
	}
}

// A met run that waits its turn, as a migrate run waits for another's,
// says what wispd answered (wisp: waiting for wisp migrate) before its
// own lines.
func TestAMetRunThatWaitsItsTurnSaysSo(t *testing.T) {
	f := &fakeWispd{
		meetLines: []wire.Line{{Text: "wisp: waiting for wisp migrate", Stream: wire.StreamErr}},
		watch:     endedAs("completed", nil, wire.RunUpdate{Line: "wisp: moved T", Stream: wire.StreamErr}),
		run:       func() wire.Run { return wire.Run{ID: started.ID, DisplayID: started.DisplayID, State: "completed"} },
	}
	_, stderr, err := meetWith(t, f, cutShort("migrate"))
	if err != nil {
		t.Errorf("meetHolder = %v, want nil", err)
	}
	if want := "wisp: finishing the migrate of T that was cut short (run rrrr1111)\nwisp: waiting for wisp migrate\nwisp: moved T\n"; stderr != want {
		t.Errorf("said %q, want %q", stderr, want)
	}
}
