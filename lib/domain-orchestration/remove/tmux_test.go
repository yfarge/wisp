package remove

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"wisp/lib/common/qid"

	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/probe"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-session/session"
	"wisp/lib/gateway/tmux"
	"wisp/lib/gateway/tmux/tmuxtest"
)

// tmuxServer points tmux at a server of this test's own (tmux -L), which
// no other test or run shares, and ends it, and only it, when the test
// ends. The fakes then make their windows real.
func tmuxServer(t *testing.T, r *rig) {
	t.Helper()
	label := fmt.Sprintf("wisp-remove-%d-%s", os.Getpid(), strings.ReplaceAll(t.Name(), "/", "-"))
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
	r.f.tmux = true
}

// socketOf is the socket of the tmux server target is in.
func socketOf(t *testing.T, target string) string {
	t.Helper()
	out, err := tmux.DisplayMessage(target, "#{socket_path}")
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(out)
}

// openSession starts m's session as wisp add does: named after it, tagged
// with its id, with an agent window and a repo:terminal window per repo.
func (r *rig) openSession(m made) {
	r.t.Helper()
	if _, err := tmux.NewSession(tmux.NewSessionOptions{Name: m.name, Window: "agent", Dir: m.folder,
		Format: "#{window_id}", ID: string(m.id)}); err != nil {
		r.t.Fatal(err)
	}
	for repo, w := range m.worktrees {
		if _, err := tmux.NewWindow(m.name, repo+":terminal", w.Path, "#{window_id}"); err != nil {
			r.t.Fatal(err)
		}
	}
}

// windowsOf are the names of a running session's windows, sorted.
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
	slices.Sort(out)
	return out
}

// The whole task going stops its session, the one tagged with its id,
// after a snapshot of it.
func TestRemovingATaskStopsItsSession(t *testing.T) {
	r := newRig(t)
	tmuxServer(t, r)
	x := r.makeTask("X", "backend")
	r.openSession(x)
	in := r.input(x, "backend")
	in.Running = true

	got, err := r.remove(asUser, in)
	if err != nil || got.State != run.Completed {
		t.Fatalf("remove = %v, state %s; want completed", err, got.State)
	}
	if session.Tagged(x.id.Qid()) != "" {
		t.Error("X's session still runs")
	}
	if want := []string{"snapshot as user", "purge as user"}; !reflect.DeepEqual(r.f.called(), want) {
		t.Errorf("steps called %q, want %q", r.f.called(), want)
	}
}

// Removing one worktree of two closes that repo's windows, and only
// those: the session goes on with the rest, and takes no snapshot.
func TestRemovingOneWorktreeClosesOnlyItsWindows(t *testing.T) {
	r := newRig(t)
	tmuxServer(t, r)
	x := r.makeTask("X", "backend", "frontend")
	r.openSession(x)
	in := r.input(x, "frontend")
	in.Running = true

	got, err := r.remove(asUser, in)
	if err != nil || got.State != run.Completed {
		t.Fatalf("remove = %v, state %s; want completed", err, got.State)
	}
	if want := []string{"agent", "backend:terminal"}; !reflect.DeepEqual(windowsOf(t, "X"), want) {
		t.Errorf("X's windows %q, want %q", windowsOf(t, "X"), want)
	}
	if want := []string{"purge as user"}; !reflect.DeepEqual(r.f.called(), want) {
		t.Errorf("steps called %q, want %q", r.f.called(), want)
	}
}

// A session that only has the task's name may not be wisp's: the remove
// stops only the one tagged with the task's id, never one by its name.
func TestRemovingATaskLeavesASessionWithOnlyItsName(t *testing.T) {
	r := newRig(t)
	tmuxServer(t, r)
	x := r.makeTask("X", "backend")
	if _, err := tmux.NewSession(tmux.NewSessionOptions{Name: "X", Window: "mine", Dir: "/", Format: "#{window_id}"}); err != nil {
		t.Fatal(err)
	}
	in := r.input(x, "backend")

	got, err := r.remove(asUser, in)
	if err != nil || got.State != run.Completed {
		t.Fatalf("remove = %v, state %s; want completed", err, got.State)
	}
	if want := []string{"mine"}; !reflect.DeepEqual(windowsOf(t, "X"), want) {
		t.Errorf("the session named X has %q, want it left running with %q", windowsOf(t, "X"), want)
	}
}

