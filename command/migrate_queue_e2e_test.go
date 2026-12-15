package command

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wisp/lib/testkit"
)

// heldGit is a git first on a PATH of the test's own (env), for the
// commands and runs that test gives it: a git whose arguments hold what
// waits, while the file hold exists, appends them to held and waits
// until the test removes hold, 20 s at most; then it, and every other
// git, runs the real one.
type heldGit struct {
	env        string // PATH=…
	hold, held string
}

// heldGit makes a heldGit, holding git commands whose arguments contain
// what, with hold made: they wait from the start.
func (s *sandbox) heldGit(what string) heldGit {
	s.T.Helper()
	real, err := exec.LookPath("git")
	if err != nil {
		s.T.Fatal(err)
	}
	dir := s.Path("heldbin")
	h := heldGit{hold: s.Path("git.hold"), held: s.Path("git.held")}
	script := "#!/bin/sh\n" +
		"case \"$*\" in *'" + what + "'*)\n" +
		"  if [ -e '" + h.hold + "' ]; then\n" +
		"    echo \"$*\" >> '" + h.held + "'\n" +
		"    i=0; while [ -e '" + h.hold + "' ] && [ $i -lt 400 ]; do sleep 0.05; i=$((i+1)); done\n" +
		"  fi;;\n" +
		"esac\n" +
		"exec '" + real + "' \"$@\"\n"
	s.Write("heldbin/git", script)
	if err := os.Chmod(filepath.Join(dir, "git"), 0o755); err != nil {
		s.T.Fatal(err)
	}
	s.Write("git.hold", "")
	for _, kv := range s.Env {
		if path, ok := strings.CutPrefix(kv, "PATH="); ok {
			h.env = "PATH=" + dir + string(os.PathListSeparator) + path
		}
	}
	s.T.Cleanup(func() { os.Remove(h.hold) })
	return h
}

// waitForHeld waits until a git it holds waits.
func (s *sandbox) waitForHeld(h heldGit) {
	s.T.Helper()
	s.WaitFor("a git to wait", func() bool { b, _ := os.ReadFile(h.held); return len(b) > 0 })
}

// Decision 40: two wisp migrate --yes at once queue in wispd. The one
// that meets a task the other moves follows that run to its end, then
// plans from what it left: neither fails, or cancels, the other's tasks,
// and each task moves once.
func TestTwoMigrateYesQueueInWispd(t *testing.T) {
	s := migrateSandbox(t, "")
	s.Repo("backend")
	feat := s.oldLone("backend", "feat")
	other := s.oldLone("backend", "other")

	w1 := s.start([]string{pauseMigrate("move")}, "migrate", "--yes")
	pause := s.waitForPause()
	w2 := s.start(nil, "migrate", "--yes")
	w2.waitForLine("following it")
	os.Remove(pause)
	// w1's run of other pauses too, should w1 start it: let it go on.
	done := func(w *runningWisp) bool {
		select {
		case <-w.exited:
			return true
		default:
			return false
		}
	}
	s.WaitFor("both migrates to exit", func() bool { s.removePauses(); return done(w1) && done(w2) })

	for i, w := range []*runningWisp{w1, w2} {
		out, code := w.wait()
		if code != 0 || strings.Contains(out, "busy") || strings.Contains(out, "nothing to migrate") || strings.Contains(out, "cut short") ||
			strings.Contains(out, "wisp migrate again") {
			t.Errorf("migrate %d exited %d, want 0, neither failing nor finishing anything cut short:\n%s", i+1, code, out)
		}
	}
	if out := w2.output(); !strings.Contains(out, "wisp: the migrate of backend/feat is under way (run ") || !strings.Contains(out, "wisp: moved backend/feat to ") {
		t.Errorf("the second migrate doesn't follow feat's run, then say it moved:\n%s", out)
	}
	if got := s.query("SELECT group_concat(task || ' ' || state, ', ') FROM (SELECT * FROM workflow_run WHERE workflow = 'migrate' ORDER BY task)"); got != "backend/feat completed, backend/other completed" {
		t.Errorf("the migrate runs are %q, want one for each task, completed", got)
	}
	for old, wt := range map[string]string{feat: s.Path("worktrees/feat/backend"), other: s.Path("worktrees/other/backend")} {
		if testkit.Exists(old) || !s.HasRecord(wt) {
			t.Errorf("%s wasn't moved to %s", old, wt)
		}
	}
}

