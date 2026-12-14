package archive

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"wisp/lib/common/actor"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-session/session"
	"wisp/lib/gateway/tmux/tmuxtest"
)

// Each of the archive's steps checks the policy first, so with no caller
// it does nothing and says so.
func TestEveryArchiveStepChecksThePolicy(t *testing.T) {
	r := newRig(t)
	x := r.makeTask("X", "backend")
	s := Deps{Store: r.st}.steps()
	ctx := context.Background()
	for name, step := range map[string]func() error{
		"CaptureSnapshot": func() error { return s.CaptureSnapshot(ctx, x.id) },
		"Archived":        func() error { _, err := s.Archived(ctx, x.id); return err },
	} {
		if err := step(); !errors.Is(err, check.ErrNoCaller) {
			t.Errorf("%s with no caller = %v, want ErrNoCaller", name, err)
		}
	}
}

// Archived reads the task's worktrees as they are now: archived once every
// one is, and not once wisp resume brought the task back.
func TestArchivedReadsTheTaskAsItIsNow(t *testing.T) {
	r := newRig(t)
	x := r.makeTask("X", "backend", "frontend")
	s := Deps{Store: r.st}.steps()
	ctx := actor.With(context.Background(), asUser)
	for _, want := range []bool{true, false} {
		r.setArchived(x, want)
		if got, err := s.Archived(ctx, x.id); err != nil || got != want {
			t.Errorf("Archived with X archived %v = %v, %v", want, got, err)
		}
	}
}

// The archive's stop switches every terminal showing the task's session
// to another before it stops the session (F8), so none is detached, after
// the checks: the archive of the task, and that it is still archived.
func TestTheStopSwitchesEveryTerminalAwayFirst(t *testing.T) {
	r := newRig(t)
	tmuxServer(t)
	x := r.makeTask("X", "backend")
	openSession(t, "X", string(x.id))
	openSession(t, "keep", "")
	first, second := tmuxtest.Attach(t, "X"), tmuxtest.Attach(t, "X")
	if got, err := r.archive(asUser, x); err != nil || got.State != run.Completed {
		t.Fatalf("archive = %v, state %s; want completed", err, got.State)
	}
	if session.Tagged(x.id.Qid()) != "" {
		t.Error("X's session still runs")
	}
	for _, c := range []string{first, second} {
		if got := tmuxtest.Showing(c); got != "keep" {
			t.Errorf("terminal %s shows %q, want keep: switched away before the stop", c, got)
		}
	}
}

// A stop that finds the task brought back by wisp resume moves no
// terminal: the session is yours again.
func TestAStopFindingTheTaskResumedMovesNoTerminal(t *testing.T) {
	r := newRig(t)
	tmuxServer(t)
	x := r.makeTask("X", "backend")
	openSession(t, "X", string(x.id))
	openSession(t, "keep", "")
	client := tmuxtest.Attach(t, "X")
	r.f.resumed = true
	if got, err := r.archive(asUser, x); err == nil || got.State != run.Failed {
		t.Fatalf("archive = %v, state %s; want the conflict, failed", err, got.State)
	}
	if got := tmuxtest.Showing(client); got != "X" {
		t.Errorf("the terminal shows %q, want X still", got)
	}
}

// Once an archive completes, wherever it ran, it says how to bring the
// task back, on the run's stdout, as wisp archive said once its run
// ended.
func TestACompletedArchiveSaysHowToBringItBack(t *testing.T) {
	r := newRig(t)
	x := r.makeTask("X", "backend")
	got, err := r.archive(asUser, x)
	if err != nil {
		t.Fatal(err)
	}
	var out, stdout bytes.Buffer
	Workflow(Deps{Store: r.st}).Completed(context.Background(), r.st, got, &out, &stdout)
	if want := "wisp: archived X; wisp resume X brings it back\n"; stdout.String() != want || out.Len() != 0 {
		t.Errorf("stdout %q, stderr %q; want %q alone", stdout.String(), out.String(), want)
	}
}
