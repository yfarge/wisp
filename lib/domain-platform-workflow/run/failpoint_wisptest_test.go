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
	"wisp/lib/domain-platform-workflow/activity"
)

// Run with -tags wisptest. WISP_FAIL_ACTIVITY names a workflow (which may
// hold a slash) and an activity; other activities run as usual.
func TestTheFailpointComesFromTheEnvironment(t *testing.T) {
	ran := map[string]bool{}
	do := func(name string) func(context.Context, activity.Call) (any, error) {
		return func(context.Context, activity.Call) (any, error) { ran[name] = true; return nil, nil }
	}
	w := Workflow{Name: "test/steps", Version: 1, Activities: map[string]activity.Def{
		"one": {Kind: activity.Local, Do: do("one")},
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
