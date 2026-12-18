package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-session/snapshot"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/testkit"
)

func TestRenameCollisionsListEveryOne(t *testing.T) {
	w := testkit.IsolatedState(t)
	t.Setenv("AI_AGENT", "")
	recordTask(t, w, "A")
	recordTask(t, w, "B")
	if err := os.MkdirAll(filepath.Join(w.Home, "tasks", "B"), 0o755); err != nil {
		t.Fatal(err)
	}
	failsSaying(t, w.Home, "can't rename A to B:\n  backend/B already exists\n  a session called B already exists\n  "+
		filepath.Join(w.Home, "tasks", "B")+" already exists", "rename", "A", "B")
	// The refused rename changed nothing.
	st, err := sqlite.Open(w.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := task.FindTask(st, "A"); err != nil {
		t.Errorf("task A is gone after a refused rename: %v", err)
	}
	if _, err := task.FindTask(st, "B"); err != nil {
		t.Errorf("task B is gone after a refused rename: %v", err)
	}
}

func TestRenameToTheSameNameIsAConflict(t *testing.T) {
	w := testkit.IsolatedState(t)
	t.Setenv("AI_AGENT", "")
	recordTask(t, w, "A")
	failsSaying(t, w.Home, "A is already called A", "rename", "A", "A")
}

func TestRenameOfAWorktreeIsUsage(t *testing.T) {
	w := testkit.IsolatedState(t)
	t.Setenv("AI_AGENT", "")
	recordTask(t, w, "A")
	failsSaying(t, w.Home, "a task is renamed whole; wisp rename A <new> renames it", "rename", "A/backend", "C")
}

// wisp rename moves the snapshot's pane folders and each agent's resume
// folder with the task's folder.
func TestRenameMovesSnapshotAndResumeDirsInOneTransaction(t *testing.T) {
	s := taskSandbox(t, "")
	// The snapshots wisp snapshot asks for, taken now.
	s.chore("snapshot")
	if out, err := s.Wisp(s.Home, "archive", "cache-tab"); err != nil {
		t.Fatalf("wisp archive: %v\n%s", err, out)
	}
	old, folder := s.Path("worktrees/cache-tab"), s.Path("worktrees/fix-login")
	st := s.store()
	tk, err := task.FindTask(st, "cache-tab")
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	s.SQL(`INSERT INTO pane (id, display_id, session_id, created_at) VALUES (?, ?, ?, '2026-12-01T09:00:00.000000000Z')`, fakePane(9), displayOf(fakePane(9)), tk.ID)
	s.SQL(`INSERT INTO agent (id, display_id, task_id, pane_id, harness, resume_command, resume_cwd, started_at)
		VALUES (?, ?, ?, ?, 'claude', '["claude"]', ?, '2026-12-01T09:00:00.000000000Z')`, fakeAgent(9), displayOf(fakeAgent(9)), tk.ID, fakePane(9), filepath.Join(old, "backend"))

	if out, err := s.Wisp(s.Home, "rename", "cache-tab", "fix-login"); err != nil {
		t.Fatalf("wisp rename: %v\n%s", err, out)
	}

	st = s.store()
	defer st.Close()
	snap, err := snapshot.Get(st, tk.ID.Qid())
	if err != nil || snap == nil {
		t.Fatalf("the snapshot: %+v, %v", snap, err)
	}
	moved := 0
	for _, w := range snap.Windows {
		for _, p := range w.Panes {
			if p.Dir == old || strings.HasPrefix(p.Dir, old+"/") {
				t.Errorf("window %s's pane is still in %s", w.Name, p.Dir)
			}
			if strings.HasPrefix(p.Dir, folder+"/") {
				moved++
			}
		}
	}
	if moved == 0 {
		t.Errorf("no pane folder moved under %s: %+v", folder, snap.Windows)
	}
	r, err := agent.GetResume(st, pane.ID(fakePane(9)))
	if err != nil || r.Cwd != filepath.Join(folder, "backend") {
		t.Errorf("the agent's resume folder = %q (%v), want %s", r.Cwd, err, filepath.Join(folder, "backend"))
	}
}

// wisp rename runs as a workflow: it renames the task and its branches,
// says so as it always has, and the run completes, its task_renamed
// event naming the run.
func TestRenamingATaskCompletesItsRun(t *testing.T) {
	s := taskSandbox(t, "")
	if out, err := s.Wisp(s.Home, "archive", "cache-tab"); err != nil {
		t.Fatalf("wisp archive: %v\n%s", err, out)
	}

	stdout, stderr, code := s.WispSplit("wisp rename", s.Home, nil, "", "rename", "cache-tab", "fix-login", "--branch")
	want := "wisp: renamed cache-tab to fix-login\nwisp: renamed backend's branch to fix-login\nwisp: renamed frontend's branch to fix-login\n" +
		"wisp: bring it back with wisp resume fix-login\n"
	if code != 0 || stdout != want || stderr != "" {
		t.Errorf("exit %d, stdout %q, stderr %q; want 0, %q, nothing", code, stdout, stderr, want)
	}
	if got := s.query("SELECT state FROM workflow_run WHERE workflow = 'rename'"); got != "completed" {
		t.Errorf("the run is %q, want completed", got)
	}
	if got := s.query("SELECT count(*) FROM event WHERE type = 'task_renamed' AND json_extract(source, '$.run_id') = (SELECT id FROM workflow_run WHERE workflow = 'rename')"); got != "1" {
		t.Errorf("%s task_renamed events name the run, want 1", got)
	}
	for _, repo := range []string{"backend", "frontend"} {
		if b := strings.TrimSpace(s.Run(s.Path("worktrees/fix-login/"+repo), "git", "branch", "--show-current")); b != "fix-login" {
			t.Errorf("%s's branch is %q, want fix-login", repo, b)
		}
	}
}

// A rename hook that fails is a warning, worded as it always was: the
// rename is done, and exits 0.
func TestAFailedHookIsAWarning(t *testing.T) {
	s := taskSandbox(t, "[[windows]]\nname = \"terminal\"\ncommand = \"\"\n[hooks]\nafter-worktree-rename = [\"false\"]\n")
	if out, err := s.Wisp(s.Home, "archive", "cache-tab"); err != nil {
		t.Fatalf("wisp archive: %v\n%s", err, out)
	}

	stdout, stderr, code := s.WispSplit("wisp rename", s.Home, nil, "", "rename", "cache-tab", "fix-login")
	want := "wisp: warning: backend/fix-login: after-worktree-rename command failed (false): exit status 1\n" +
		"wisp: warning: frontend/fix-login: after-worktree-rename command failed (false): exit status 1\n"
	if code != 0 || stderr != want || !strings.HasSuffix(stdout, "wisp: bring it back with wisp resume fix-login\n") {
		t.Errorf("exit %d, stdout %q, stderr %q; want 0, the resume line, and %q", code, stdout, stderr, want)
	}
	if got := s.query("SELECT state FROM workflow_run WHERE workflow = 'rename'"); got != "completed" {
		t.Errorf("the run is %q, want completed", got)
	}
}

// Ctrl-C before the records, the rename's pivot, undoes it: the folder
// is back, git has each worktree there, and the task keeps its name.
func TestCtrlCBeforeTheRecordsUndoesTheRename(t *testing.T) {
	s := taskSandbox(t, "")
	if out, err := s.Wisp(s.Home, "archive", "cache-tab"); err != nil {
		t.Fatalf("wisp archive: %v\n%s", err, out)
	}
	w := s.start([]string{"WISP_FAIL_ACTIVITY=rename/repair=pause"}, "rename", "cache-tab", "fix-login")
	pause := s.waitForPause()
	if !testkit.Exists(s.Path("worktrees/fix-login")) {
		t.Fatal("the folder didn't move before repair")
	}
	w.signal(os.Interrupt)
	w.waitForLine("wisp: cancelling: finishing repair, then undoing")
	os.Remove(pause)
	out, code := w.wait()
	if code != 1 || !strings.HasSuffix(out, "wisp: cancelled: rename of cache-tab undone\n") || strings.Contains(out, "wisp: renamed") {
		t.Errorf("exit %d, want 1 ending with the cancelled line, and no renamed line:\n%s", code, out)
	}
	if testkit.Exists(s.Path("worktrees/fix-login")) || !testkit.Exists(s.Path("worktrees/cache-tab/backend")) {
		t.Error("the folder isn't back where it was")
	}
	for _, repo := range []string{"backend", "frontend"} {
		if list := s.Run(s.Path("src/"+repo), "git", "worktree", "list", "--porcelain"); !strings.Contains(list, "worktree "+s.Path("worktrees/cache-tab/"+repo)+"\n") {
			t.Errorf("git lists\n%s\nwant %s", list, s.Path("worktrees/cache-tab/"+repo))
		}
	}
	if got := s.query("SELECT name FROM task WHERE id = '" + s.taskIDOf("cache-tab") + "'"); got != "cache-tab" {
		t.Errorf("the task is called %q, want cache-tab", got)
	}
	if got := s.query("SELECT state FROM workflow_run WHERE workflow = 'rename'"); got != "cancelled" {
		t.Errorf("the run is %q, want cancelled", got)
	}
}

// A terminal closed mid-rename only stops the command watching: the run
// goes on in wispd, and completes, renaming the task once.
func TestAHungUpRenameGoesOnInWispd(t *testing.T) {
	s := taskSandbox(t, "")
	if out, err := s.Wisp(s.Home, "archive", "cache-tab"); err != nil {
		t.Fatalf("wisp archive: %v\n%s", err, out)
	}
	w := s.start([]string{"WISP_FAIL_ACTIVITY=rename/repair=pause"}, "rename", "cache-tab", "fix-login")
	pause := s.waitForPause()
	w.signal(syscall.SIGHUP)
	if out, code := w.wait(); code == 0 {
		t.Errorf("the hung-up rename exited 0:\n%s", out)
	}
	os.Remove(pause)
	s.WaitFor("the run to complete", func() bool {
		return s.query("SELECT state FROM workflow_run WHERE workflow = 'rename'") == "completed"
	})
	if got := s.query("SELECT count(*) FROM workflow_run WHERE workflow = 'rename'"); got != "1" {
		t.Errorf("%s rename runs, want one", got)
	}
	if testkit.Exists(s.Path("worktrees/cache-tab")) || !testkit.Exists(s.Path("worktrees/fix-login/backend")) {
		t.Error("the folder isn't at its new place")
	}
}

// The rename hooks never read the terminal: they run in wispd, with no
// stdin, whatever is typed at the terminal wisp rename runs in, as wisp
// rename always ran them.
func TestRenameHooksGetNoStdin(t *testing.T) {
	s := taskSandbox(t, "[[windows]]\nname = \"terminal\"\ncommand = \"\"\n[hooks]\nafter-worktree-rename = [\"cat >> $HOME/hook-stdin\"]\n")
	if out, err := s.Wisp(s.Home, "archive", "cache-tab"); err != nil {
		t.Fatalf("wisp archive: %v\n%s", err, out)
	}
	if _, stderr, code := s.WispSplit("wisp rename", s.Home, nil, "typed at the terminal\n", "rename", "cache-tab", "fix-login"); code != 0 {
		t.Fatalf("wisp rename exited %d:\n%s", code, stderr)
	}
	b, err := os.ReadFile(s.Path("hook-stdin"))
	if err != nil {
		t.Fatalf("the hooks didn't run: %v", err)
	}
	if len(b) != 0 {
		t.Errorf("a hook read %q from the terminal, want nothing", b)
	}
}