// Decision 40: a wisp migrate --yes run while wispd, as it starts,
// finishes a migrate a crash cut short follows that run, then moves the
// rest: it neither fails nor cancels the task.
func TestAMigrateDuringWispdsStartFollowsTheRunItResumes(t *testing.T) {
	s := migrateSandbox(t, "")
	s.Repo("backend")
	feat := s.oldLone("backend", "feat")
	other := s.oldLone("backend", "other")
	git := s.heldGit("worktree repair")
	os.Remove(git.hold)
	s.killMigrateWith([]string{git.env}, "move")
	// The run's stored PATH has the held git: its repair waits.
	s.Write("git.hold", "")
	s.RestartWispd()
	s.waitForHeld(git)

	w := s.start(nil, "migrate", "--yes")
	w.waitForLine("following it")
	time.Sleep(200 * time.Millisecond) // the run, held, is still under way
	if got := s.query("SELECT state FROM workflow_run WHERE workflow = 'migrate' AND task = 'backend/feat'"); got != "running" {
		t.Fatalf("feat's run is %q while held, want running", got)
	}
	os.Remove(git.hold)
	out, code := w.wait()

	if code != 0 || strings.Contains(out, "busy") || strings.Contains(out, "nothing to migrate") || strings.Contains(out, "cut short") {
		t.Errorf("exit %d, want 0, neither failing nor finishing anything cut short:\n%s", code, out)
	}
	if got := s.query("SELECT group_concat(task || ' ' || state, ', ') FROM (SELECT * FROM workflow_run WHERE workflow = 'migrate' ORDER BY task)"); got != "backend/feat completed, backend/other completed" {
		t.Errorf("the migrate runs are %q, want one for each task, completed", got)
	}
	for old, wt := range map[string]string{feat: s.Path("worktrees/feat/backend"), other: s.Path("worktrees/other/backend")} {
		if testkit.Exists(old) || !s.HasRecord(wt) {
			t.Errorf("%s wasn't moved to %s:\n%s", old, wt, out)
		}
	}
}

// Decision 40: a Ctrl-C while wispd checks a task, before its run
// starts, no longer stops the migrate before the run: the run starts and
// is cancelled, undoing nothing. A fresh run ends cancelled, and so does
// a run converted from an old build's progress; the task stays where it
// was, and the migrate says it stopped.
func TestACtrlCDuringATasksChecksCancelsItsRun(t *testing.T) {
	for _, converted := range []bool{false, true} {
		t.Run(map[bool]string{false: "fresh", true: "converted"}[converted], func(t *testing.T) {
			s := migrateSandbox(t, "")
			s.Repo("backend")
			feat := s.oldLone("backend", "feat")
			if converted {
				s.at19(`UPDATE task SET migrate_name = 'feat' WHERE name = 'backend/feat'`)
			}
			git := s.heldGit("--git-common-dir")

			w := s.start([]string{git.env}, "migrate", "--yes")
			s.waitForHeld(git)
			w.signal(os.Interrupt) // wisp's own pid
			os.Remove(git.hold)
			out, code := w.wait()

			if code != 1 || !strings.Contains(out, "wisp: stopped; run wisp migrate again to move the rest") {
				t.Errorf("exit %d, want 1 saying it stopped:\n%s", code, out)
			}
			if got := s.query("SELECT group_concat(task || ' ' || state) FROM workflow_run WHERE workflow = 'migrate'"); got != "backend/feat cancelled" {
				t.Errorf("the migrate runs are %q, want feat's alone, cancelled", got)
			}
			if !testkit.Exists(feat) || !s.HasRecord(feat) || testkit.Exists(s.Path("worktrees/feat")) {
				t.Errorf("feat isn't where it was:\n%s", out)
			}
		})
	}
}