// Ctrl-C before the pivot undoes the run: the session the stop ended
// comes back, and every worktree is where it was.
func TestCancelBeforeTheTrashBringsTheSessionBack(t *testing.T) {
	r := newRig(t)
	tmuxServer(t, r)
	x := r.makeTask("X", "backend", "frontend")
	r.openSession(x)
	in := r.input(x, "backend", "frontend")
	in.Running = true
	r.fail = func(_, name string) error {
		if name == "stop" {
			r.sig <- run.Cancel // Ctrl-C as the trash is about to start
		}
		return nil
	}

	got, err := r.remove(asUser, in)
	if !errors.Is(err, run.ErrCancelled) || got.State != run.Cancelled {
		t.Fatalf("remove = %v, state %s; want cancelled", err, got.State)
	}
	if want := []string{"snapshot as user", "resume as user"}; !reflect.DeepEqual(r.f.called(), want) {
		t.Errorf("steps called %q, want %q", r.f.called(), want)
	}
	if session.Tagged(x.id.Qid()) == "" {
		t.Error("X's session didn't come back")
	}
	r.kept(x, "backend", "frontend")
	if len(r.trashed()) != 0 {
		t.Errorf("the trash holds %q", r.trashed())
	}
}

// A cancel of one worktree's remove opens its windows again.
func TestCancelBeforeTheTrashOpensTheWindowsAgain(t *testing.T) {
	r := newRig(t)
	tmuxServer(t, r)
	x := r.makeTask("X", "backend", "frontend")
	r.openSession(x)
	in := r.input(x, "frontend")
	in.Running = true
	r.fail = func(_, name string) error {
		if name == "stop" {
			r.sig <- run.Cancel
		}
		return nil
	}

	got, err := r.remove(asUser, in)
	if !errors.Is(err, run.ErrCancelled) || got.State != run.Cancelled {
		t.Fatalf("remove = %v, state %s; want cancelled", err, got.State)
	}
	if want := []string{"agent", "backend:terminal", "frontend:terminal"}; !reflect.DeepEqual(windowsOf(t, "X"), want) {
		t.Errorf("X's windows %q, want %q", windowsOf(t, "X"), want)
	}
	if want := []string{"open frontend windows as user"}; !reflect.DeepEqual(r.f.called(), want) {
		t.Errorf("steps called %q, want %q", r.f.called(), want)
	}
	r.kept(x, "backend", "frontend")
}

// Work done in a worktree after wisp remove checked it is found again at
// the pivot: the trash refuses it, and the run is undone, not parked.
func TestTheTrashFindingNewWorkIsUndone(t *testing.T) {
	r := newRig(t)
	tmuxServer(t, r)
	x := r.makeTask("X", "backend")
	r.openSession(x)
	in := r.input(x, "backend")
	in.Running = true
	notes := filepath.Join(x.worktrees["backend"].Path, "notes.txt")
	r.fail = func(_, name string) error {
		if name == "stop" {
			write(t, notes, "mine")
		}
		return nil
	}

	got, err := r.remove(asUser, in)
	testUndoneByTheTrash(t, r, x, got, err)
	if !exists(notes) {
		t.Error("the new work is gone")
	}
}

// Ruling: a teardown that writes into the worktree leaves work the trash
// won't throw away: a remove that isn't forced ends with a conflict,
// keeps the worktree, and brings the session back.
func TestATeardownThatWritesInTheWorktreeEndsInAConflict(t *testing.T) {
	r := newRig(t)
	tmuxServer(t, r)
	x := r.makeTask("X", "backend")
	r.openSession(x)
	in := r.input(x, "backend")
	in.Running = true
	in.Targets[0].Teardown = []string{"echo dump > teardown.out"}

	got, err := r.remove(asUser, in)
	testUndoneByTheTrash(t, r, x, got, err)
	if !exists(filepath.Join(x.worktrees["backend"].Path, "teardown.out")) {
		t.Error("teardown's file is gone")
	}
	if !strings.Contains(r.out.String(), "wisp: teardown ran in X/backend; wisp setup X sets it up again") {
		t.Errorf("the engine's lines %q don't say teardown ran", r.out.String())
	}
}

func testUndoneByTheTrash(t *testing.T, r *rig, x made, got run.Run, err error) {
	t.Helper()
	if errs.CodeOf(err) != errs.Conflict || got.State != run.Failed || !strings.Contains(err.Error(), "X/backend has 1 uncommitted change") {
		t.Fatalf("remove = %v, state %s; want the trash's conflict, failed", err, got.State)
	}
	for _, a := range got.Activities {
		if a.Name == "trash:backend" && a.State != activity.Failed {
			t.Errorf("trash:backend is %s, want failed", a.State)
		}
	}
	if want := []string{"snapshot as user", "resume as user"}; !reflect.DeepEqual(r.f.called(), want) {
		t.Errorf("steps called %q, want %q", r.f.called(), want)
	}
	if session.Tagged(x.id.Qid()) == "" {
		t.Error("X's session didn't come back")
	}
	r.kept(x, "backend")
	if len(r.trashed()) != 0 {
		t.Errorf("the trash holds %q", r.trashed())
	}
}

