package command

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
)

// wisp rename moves the snapshot's pane folders and each agent's resume
// folder with the task's folder.
func TestRenameMovesSnapshotAndResumeDirsInOneTransaction(t *testing.T) {
	s := taskSandbox(t, "")
	if out, err := s.wisp(s.home, "snapshot"); err != nil {
		t.Fatalf("wisp snapshot: %v\n%s", err, out)
	}
	if out, err := s.wisp(s.home, "archive", "ENG-1"); err != nil {
		t.Fatalf("wisp archive: %v\n%s", err, out)
	}
	old, folder := s.path("worktrees/ENG-1"), s.path("worktrees/ENG-2")
	st := s.store()
	tk, err := task.FindTask(st, "ENG-1")
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	s.sql(`INSERT INTO pane (id, display_id, session_id, created_at) VALUES (?, ?, ?, '2026-12-01T09:00:00.000000000Z')`, fakePane(9), displayOf(fakePane(9)), tk.ID)
	s.sql(`INSERT INTO agent (id, display_id, task_id, pane_id, harness, resume_command, resume_cwd, started_at)
		VALUES (?, ?, ?, ?, 'claude', '["claude"]', ?, '2026-12-01T09:00:00.000000000Z')`, fakeAgent(9), displayOf(fakeAgent(9)), tk.ID, fakePane(9), filepath.Join(old, "backend"))

	if out, err := s.wisp(s.home, "rename", "ENG-1", "ENG-2"); err != nil {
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
	if out, err := s.wisp(s.home, "archive", "ENG-1"); err != nil {
		t.Fatalf("wisp archive: %v\n%s", err, out)
	}

	stdout, stderr, code := s.wispSplit("wisp rename", s.home, nil, "", "rename", "ENG-1", "ENG-2", "--branch")
	want := "wisp: renamed ENG-1 to ENG-2\nwisp: renamed backend's branch to ENG-2\nwisp: renamed frontend's branch to ENG-2\n" +
		"wisp: bring it back with wisp resume ENG-2\n"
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
		if b := strings.TrimSpace(s.run(s.path("worktrees/ENG-2/"+repo), "git", "branch", "--show-current")); b != "ENG-2" {
			t.Errorf("%s's branch is %q, want ENG-2", repo, b)
		}
	}
}

