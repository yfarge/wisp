//go:build wisptest

package run

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"wisp/lib/common/errs"
	"wisp/lib/common/probe"
	"wisp/lib/domain-platform-workflow/activity"
)

// Run with -tags wisptest. WISP_FAIL_ACTIVITY names a workflow (which may
// hold a slash) and an activity; other activities run as usual.
func TestTheFailpointComesFromTheEnvironment(t *testing.T) {
	ran := map[string]bool{}
	do := func(name string) func(context.Context, activity.Call) (any, error) {
		return func(context.Context, activity.Call) (any, error) { ran[name] = true; return nil, nil }
	}
	notYet := func(context.Context, activity.Call) (probe.Outcome, error) { return probe.NotHappened, nil }
	w := Workflow{Name: "test/steps", Version: 1, Activities: map[string]activity.Def{
		"one": {Kind: activity.Checked, Do: do("one"), Probe: notYet},
		"two": {Kind: activity.Local, Do: do("two")},
	}}

	t.Setenv(failVar, "test/steps/two=conflict")
	r := newRig(t, w)
	run := r.start("test/steps", steps("one", "two"))
	if _, err := r.execute(run.ID); errs.CodeOf(err) != errs.Conflict || !ran["one"] {
		t.Errorf("Execute = %v; want one done, then two's conflict", err)
	}

	t.Setenv(failVar, "test/steps/one=pause")
	r = newRig(t, w)
	run = r.start("test/steps", steps("one", "two"))
	paused := filepath.Join(filepath.Dir(r.st.Path), "paused-"+run.DisplayID)
	done := make(chan error, 1)
	go func() { _, err := r.execute(run.ID); done <- err }()
	deadline := time.Now().Add(5 * time.Second)
	for _, err := os.Stat(paused); errors.Is(err, os.ErrNotExist); _, err = os.Stat(paused) {
		if time.Now().After(deadline) {
			t.Fatal("the pause file never appeared")
		}
		time.Sleep(10 * time.Millisecond)
	}
	select {
	case err := <-done:
		t.Fatalf("Execute returned %v while paused", err)
	default:
	}
	if err := os.Remove(paused); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Errorf("Execute after the pause = %v, want completed", err)
	}
}

// A paused local activity would hold the database's write lock, so every
// other wisp would wait on it: pause is refused there.
func TestTheFailpointDoesntPauseALocalActivity(t *testing.T) {
	w := Workflow{Name: "test/steps", Version: 1, Activities: map[string]activity.Def{
		"local": {Kind: activity.Local, Do: func(context.Context, activity.Call) (any, error) { return nil, nil }},
	}}
	t.Setenv(failVar, "test/steps/local=pause")
	r := newRig(t, w)
	run := r.start("test/steps", steps("local"))
	_, err := r.execute(run.ID)
	const want = "failpoint: test/steps/local is a local activity: pausing it would hold the database's write lock; pause a checked or unchecked one"
	if err == nil || err.Error() != want {
		t.Errorf("Execute = %v, want %q", err, want)
	}
	if files, _ := filepath.Glob(filepath.Join(filepath.Dir(r.st.Path), "paused-*")); len(files) != 0 {
		t.Errorf("it paused: %v", files)
	}
}

// A WISP_FAIL_ACTIVITY with no = is a mistake in the test: every activity
// fails with an internal error saying so, rather than the run go on.
func TestAMalformedFailpointIsAnError(t *testing.T) {
	ran := false
	t.Setenv(failVar, "test/steps/one")
	r := newRig(t, Workflow{Name: "test/steps", Version: 1, Activities: map[string]activity.Def{
		"one": {Kind: activity.Local, Do: func(context.Context, activity.Call) (any, error) { ran = true; return nil, nil }},
	}})
	run := r.start("test/steps", steps("one"))
	_, err := r.execute(run.ID)
	want := failVar + "=test/steps/one: want <workflow>/<activity>=<fail|conflict|pause|die>"
	if errs.CodeOf(err) != errs.Internal || err.Error() != want {
		t.Errorf("Execute = %v (ran %v), want the internal error %q", err, ran, want)
	}
}

// In wispd the failpoint is the run's caller's (Options.Environ), not
// wispd's own.
func TestTheFailpointComesFromTheRunsEnvironment(t *testing.T) {
	w := Workflow{Name: "test/steps", Version: 1, Activities: map[string]activity.Def{
		"one": {Kind: activity.Checked, Do: func(context.Context, activity.Call) (any, error) { return nil, nil },
			Probe: func(context.Context, activity.Call) (probe.Outcome, error) { return probe.NotHappened, nil }},
	}}
	t.Setenv(failVar, "test/steps/one=fail") // this process's, which a run with its own environment ignores
	r := newRig(t, w)
	r.o.Environ = []string{"PATH=/bin", failVar + "=test/steps/one=conflict"}
	run := r.start("test/steps", steps("one"))
	if _, err := r.execute(run.ID); errs.CodeOf(err) != errs.Conflict {
		t.Errorf("Execute = %v, want the run's failpoint's conflict", err)
	}
}