// A cancel opens only the windows stop closed: a repo whose windows you
// had closed already stays without them.
func TestCancelOpensOnlyTheWindowsTheStopClosed(t *testing.T) {
	r := newRig(t)
	tmuxServer(t, r)
	x := r.makeTask("X", "backend", "frontend")
	if _, err := tmux.NewSession(tmux.NewSessionOptions{Name: "X", Window: "agent", Dir: x.folder,
		Format: "#{window_id}", ID: string(x.id)}); err != nil {
		t.Fatal(err)
	}
	in := r.input(x, "frontend")
	in.Running = true
	r.fail = func(_, name string) error {
		if name == "stop" {
			r.sig <- run.Cancel
		}
		return nil
	}

	got, err := r.remove(asUser, in)
	if !errors.Is(err, run.ErrCancelled) || got.State != run.Cancelled {
		t.Fatalf("remove = %v, state %s; want cancelled", err, got.State)
	}
	if want := []string{"agent"}; !reflect.DeepEqual(windowsOf(t, "X"), want) {
		t.Errorf("X's windows %q, want %q", windowsOf(t, "X"), want)
	}
	if len(r.f.called()) != 0 {
		t.Errorf("steps called %q, want none", r.f.called())
	}
}

// New work in any repo, not only the first, is a conflict at the pivot:
// a teardown that writes into frontend's worktree undoes the whole
// remove, so neither worktree is trashed and the session comes back.
func TestATeardownThatWritesInASecondRepoUndoesTheRemove(t *testing.T) {
	r := newRig(t)
	tmuxServer(t, r)
	x := r.makeTask("X", "backend", "frontend")
	r.openSession(x)
	in := r.input(x, "backend", "frontend")
	in.Running = true
	in.Targets[1].Teardown = []string{"echo dump > teardown.out"}

	got, err := r.remove(asUser, in)
	if errs.CodeOf(err) != errs.Conflict || got.State != run.Failed || !strings.Contains(err.Error(), "X/frontend has 1 uncommitted change") {
		t.Fatalf("remove = %v, state %s; want frontend's conflict, failed", err, got.State)
	}
	if want := []string{"snapshot as user", "resume as user"}; !reflect.DeepEqual(r.f.called(), want) {
		t.Errorf("steps called %q, want %q", r.f.called(), want)
	}
	if session.Tagged(x.id.Qid()) == "" {
		t.Error("X's session didn't come back")
	}
	r.kept(x, "backend", "frontend")
	if len(r.trashed()) != 0 {
		t.Errorf("the trash holds %q", r.trashed())
	}
	if !exists(filepath.Join(x.worktrees["frontend"].Path, "teardown.out")) {
		t.Error("teardown's file is gone")
	}
}

