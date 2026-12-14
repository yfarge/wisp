package add

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-platform-workflow/run"
	repoconfig "wisp/lib/domain-repo/config"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-setup/runs"
)

// withTeardown gives the rig's backend setup and a teardown that appends a
// line to a file per run, and gives the file. A teardown that fails
// writes its line, then says why on stderr and exits 3.
func (r *rig) withTeardown(fails bool) string {
	r.t.Helper()
	log := filepath.Join(r.root, "torn")
	cmd := "echo torn >> " + log
	if fails {
		cmd += "; echo 'the database is still up' >&2; echo 'second line' >&2; exit 3"
	}
	r.f.cfg.Repo = repoconfig.Section{Setup: []string{"true"}, Teardown: []string{cmd}}
	return log
}

// setupStarts records, as its window does when it starts, that the latest
// setup run of the add's backend has its pane (runs.Started, as wispd records the window's started).
func (r *rig) setupStarts(in Input) {
	r.t.Helper()
	latest, err := runs.Latest(r.st, in.Repos[0].WorktreeID)
	if err != nil || latest == nil {
		r.t.Fatalf("backend's setup run = %v, %v; want the one setup recorded", latest, err)
	}
	p := pane.Pane{ID: pane.ID("qid::pane:01937000-0000-7000-8000-00000000aa01"), SessionID: in.TaskID.Qid(), TmuxPane: "%9", Window: "@9"}
	if err := pane.Register(r.st, p); err != nil {
		r.t.Fatal(err)
	}
	if err := runs.Started(r.st.DB, latest.ID, p.ID, nil); err != nil {
		r.t.Fatal(err)
	}
}

// torn is how many times the teardown ran.
func torn(t *testing.T, log string) int {
	t.Helper()
	b, err := os.ReadFile(log)
	if errors.Is(err, os.ErrNotExist) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(b), "torn\n")
}

// Decision 34: once a repo's setup has started, the add's undo tears it
// down before it deletes the setup run, as wisp remove would: the
// teardown runs once, in the worktree, before the worktree goes.
func TestAddsUndoRunsTeardownWhenSetupHadStarted(t *testing.T) {
	t.Run("cancelled", func(t *testing.T) {
		r := newRig(t)
		log := r.withTeardown(false)
		in := r.newTask("X", "backend")
		in.Repos[0].HasSetup = true
		// Setup starts in its window, then you press Ctrl-C while the
		// windows open: the add is undone after windows.
		r.f.during = func() {
			r.setupStarts(in)
			r.sig <- run.Cancel
		}
		got, err := r.add(asUser, in)
		if got.State != run.Cancelled {
			t.Fatalf("add = %v, state %s; want cancelled", err, got.State)
		}
		if n := torn(t, log); n != 1 {
			t.Errorf("the teardown ran %d times, want once", n)
		}
		if exists(in.Repos[0].Path) {
			t.Error("the worktree is still there")
		}
		if n := r.count("SELECT count(*) FROM setup_run WHERE worktree_id = ?", string(in.Repos[0].WorktreeID)); n != 0 {
			t.Errorf("%d setup runs left, want none", n)
		}
	})
	t.Run("failed", func(t *testing.T) {
		r := newRig(t)
		log := r.withTeardown(false)
		in := r.newTask("X", "backend")
		in.Repos[0].HasSetup = true
		r.fail = func(_, name string) error {
			if name == "setup_window:backend" {
				r.setupStarts(in)
				return errors.New("failpoint: add/setup_window:backend failed")
			}
			return nil
		}
		got, err := r.add(asUser, in)
		if got.State != run.Failed {
			t.Fatalf("add = %v, state %s; want failed, undone", err, got.State)
		}
		if n := torn(t, log); n != 1 {
			t.Errorf("the teardown ran %d times, want once", n)
		}
	})
}

// A teardown that fails parks the run, saying the first line of why and
// where to look; the setup run and the worktree stay, for you to clear.
func TestAddsUndoParksWhenTeardownFails(t *testing.T) {
	r := newRig(t)
	log := r.withTeardown(true)
	in := r.newTask("X", "backend")
	in.Repos[0].HasSetup = true
	r.f.during = func() {
		r.setupStarts(in)
		r.sig <- run.Cancel
	}
	got, err := r.add(asUser, in)
	if errs.CodeOf(err) != errs.Parked || got.State != run.Parked {
		t.Fatalf("add = %v, state %s; want parked", err, got.State)
	}
	first, _, _ := strings.Cut(got.Reason, "\n")
	if first != got.Reason {
		t.Errorf("the reason has more than one line: %q", got.Reason)
	}
	// The reason is Decision 34's alone: no engine text wraps it.
	if want := "teardown failed: "; !strings.HasPrefix(got.Reason, want) {
		t.Errorf("reason %q, want it to start %q", got.Reason, want)
	}
	if want := "; wisp workflow show " + got.DisplayID; !strings.HasSuffix(got.Reason, want) || strings.Count(got.Reason, "wisp workflow") != 1 {
		t.Errorf("reason %q, want it to end %q, its one pointer", got.Reason, want)
	}
	if got.At() != "setup:backend" {
		t.Errorf("parked at %q, want setup:backend", got.At())
	}
	if n := torn(t, log); n != 1 {
		t.Errorf("the teardown ran %d times, want once", n)
	}
	if !exists(in.Repos[0].Path) {
		t.Error("the worktree went, though its teardown failed")
	}
	if n := r.count("SELECT count(*) FROM setup_run WHERE worktree_id = ?", string(in.Repos[0].WorktreeID)); n != 1 {
		t.Errorf("%d setup runs left, want the one whose teardown failed", n)
	}
}

// A setup run its window never started (no pane recorded) has nothing to
// tear down: the undo deletes it and runs no teardown.
func TestAddsUndoSkipsTeardownWhenSetupHadntStarted(t *testing.T) {
	r := newRig(t)
	log := r.withTeardown(false)
	in := r.newTask("X", "backend")
	in.Repos[0].HasSetup = true
	r.f.during = func() { r.sig <- run.Cancel }
	got, err := r.add(asUser, in)
	if got.State != run.Cancelled {
		t.Fatalf("add = %v, state %s; want cancelled", err, got.State)
	}
	if n := torn(t, log); n != 0 {
		t.Errorf("the teardown ran %d times, want never", n)
	}
	if n := r.count("SELECT count(*) FROM setup_run WHERE worktree_id = ?", string(in.Repos[0].WorktreeID)); n != 0 {
		t.Errorf("%d setup runs left, want none", n)
	}
}

// An undo tried again after its setup run's row went (a crash after
// DeleteRun) finds nothing to tear down: the run is undone already.
func TestAddsUndoFindsASetupRunGoneUndoneAlready(t *testing.T) {
	r := newRig(t)
	started, err := Deps{Store: r.st, Exe: "/bin/wisp"}.steps().SetupStarted(context.Background(), qidtest.ID[qid.SetupRun](999))
	if err != nil || started {
		t.Errorf("SetupStarted of a run that is gone = %v, %v; want false, nil", started, err)
	}
}
