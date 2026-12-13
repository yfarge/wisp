package run

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"testing"

	"wisp/lib/common/errs"
	"wisp/lib/common/stdio"
	"wisp/lib/domain-platform-workflow/activity"
)

// An activity's lines and its programs' output go to the engine's
// writers, each stream to its own: its own lines through Call.Out and
// Call.Stdout, and a gateway's through its context (stdio).
func TestAnActivitysOutputGoesToTheEnginesWriters(t *testing.T) {
	w := Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{
		"say": checked(func(ctx context.Context, c activity.Call) (any, error) {
			fmt.Fprintln(c.Stdout, "call out")
			fmt.Fprintln(c.Out, "call err")
			fmt.Fprintln(stdio.Stdout(ctx), "ctx out")
			fmt.Fprintln(stdio.Stderr(ctx), "ctx err")
			return nil, nil
		}),
	}}
	r := newRig(t, w)
	var stdout bytes.Buffer
	r.o.Stdout = &stdout
	run := r.start("test", steps("say"))
	if _, err := r.execute(run.ID); err != nil {
		t.Fatal(err)
	}
	if got := stdout.String(); got != "call out\nctx out\n" {
		t.Errorf("stdout = %q", got)
	}
	if got := r.out.String(); got != "call err\nctx err\n" {
		t.Errorf("stderr = %q", got)
	}
}

// Its programs start with the run's environment when the engine has one
// (Options.Environ), and this process's when it hasn't.
func TestTheRunsEnvironmentReachesItsActivities(t *testing.T) {
	var saw []string
	w := Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{
		"look": checked(func(ctx context.Context, c activity.Call) (any, error) {
			saw = stdio.Env(ctx)
			return nil, nil
		}),
	}}
	r := newRig(t, w)
	r.o.Environ = []string{"PATH=/caller/bin", "X_FROM_SHELL=1"}
	run := r.start("test", steps("look"))
	if _, err := r.execute(run.ID); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(saw, r.o.Environ) {
		t.Errorf("the activity saw %v, want %v", saw, r.o.Environ)
	}
}

// Committed is called after each commit of a run the engine executes, so
// wispd can show the run's state and wake the dispatcher: each time, the
// run reads as committed.
func TestCommittedFollowsEachCommit(t *testing.T) {
	w := Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{
		"one": checked(nil),
		"two": {Kind: activity.Local, Do: func(context.Context, activity.Call) (any, error) { return nil, nil }},
	}}
	r := newRig(t, w)
	var seen []string
	r.o.Committed = func(id ID) {
		got := r.get(id)
		seen = append(seen, fmt.Sprintf("%s %v", got.State, states(got)))
	}
	run := r.start("test", steps("one", "two"))
	if _, err := r.execute(run.ID); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"running [pending pending]", // claimed
		"running [started pending]",
		"running [done pending]",
		"running [done done]",
		"completed [done done]",
	}
	if !slices.Equal(seen, want) {
		t.Errorf("Committed saw\n%v\nwant\n%v", seen, want)
	}
}

// EndErr is what Execute returned for a run that ended or parked, for one
// who wasn't there: wispd's watch of a run it didn't execute.
func TestEndErrIsWhatExecuteReturned(t *testing.T) {
	r := Run{DisplayID: "r-1", Workflow: "remove", Task: "feat-x", Activities: []activity.Row{{Seq: 1, Name: "stop"}}}
	for _, c := range []struct {
		state  State
		stored string
		want   string
		code   errs.Code
	}{
		{Completed, "", "", ""},
		{Running, "", "", ""},
		{Cancelled, "", "cancelled: remove of feat-x undone", errs.Internal},
		{Failed, "teardown failed", "teardown failed", errs.Internal},
		{Parked, "", "feat-x: remove parked at stop: it ran past; wisp workflow show r-1", errs.Parked},
	} {
		r.State, r.Error, r.Reason, r.ParkedSeq = c.state, c.stored, "it ran past", 1
		err := EndErr(r)
		switch {
		case c.want == "" && err != nil, c.want != "" && (err == nil || err.Error() != c.want || errs.CodeOf(err) != c.code):
			t.Errorf("EndErr of a %s run = %v (%s), want %q (%s)", c.state, err, errs.CodeOf(err), c.want, c.code)
		}
	}
	if err := EndErr(Run{State: Cancelled, Workflow: "w", Task: "t"}); !errors.Is(err, ErrCancelled) {
		t.Errorf("a cancelled run's EndErr = %v, want ErrCancelled in its chain", err)
	}
}

// When the engine's writers are files (the CLI's terminal), a gateway gets
// the files themselves, so the programs it runs write to the terminal, as
// they did before runs had writers: no pipe, so a tty, colours and git's
// progress, and nothing closed under a background child.
func TestAFileWriterReachesTheGatewaysAsTheFile(t *testing.T) {
	stdout, err := os.CreateTemp(t.TempDir(), "stdout")
	if err != nil {
		t.Fatal(err)
	}
	defer stdout.Close()
	stderr, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	defer stderr.Close()
	var gotOut, gotErr io.Writer
	w := Workflow{Name: "test", Version: 1, Activities: map[string]activity.Def{
		"look": checked(func(ctx context.Context, c activity.Call) (any, error) {
			gotOut, gotErr = stdio.Stdout(ctx), stdio.Stderr(ctx)
			return nil, nil
		}),
	}}
	r := newRig(t, w)
	r.o.Stdout, r.o.Out = stdout, stderr
	run := r.start("test", steps("look"))
	if _, err := r.execute(run.ID); err != nil {
		t.Fatal(err)
	}
	if gotOut != io.Writer(stdout) || gotErr != io.Writer(stderr) {
		t.Errorf("the gateways got %T and %T, want the files", gotOut, gotErr)
	}
}