// failingTmux puts a tmux first on PATH that fails as a broken server
// would, with an error that isn't "no server running".
func failingTmux(t *testing.T) {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte("#!/bin/sh\necho 'lost server' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// A tmux error isn't "no session": stop fails on it rather than report
// the session stopped, and its probe can't tell, rather than say it
// happened. Whether the task goes or stays.
func TestStopFailsOnATmuxError(t *testing.T) {
	r := newRig(t)
	x := r.makeTask("X", "backend", "frontend")
	failingTmux(t)
	for _, in := range []Input{r.input(x, "backend", "frontend"), r.input(x, "frontend")} {
		args, err := json.Marshal(stepArgs{In: in})
		if err != nil {
			t.Fatal(err)
		}
		c := activity.Call{Args: args, Outputs: map[string]json.RawMessage{}, Out: &r.out, Stdout: io.Discard}
		d := stop(r.f.steps())
		if _, err := d.Do(actor.With(context.Background(), asUser), c); err == nil || !strings.Contains(err.Error(), "lost server") {
			t.Errorf("task goes %v: stop = %v, want tmux's error", in.TaskGoes, err)
		}
		if outcome, err := d.Probe(context.Background(), c); outcome != probe.Unknown || err == nil || !strings.Contains(err.Error(), "lost server") {
			t.Errorf("task goes %v: stop's probe = %v, %v; want unknown with tmux's error", in.TaskGoes, outcome, err)
		}
	}
	if len(r.f.called()) != 0 {
		t.Errorf("steps called %q, want none", r.f.called())
	}
}

// A remove parked after stop, by a second Ctrl-C or a hang-up, may find
// the session running again when it goes on: you brought it back by hand
// (wisp resume doesn't take the task's lock). The pivot checks first, so
// the worktrees aren't trashed under its agents: a conflict, which undoes
// the run, and every worktree stays.
func TestTheTrashFindsTheSessionRunningAgain(t *testing.T) {
	r := newRig(t)
	tmuxServer(t, r)
	x := r.makeTask("X", "backend", "frontend")
	r.openSession(x)
	in := r.input(x, "backend", "frontend")
	in.Running = true
	in.Force = true // it is checked whether or not the remove is forced

	parked := r.parkAfterStop(in)
	if session.Tagged(x.id.Qid()) != "" {
		t.Fatal("stop left X's session running")
	}
	r.openSession(x) // wisp resume X, by hand

	got, err := r.engine().Execute(context.Background(), parked.ID, r.sig)
	if errs.CodeOf(err) != errs.Conflict || got.State != run.Failed ||
		err.Error() != "X's session runs again; run wisp remove X again" {
		t.Fatalf("resume = %v, state %s; want the pivot's conflict, failed", err, got.State)
	}
	r.kept(x, "backend", "frontend")
	if len(r.trashed()) != 0 {
		t.Errorf("the trash holds %q", r.trashed())
	}
	if session.Tagged(x.id.Qid()) == "" {
		t.Error("X's session stopped")
	}
}

// When the task stays, the pivot checks the repos' windows: one opened
// again since stop closed it is a conflict too.
func TestTheTrashFindsTheReposWindowsOpenAgain(t *testing.T) {
	r := newRig(t)
	tmuxServer(t, r)
	x := r.makeTask("X", "backend", "frontend")
	r.openSession(x)
	in := r.input(x, "frontend")
	in.Running = true

	parked := r.parkAfterStop(in)
	if want := []string{"agent", "backend:terminal"}; !reflect.DeepEqual(windowsOf(t, "X"), want) {
		t.Fatalf("after stop, X's windows %q, want %q", windowsOf(t, "X"), want)
	}
	if _, err := tmux.NewWindow("X", "frontend:terminal", x.worktrees["frontend"].Path, "#{window_id}"); err != nil {
		t.Fatal(err)
	}

	got, err := r.engine().Execute(context.Background(), parked.ID, r.sig)
	if errs.CodeOf(err) != errs.Conflict || got.State != run.Failed ||
		err.Error() != "X/frontend's windows are open again; run wisp remove X/frontend again" {
		t.Fatalf("resume = %v, state %s; want the pivot's conflict, failed", err, got.State)
	}
	r.kept(x, "backend", "frontend")
	if len(r.trashed()) != 0 {
		t.Errorf("the trash holds %q", r.trashed())
	}
}

// parkAfterStop starts the remove of in and parks it once stop is done,
// as a second Ctrl-C would.
func (r *rig) parkAfterStop(in Input) run.Run {
	r.t.Helper()
	r.fail = func(_, name string) error {
		if name == "stop" {
			r.sig <- run.Park
		}
		return nil
	}
	got, err := r.remove(asUser, in)
	if errs.CodeOf(err) != errs.Parked || got.State != run.Parked || got.At() != "trash:"+in.Targets[0].Worktree.RepoName {
		r.t.Fatalf("remove = %v, state %s at %s; want parked before the trash", err, got.State, got.At())
	}
	r.fail = nil
	return got
}

// A stop that fails after it switched the terminals away switches them
// back: the remove is undone, and nobody's terminal stays moved. One
// that stops the session leaves them where they went.
func TestStopSwitchesTheTerminalsBackWhenTheSessionWontStop(t *testing.T) {
	r := newRig(t)
	tmuxServer(t, r)
	x := r.makeTask("X", "backend")
	r.openSession(x)
	if _, err := tmux.NewSession(tmux.NewSessionOptions{Name: "other", Window: "w", Dir: "/", Format: "#{window_id}"}); err != nil {
		t.Fatal(err)
	}
	client := tmuxtest.Attach(t, "X")
	ctx := actor.With(context.Background(), asUser)
	key := x.id.Qid()
	wontStop := func(context.Context, qid.Qid) error { return errors.New("lost server") }
	if moved, err := stopSwitched(ctx, key, "X", wontStop); err == nil || moved != nil {
		t.Fatalf("stopSwitched with a stop that fails = %+v, %v; want its error", moved, err)
	}
	if got := tmuxtest.Showing(client); got != "X" {
		t.Errorf("after a stop that failed, the terminal shows %q, want X again", got)
	}
	moved, err := stopSwitched(ctx, key, "X", session.Stop)
	if err != nil || len(moved) != 1 || moved[0].Client != client || moved[0].To != "other" {
		t.Fatalf("stopSwitched = %+v, %v; want the terminal moved to other", moved, err)
	}
	if got := tmuxtest.Showing(client); got != "other" || tmux.SessionExists("X") {
		t.Errorf("after the stop, the terminal shows %q and X runs %v; want other, and X gone", got, tmux.SessionExists("X"))
	}
}
