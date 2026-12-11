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
	"wisp/lib/domain-worktree/worktree"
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
	want := "couldn't tell whether windows happened: a session named X runs, but it isn't tagged with X's id " +
		"(it failed: failpoint: add/windows found a conflict); clear it and run wisp workflow cancel " + got.DisplayID +
		", or wisp workflow cancel --abandon " + got.DisplayID + " to leave things as they are"
	if errs.CodeOf(err) != errs.Parked || got.State != run.Parked || got.Reason != want {
		t.Fatalf("add = %v, state %s, reason %q; want parked at windows with %q", err, got.State, got.Reason, want)
	}
	if got, want := windowsOf(t, "X"), []string{"mine"}; !slices.Equal(got, want) {
		t.Errorf("your session X has windows %q, want %q: it keeps running", got, want)
	}
}

// archiveMeanwhile is you archiving the task p, made by an earlier add,
// once an add to it is planned: its worktrees are archived and its
// session stopped.
func (r *rig) archiveMeanwhile(p Input) {
	r.t.Helper()
	if err := worktree.SetArchived(r.st.DB, worktreeIDs(p), true); err != nil {
		r.t.Fatal(err)
	}
	if err := tmux.KillSession(p.Name); err != nil {
		r.t.Fatal(err)
	}
}

// archived reports whether the worktree id is archived.
func (r *rig) archived(id worktree.ID) bool {
	r.t.Helper()
	return r.count("SELECT archived FROM worktree WHERE id = ?", string(id)) == 1
}

func failAt(step string) func(_, name string) error {
	return func(_, name string) error {
		if name == step {
			return errs.New(errs.Conflict, "failpoint: add/%s found a conflict", step)
		}
		return nil
	}
}

// Your add to a task whose session stopped while it ran (you archived
// it) brings the task back, as resume does, and opens the new repo's
// windows in it. Undone, it stops the session again and archives the
// task again, as it found it.
func TestYourJoinToATaskStoppedMeanwhileBringsItBack(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprintf("undone %t", fail), func(t *testing.T) {
			tmuxServer(t)
			r := newRig(t)
			r.f.tmux = true
			p := r.made(r.newTask("P", "backend"))
			in := r.join(p, "frontend")
			in.Repos[0].HasSetup = true
			r.archiveMeanwhile(p)
			if fail {
				r.fail = failAt("setup_window:frontend")
			}

			got, err := r.add(asUser, in)
			backend := p.Repos[0].WorktreeID
			if fail {
				if errs.CodeOf(err) != errs.Conflict || got.State != run.Failed {
					t.Fatalf("add = %v, state %s, reason %q; want the failpoint's conflict, failed", err, got.State, got.Reason)
				}
				if name := session.Tagged(p.TaskID.Qid()); name != "" {
					t.Errorf("P's session %s still runs, want it stopped again", name)
				}
				if !r.archived(backend) {
					t.Error("P's backend isn't archived, want it archived again")
				}
				return
			}
			if err != nil || got.State != run.Completed {
				t.Fatalf("add = %v, state %s; want completed", err, got.State)
			}
			if !slices.Contains(r.f.calls, "resume as user") {
				t.Errorf("calls %q, want P resumed", r.f.calls)
			}
			if got, want := windowsOf(t, "P"), []string{"agent", "frontend:terminal"}; !slices.Equal(got, want) {
				t.Errorf("P's windows = %q, want %q", got, want)
			}
			if r.archived(backend) {
				t.Error("P's backend is still archived")
			}
			if res, err := ResultOf(got); err != nil || res.KeptStopped {
				t.Errorf("ResultOf = %+v, %v; want the task not kept stopped", res, err)
			}
		})
	}
}

// An agent's add to its task whose session stopped while it ran keeps the
// task stopped, as keep_stopped does: no windows, no setup window, and the
// new worktree archived with the task. Undone, nothing is left of it, and
// the task stays archived.
func TestAnAgentsJoinToATaskStoppedMeanwhileKeepsItStopped(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprintf("undone %t", fail), func(t *testing.T) {
			tmuxServer(t)
			r := newRig(t)
			r.f.tmux = true
			p := r.made(r.newTask("P", "backend"))
			by := actor.Actor{Kind: actor.Agent, Task: "P", TaskID: string(p.TaskID), Pane: "qid::pane:p"}
			in := r.join(p, "frontend")
			in.Agent = true
			in.Repos[0].HasSetup = true
			r.archiveMeanwhile(p)
			if fail {
				r.fail = failAt("setup_window:frontend")
			}
			before := len(r.f.calls)

			got, err := r.add(by, in)
			if fail {
				if errs.CodeOf(err) != errs.Conflict || got.State != run.Failed {
					t.Fatalf("add = %v, state %s, reason %q; want the failpoint's conflict, failed", err, got.State, got.Reason)
				}
				for _, a := range got.Activities {
					if a.Name == "windows" && a.State != activity.Undone {
						t.Errorf("windows is %s, want undone", a.State)
					}
				}
			} else {
				if err != nil || got.State != run.Completed {
					t.Fatalf("add = %v, state %s; want completed", err, got.State)
				}
				if !r.archived(in.Repos[0].WorktreeID) {
					t.Error("the new worktree isn't archived with the task")
				}
				if res, err := ResultOf(got); err != nil || !res.KeptStopped || !res.Archived {
					t.Errorf("ResultOf = %+v, %v; want kept stopped, archived", res, err)
				}
			}
			for _, c := range r.f.calls[before:] {
				if strings.HasPrefix(c, "open") || strings.HasPrefix(c, "resume") {
					t.Errorf("the agent's add called %q: it brought the task back or opened windows", c)
				}
			}
			if name := session.Tagged(p.TaskID.Qid()); name != "" || tmux.SessionExists("P") {
				t.Errorf("P's session runs (%q), want it kept stopped", name)
			}
			if !r.archived(p.Repos[0].WorktreeID) {
				t.Error("P's backend isn't archived")
			}
		})
	}
}