// A rename hook that fails is a warning, worded as it always was: the
// rename is done, and exits 0.
func TestAFailedHookIsAWarning(t *testing.T) {
	s := taskSandbox(t, "[[windows]]\nname = \"terminal\"\ncommand = \"\"\n[hooks]\nafter-worktree-rename = [\"false\"]\n")
	if out, err := s.wisp(s.home, "archive", "ENG-1"); err != nil {
		t.Fatalf("wisp archive: %v\n%s", err, out)
	}

	stdout, stderr, code := s.wispSplit("wisp rename", s.home, nil, "", "rename", "ENG-1", "ENG-2")
	want := "wisp: warning: backend/ENG-2: after-worktree-rename command failed (false): exit status 1\n" +
		"wisp: warning: frontend/ENG-2: after-worktree-rename command failed (false): exit status 1\n"
	if code != 0 || stderr != want || !strings.HasSuffix(stdout, "wisp: bring it back with wisp resume ENG-2\n") {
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
	if out, err := s.wisp(s.home, "archive", "ENG-1"); err != nil {
		t.Fatalf("wisp archive: %v\n%s", err, out)
	}
	w := s.start([]string{"WISP_FAIL_ACTIVITY=rename/repair=pause"}, "rename", "ENG-1", "ENG-2")
	pause := s.waitForPause()
	if !exists(s.path("worktrees/ENG-2")) {
		t.Fatal("the folder didn't move before repair")
	}
	w.signal(os.Interrupt)
	w.waitForLine("wisp: cancelling: finishing repair, then undoing")
	os.Remove(pause)
	out, code := w.wait()
	if code != 1 || !strings.HasSuffix(out, "wisp: cancelled: rename of ENG-1 undone\n") || strings.Contains(out, "wisp: renamed") {
		t.Errorf("exit %d, want 1 ending with the cancelled line, and no renamed line:\n%s", code, out)
	}
	if exists(s.path("worktrees/ENG-2")) || !exists(s.path("worktrees/ENG-1/backend")) {
		t.Error("the folder isn't back where it was")
	}
	for _, repo := range []string{"backend", "frontend"} {
		if list := s.run(s.path("src/"+repo), "git", "worktree", "list", "--porcelain"); !strings.Contains(list, "worktree "+s.path("worktrees/ENG-1/"+repo)+"\n") {
			t.Errorf("git lists\n%s\nwant %s", list, s.path("worktrees/ENG-1/"+repo))
		}
	}
	if got := s.query("SELECT name FROM task WHERE id = '" + s.taskIDOf("ENG-1") + "'"); got != "ENG-1" {
		t.Errorf("the task is called %q, want ENG-1", got)
	}
	if got := s.query("SELECT state FROM workflow_run WHERE workflow = 'rename'"); got != "cancelled" {
		t.Errorf("the run is %q, want cancelled", got)
	}
}

// renameCutShort archives ENG-1, then starts wisp rename ENG-1 ENG-2 and
// hangs it up (SIGHUP, to the pid the test started) after repair, before
// the records: its run is left running with no owner. It gives the run's
// display id.
func renameCutShort(t *testing.T, s *sandbox) string {
	t.Helper()
	if out, err := s.wisp(s.home, "archive", "ENG-1"); err != nil {
		t.Fatalf("wisp archive: %v\n%s", err, out)
	}
	w := s.start([]string{"WISP_FAIL_ACTIVITY=rename/repair=pause"}, "rename", "ENG-1", "ENG-2")
	pause := s.waitForPause()
	w.signal(syscall.SIGHUP)
	os.Remove(pause)
	if out, code := w.wait(); code == 0 {
		t.Fatalf("the hung-up rename exited 0:\n%s", out)
	}
	if got := s.query("SELECT state, owner_pid IS NULL FROM workflow_run WHERE workflow = 'rename'"); got != "running|1" {
		t.Fatalf("the run is %q, want running with no owner", got)
	}
	return s.query("SELECT display_id FROM workflow_run WHERE workflow = 'rename'")
}

// A rename meeting a rename of the task to the same name, cut short by a
// closed terminal, finishes that one and starts no second run: nothing is
// left to do.
func TestRenameFinishesARenameCutShortAndStartsNoOther(t *testing.T) {
	s := taskSandbox(t, "")
	id := renameCutShort(t, s)

	stdout, stderr, code := s.wispSplit("the next rename", s.home, nil, "", "rename", "ENG-1", "ENG-2")
	if code != 0 {
		t.Fatalf("the next rename exited %d:\n%s", code, stderr)
	}
	if want := "wisp: finishing the rename of ENG-1 that was cut short (run " + id + ")\n"; !strings.HasPrefix(stderr, want) {
		t.Errorf("the next rename said:\n%s\nwant it to start %q", stderr, want)
	}
	if want := "wisp: renamed ENG-1 to ENG-2\nwisp: bring it back with wisp resume ENG-2\n"; stdout != want {
		t.Errorf("stdout %q, want %q", stdout, want)
	}
	if got := s.query("SELECT group_concat(state) FROM workflow_run WHERE workflow = 'rename'"); got != "completed" {
		t.Errorf("the rename runs are %q, want one, completed", got)
	}
	if exists(s.path("worktrees/ENG-1")) || !exists(s.path("worktrees/ENG-2/backend")) {
		t.Error("the folder isn't at its new place")
	}
}

// The rename hooks never read the terminal: a rename cut short and
// finished by the next command, in a foreground wisp _run, runs them with
// no stdin, as wisp rename always has.
func TestRenameHooksFinishedInAChildGetNoStdin(t *testing.T) {
	s := taskSandbox(t, "[[windows]]\nname = \"terminal\"\ncommand = \"\"\n[hooks]\nafter-worktree-rename = [\"cat >> $HOME/hook-stdin\"]\n")
	renameCutShort(t, s)

	if _, stderr, code := s.wispSplit("the next rename", s.home, nil, "typed at the terminal\n", "rename", "ENG-1", "ENG-2"); code != 0 {
		t.Fatalf("the next rename exited %d:\n%s", code, stderr)
	}
	b, err := os.ReadFile(s.path("hook-stdin"))
	if err != nil {
		t.Fatalf("the hooks didn't run: %v", err)
	}
	if len(b) != 0 {
		t.Errorf("a hook read %q from the terminal, want nothing", b)
	}
}
