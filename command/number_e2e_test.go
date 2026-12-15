package command

import (
	"os"
	"strings"
	"testing"
)

// A task's number (WISP_NUMBER) comes from ports, and each flow reads it
// after the setup run that gives it begins. This follows one task through
// add, resume, rename and remove, and checks the number each script and
// the session see. The setup fails the first time, so resume reruns it.
// Before rename and remove, the test moves the task's block off the range
// a real task holds.
func TestEveryFlowPassesOnTheTasksNumber(t *testing.T) {
	s := newSandbox(t, "setup = [\"echo setup $WISP_NUMBER >> $HOME/numbers; test $(wc -l < $HOME/numbers) -gt 1\"]\n"+
		"teardown = [\"echo teardown $WISP_NUMBER >> $HOME/numbers\"]\n"+
		"[hooks]\nafter-worktree-rename = [\"echo rename $WISP_NUMBER >> $HOME/numbers\"]\n"+
		"[[windows]]\nname = \"terminal\"\ncommand = \"\"\n")
	s.Repo("backend")
	numbers := func() string {
		b, _ := os.ReadFile(s.Path("numbers")) // none before the first script runs
		return strings.TrimSpace(string(b))
	}
	sessionNumber := func(when string) {
		t.Helper()
		if got, _ := s.Try(s.Home, "tmux", "-L", s.Sock, "show-environment", "-t", "=feat", "WISP_NUMBER"); got != "WISP_NUMBER=1" {
			t.Errorf("after %s, the session's environment has %q, want WISP_NUMBER=1", when, got)
		}
	}

	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	// The setup window's process runs the setup.
	s.WaitFor("add's setup to fail", func() bool { return s.failedSetups("feat", "backend") > 0 })
	if got := numbers(); got != "setup 1" {
		t.Errorf("add's setup saw %q, want setup 1", got)
	}
	sessionNumber("wisp add")

	s.Tmux("kill-session", "-t", "=feat")
	if out, err := s.Wisp(s.Home, "resume", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp resume: %v\n%s", err, out)
	}
	if out, err := s.Wisp(s.Home, "setup", "--wait", "feat/backend"); err != nil {
		t.Fatalf("wisp setup --wait: %v\n%s", err, out)
	}
	if got := numbers(); got != "setup 1\nsetup 1" {
		t.Errorf("resume's setup saw %q, want setup 1 twice", got)
	}
	sessionNumber("wisp resume")

	// The task's block moves off the range real tasks hold, so the
	// remove's lsof never looks at theirs; rename and remove read the new
	// number.
	s.SQL(`UPDATE port_block SET number = 4401 WHERE task_id = (SELECT id FROM task WHERE name = 'feat')`)
	for _, args := range [][]string{{"archive", "feat"}, {"rename", "feat", "feat2"}, {"remove", "--force", "feat2"}} {
		if out, err := s.Wisp(s.Home, args...); err != nil {
			t.Fatalf("wisp %v: %v\n%s", args, err, out)
		}
	}
	if got := numbers(); got != "setup 1\nsetup 1\nrename 4401\nteardown 4401" {
		t.Errorf("the scripts saw:\n%s\nwant setup 1 twice, then rename 4401 and teardown 4401", got)
	}
}

// failedSetups counts a worktree's setup runs that exited other than 0.
func (s *sandbox) failedSetups(taskName, repo string) int {
	s.T.Helper()
	st := s.store()
	defer st.Close()
	var n int
	err := st.DB.QueryRow(`SELECT COUNT(*) FROM setup_run WHERE exit_code <> 0 AND worktree_id =
		(SELECT w.id FROM worktree w JOIN task_member m ON m.worktree_id = w.id
		WHERE w.repo_name = ? AND m.task_id = (SELECT id FROM task WHERE name = ?))`,
		repo, taskName).Scan(&n)
	if err != nil {
		s.T.Fatal(err)
	}
	return n
}