// stoppedJoin is your add of frontend to P, made by an earlier add, whose
// session is stopped and which is archived when the add is planned: its
// plan has the resume step.
func (r *rig) stoppedJoin() (p, in Input) {
	r.t.Helper()
	r.f.tmux = true
	p = r.made(r.newTask("P", "backend"))
	in = r.join(p, "frontend")
	in.Running = false
	r.archiveMeanwhile(p)
	return p, in
}

// resumeYourself is you bringing P back yourself, as wisp resume does:
// unarchived, its session running, tagged.
func (r *rig) resumeYourself(p Input) {
	r.t.Helper()
	if err := worktree.SetArchived(r.st.DB, worktreeIDs(p), false); err != nil {
		r.t.Fatal(err)
	}
	if _, err := tmux.NewSession(tmux.NewSessionOptions{Name: p.Name, Window: "mine", Dir: "/", Format: "#{window_id}",
		ID: string(p.TaskID)}); err != nil {
		r.t.Fatal(err)
	}
}

// Your add to a stopped task resumes it, and its undo stops the session
// again and archives the task again, as the add found it.
func TestTheUndoOfYourAddToAStoppedTaskStopsItAgain(t *testing.T) {
	tmuxServer(t)
	r := newRig(t)
	p, in := r.stoppedJoin()
	r.fail = failAt("windows")

	got, err := r.add(asUser, in)
	if errs.CodeOf(err) != errs.Conflict || got.State != run.Failed {
		t.Fatalf("add = %v, state %s, reason %q; want the failpoint's conflict, failed", err, got.State, got.Reason)
	}
	if !slices.Contains(r.f.calls, "resume as user") {
		t.Fatalf("calls %q, want P resumed", r.f.calls)
	}
	if name := session.Tagged(p.TaskID.Qid()); name != "" {
		t.Errorf("P's session %s still runs, want it stopped again", name)
	}
	if !r.archived(p.Repos[0].WorktreeID) {
		t.Error("P's backend isn't archived, want it archived again")
	}
}

// When you resume the task yourself before the add's resume step, the step
// starts nothing, and its undo leaves your session running and the task
// unarchived.
func TestTheUndoOfYourAddKeepsASessionYouResumed(t *testing.T) {
	tmuxServer(t)
	r := newRig(t)
	p, in := r.stoppedJoin()
	r.fail = func(_, name string) error {
		switch name {
		case "settings":
			r.resumeYourself(p)
		case "windows":
			return errs.New(errs.Conflict, "failpoint: add/windows found a conflict")
		}
		return nil
	}

	got, err := r.add(asUser, in)
	if errs.CodeOf(err) != errs.Conflict || got.State != run.Failed {
		t.Fatalf("add = %v, state %s, reason %q; want the failpoint's conflict, failed", err, got.State, got.Reason)
	}
	if got, want := windowsOf(t, "P"), []string{"mine"}; !slices.Equal(got, want) {
		t.Errorf("P's windows = %q, want %q: your session kept, the add's windows closed", got, want)
	}
	if r.archived(p.Repos[0].WorktreeID) {
		t.Error("P's backend is archived again; you had brought it back")
	}
}

// When you resume the task yourself after an add found it stopped, while
// its windows step resumes it, that step starts nothing: its undo closes
// only the new repo's windows, and leaves your session running.
func TestTheWindowsUndoKeepsASessionYouResumedMeanwhile(t *testing.T) {
	tmuxServer(t)
	r := newRig(t)
	r.f.tmux = true
	p := r.made(r.newTask("P", "backend"))
	in := r.join(p, "frontend")
	r.archiveMeanwhile(p)
	r.f.resuming = func() { r.resumeYourself(p) }
	r.fail = failAt("windows")

	got, err := r.add(asUser, in)

	if errs.CodeOf(err) != errs.Conflict || got.State != run.Failed {
		t.Fatalf("add = %v, state %s, reason %q; want the failpoint's conflict, failed", err, got.State, got.Reason)
	}
	if got, want := windowsOf(t, "P"), []string{"mine"}; !slices.Equal(got, want) {
		t.Errorf("P's windows = %q, want %q: your session kept, the add's windows closed", got, want)
	}
	if r.archived(p.Repos[0].WorktreeID) {
		t.Error("P's backend is archived again; you had brought it back")
	}
}

// A new task's windows step that failed part way, its session made with
// some of the repos' windows and not all, happened as far as its undo
// goes: the session tagged with the new task is this run's alone, so the
// undo stops it, and doesn't park.
func TestANewTasksUndoStopsItsSessionOpenedPartWay(t *testing.T) {
	tmuxServer(t)
	r := newRig(t)
	r.f.tmux = true
	in := r.newTask("X", "backend", "frontend")
	r.f.during = func() {
		running, err := session.Running()
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range running["X"] {
			if w.Name == "frontend:terminal" {
				if err := tmux.KillWindow(w.ID); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	r.fail = failAt("windows")

	got, err := r.add(asUser, in)
	if errs.CodeOf(err) != errs.Conflict || got.State != run.Failed {
		t.Fatalf("add = %v, state %s, reason %q; want the failpoint's conflict, failed", err, got.State, got.Reason)
	}
	if name := session.Tagged(in.TaskID.Qid()); name != "" {
		t.Errorf("X's session %s still runs, want it stopped", name)
	}
}
