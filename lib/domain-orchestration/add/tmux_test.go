package add

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-session/session"
	"wisp/lib/gateway/tmux"
)

// tmuxServer points tmux at a server of this test's own (tmux -L), which
// no other test or run shares, and ends it, and only it, when the test
// ends.
func tmuxServer(t *testing.T) {
	t.Helper()
	label := fmt.Sprintf("wisp-add-%d-%s", os.Getpid(), strings.ReplaceAll(t.Name(), "/", "-"))
	t.Setenv("WISP_TMUX_SOCKET", label)
	dir := os.Getenv("TMUX_TMPDIR")
	if dir == "" {
		dir = "/tmp"
	}
	t.Cleanup(func() {
		if err := tmux.KillServer(); err != nil && !errors.Is(err, tmux.ErrNoServer) {
			t.Errorf("ending the test's tmux server: %v", err)
		}
		_ = os.Remove(filepath.Join(dir, fmt.Sprintf("tmux-%d", os.Getuid()), label))
	})
}

// windowsOf are the names of a running session's windows, in order.
func windowsOf(t *testing.T, name string) []string {
	t.Helper()
	running, err := session.Running()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, w := range running[name] {
		out = append(out, w.Name)
	}
	return out
}

// failAtWindows fails the windows step after its Do opened the windows.
func failAtWindows(_, name string) error {
	if name == "windows" {
		return errs.New(errs.Conflict, "failpoint: add/windows found a conflict")
	}
	return nil
}

// A join's undo closes the new repo's windows, and only those: the task's
// session keeps running with what it had. An agent's undo of its own
// task's join may close them, as its task's agents added the repo.
func TestAJoinsUndoClosesOnlyItsWindows(t *testing.T) {
	for _, by := range []actor.Actor{asUser, {Kind: actor.Agent, Task: "P", Pane: "qid::pane:p"}} {
		t.Run(by.Kind, func(t *testing.T) {
			tmuxServer(t)
			r := newRig(t)
			r.f.tmux = true
			p := r.made(r.newTask("P", "backend"))
			if by.Kind == actor.Agent {
				by.TaskID = string(p.TaskID)
			}
			if got, want := windowsOf(t, "P"), []string{"agent", "backend:terminal"}; !slices.Equal(got, want) {
				t.Fatalf("P's windows = %q, want %q", got, want)
			}
			in := r.join(p, "frontend")
			in.Agent = by.Kind == actor.Agent
			r.fail = failAtWindows

			got, err := r.add(by, in)
			if errs.CodeOf(err) != errs.Conflict || got.State != run.Failed {
				t.Fatalf("add = %v, state %s, reason %q; want the failpoint's conflict, failed", err, got.State, got.Reason)
			}
			if got, want := windowsOf(t, "P"), []string{"agent", "backend:terminal"}; !slices.Equal(got, want) {
				t.Errorf("after the undo P's windows = %q, want %q: frontend's closed, the rest kept", got, want)
			}
			if a := got.Activities[len(got.Activities)-1]; a.Name != "windows" || a.State != activity.Undone {
				t.Errorf("windows is %s %s, want undone", a.Name, a.State)
			}
		})
	}
}

// A new task's undo stops the session tagged with the task's id, under
// the name you gave it since, and no other: a session that only has the
// task's name keeps running.
func TestANewTasksUndoStopsOnlyItsTaggedSession(t *testing.T) {
	tmuxServer(t)
	r := newRig(t)
	r.f.tmux = true
	in := r.newTask("X", "backend")
	r.f.during = func() {
		// wisp's session is X-2 now, as after you renamed it, and X is a
		// session of yours: the tags say which is which.
		if _, err := tmux.NewSession(tmux.NewSessionOptions{Name: "X-2", Window: "agent", Dir: t.TempDir(),
			Format: "#{window_id}", ID: string(in.TaskID)}); err != nil {
			t.Fatal(err)
		}
		if err := tmux.SetSessionOption("X", "@ws_session", ""); err != nil {
			t.Fatal(err)
		}
	}
	r.fail = failAtWindows

	got, err := r.add(asUser, in)
	if errs.CodeOf(err) != errs.Conflict || got.State != run.Failed {
		t.Fatalf("add = %v, state %s, reason %q; want the failpoint's conflict, failed", err, got.State, got.Reason)
	}
	if tmux.SessionExists("X-2") {
		t.Error("the session wisp made, renamed X-2, still runs")
	}
	if got, want := windowsOf(t, "X"), []string{"agent", "backend:terminal"}; !slices.Equal(got, want) {
		t.Errorf("your session X has windows %q, want %q: it keeps running, as it was", got, want)
	}
}

// With no session tagged with a new task, one that has the task's name
// may be anyone's: the windows' probe can't tell whether the failed step
// opened anything, so the undo parks there and stops nothing.
func TestANewTasksUndoParksOnASessionWithOnlyItsName(t *testing.T) {
	tmuxServer(t)
	r := newRig(t)
	r.f.tmux = true
	in := r.newTask("X", "backend")
	r.f.during = func() {
		// You end wisp's session and start one of your own called X.
		if err := tmux.KillSession("X"); err != nil {
			t.Fatal(err)
		}
		if _, err := tmux.NewSession(tmux.NewSessionOptions{Name: "X", Window: "mine", Dir: t.TempDir(), Format: "#{window_id}"}); err != nil {
			t.Fatal(err)
		}
	}
	r.fail = failAtWindows

	got, err := r.add(asUser, in)
	if errs.CodeOf(err) != errs.Parked || got.State != run.Parked || got.Reason != "couldn't tell whether windows happened" {
		t.Fatalf("add = %v, state %s, reason %q; want parked at windows", err, got.State, got.Reason)
	}
	if got, want := windowsOf(t, "X"), []string{"mine"}; !slices.Equal(got, want) {
		t.Errorf("your session X has windows %q, want %q: it keeps running", got, want)
	}
}
