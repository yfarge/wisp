package command

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"wisp/lib/domain-agent/agent"
	domainpane "wisp/lib/domain-session/pane"
	"wisp/lib/domain-status/status"
	"wisp/lib/domain-task/task"
	"wisp/lib/testkit"
)

// A move that fails after the session stopped puts the session back, at
// the old place, rather than leaving a task wisp can't start.
func TestMigrateStartsTheSessionAgainWhenItsMoveFails(t *testing.T) {
	s := migrateSandbox(t, "")
	s.Repo("backend")
	old := s.oldLone("backend", "feat")
	s.oldSession("backend/feat", old)
	tasks := s.Path("worktrees")
	if err := os.MkdirAll(tasks, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(tasks, 0o555); err != nil { // the move can't make the task's folder
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(tasks, 0o755) }) // best-effort: lets TempDir cleanup run

	out, err := s.Wisp(s.Home, "migrate", "--yes")

	if err == nil {
		t.Errorf("wisp migrate succeeded:\n%s", out)
	}
	if !testkit.Exists(old) {
		t.Fatal("the worktree isn't at its old place")
	}
	if !s.HasSession("backend/feat") {
		t.Errorf("the session stopped for the move isn't running again:\n%s\n%s", out, s.Tmux("list-sessions"))
	}
	if got := s.query("SELECT state FROM workflow_run WHERE workflow = 'migrate'"); got != "failed" {
		t.Errorf("the run is %q, want failed: undone, holding nothing", got)
	}
}

// When git's repo can't be found, git couldn't follow the move: the step
// fails before anything stops or moves.
func TestMigrateFailsAStepWhoseRepoCantBeFound(t *testing.T) {
	s := migrateSandbox(t, "")
	s.Repo("backend")
	old := s.oldLone("backend", "feat")
	s.oldSession("backend/feat", old)
	os.RemoveAll(s.Path("src/backend/.git/worktrees/feat"))

	out, err := s.Wisp(s.Home, "migrate", "--yes")

	if err == nil || !strings.Contains(out, "can't find the backend repo") {
		t.Errorf("wisp migrate: %v, want the step failed for the repo it can't find\n%s", err, out)
	}
	if !testkit.Exists(old) || !s.HasRecord(old) {
		t.Error("the worktree or its record moved")
	}
	if !s.HasSession("backend/feat") {
		t.Error("its session was stopped")
	}
}

func TestMigrateNameMovesOneOfTwoSameNamedWorktreesUnderANewName(t *testing.T) {
	s := migrateSandbox(t, "")
	s.Repo("backend")
	s.Repo("frontend")
	b := s.oldLone("backend", "feat")
	f := s.oldLone("frontend", "feat")

	plan := s.migrate("--name", "backend/feat=feat-backend")
	if !strings.Contains(plan, s.Path("worktrees/feat-backend/backend")) {
		t.Errorf("the plan doesn't show the rename:\n%s", plan)
	}
	s.migrate("--yes", "--name", "backend/feat=feat-backend")

	nb, nf := s.Path("worktrees/feat-backend/backend"), s.Path("worktrees/feat/frontend")
	for old, wt := range map[string]string{b: nb, f: nf} {
		if testkit.Exists(old) || !testkit.Exists(wt) || !s.HasRecord(wt) {
			t.Errorf("%s didn't move to %s: %+v", old, wt, s.listAll())
		}
	}
	if br := s.Run(nb, "git", "branch", "--show-current"); br != "feat" {
		t.Errorf("the renamed task's branch is %q, want it kept as feat", br)
	}
	st := s.store()
	defer st.Close()
	if tk, err := task.FindTask(st, "feat-backend"); err != nil || tk.Folder != s.Path("worktrees/feat-backend") {
		t.Errorf("task feat-backend: %+v, %v", tk, err)
	}
}

func TestMigrateSaysWhatNameToGiveAWorktreeNamedLikeARepo(t *testing.T) {
	s := migrateSandbox(t, "")
	s.Repo("ws")
	old := s.oldLone("ws", "ws")

	out := s.migrate("--yes")
	if !strings.Contains(out, "rerun with --name ws/ws=ws-ws") {
		t.Errorf("the skip doesn't give the flag to use:\n%s", out)
	}
	if !testkit.Exists(old) {
		t.Fatal("it moved")
	}

	s.migrate("--yes", "--name", "ws=ws-task")
	if wt := s.Path("worktrees/ws-task/ws"); !testkit.Exists(wt) || !s.HasRecord(wt) {
		t.Errorf("ws/ws didn't move to %s", wt)
	}
}

// A renamed move cut short after the folder moved is finished by the
// next run, with --name or without it.
func TestMigrateFinishesARenamedMoveCutShortWithoutTheName(t *testing.T) {
	s := migrateSandbox(t, "")
	s.Repo("backend")
	old := s.oldLone("backend", "feat")
	s.at19(`UPDATE task SET migrate_name = 'feat-b' WHERE name = 'backend/feat'`)
	wt := s.Path("worktrees/feat-b/backend")
	if err := os.MkdirAll(filepath.Dir(wt), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(old, wt); err != nil {
		t.Fatal(err)
	}

	s.migrate("--yes")

	if !s.HasRecord(wt) {
		t.Errorf("the record wasn't moved to %s: %+v", wt, s.listAll())
	}
	if testkit.Exists(s.Path("worktrees/feat")) {
		t.Error("a task feat was made")
	}
}

// A Claude you started yourself in the folder isn't wisp's to resume.
func TestMigrateSaysToRestartAClaudeStartedByHand(t *testing.T) {
	s := migrateSandbox(t, "")
	s.Repo("backend")
	old := s.oldLone("backend", "feat")
	s.Write("bin/claude", "#!/bin/sh\nsleep 600\n")
	if err := os.Chmod(s.Path("bin/claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(s.Path("bin/claude"))
	cmd.Dir = old
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }) // teardown: the process may be gone already

	out := s.migrate("--yes")

	if !strings.Contains(out, "started yourself") || !strings.Contains(out, "restart it in "+s.Path("worktrees/feat")) {
		t.Errorf("wisp migrate doesn't say to restart the Claude started by hand:\n%s", out)
	}
}

// A session an earlier run stopped, cut short before the move, starts
// again where it was when this run can't move the task either.
func TestMigrateStartsAgainASessionAnEarlierRunStoppedWhenTheMoveFails(t *testing.T) {
	s := migrateSandbox(t, "")
	s.Repo("backend")
	old := s.oldLone("backend", "feat")
	s.oldSession("backend/feat", old)
	// The snapshots wisp snapshot asks for, taken now.
	s.chore("snapshot")
	s.Tmux("kill-session", "-t", "=backend/feat:")
	s.at19(`UPDATE task SET migrate_rebuild = 1 WHERE name = 'backend/feat'`)
	os.RemoveAll(s.Path("src/backend/.git/worktrees/feat"))

	out, err := s.Wisp(s.Home, "migrate", "--yes")

	if err == nil || !testkit.Exists(old) {
		t.Fatalf("wisp migrate: %v, want the step failed with the worktree left\n%s", err, out)
	}
	if !s.HasSession("backend/feat") {
		t.Errorf("the session stopped by the earlier run isn't running again:\n%s", out)
	}
	if got := s.query("SELECT state FROM workflow_run WHERE workflow = 'migrate'"); got != "cancelled" {
		t.Errorf("the converted run is %q, want cancelled: undone, holding nothing", got)
	}
}

// A --name for what an earlier run already moved is ignored with a
// warning, and the rest still moves.
func TestMigrateIgnoresANameForWhatsAlreadyMoved(t *testing.T) {
	s := migrateSandbox(t, "")
	s.Repo("backend")
	s.Repo("frontend")
	s.oldLone("backend", "feat")
	s.migrate("--yes", "--name", "backend/feat=feat-b")
	if !testkit.Exists(s.Path("worktrees/feat-b/backend")) {
		t.Fatal("the first run didn't move backend/feat")
	}
	s.oldLone("frontend", "other")

	out := s.migrate("--yes", "--name", "backend/feat=feat-b", "--name", "nope=x", "--name", "gone/y=feat-b")
	for _, want := range []string{
		"backend/feat was already moved as feat-b; ignoring --name backend/feat=feat-b",
		"nothing to migrate is called nope; ignoring --name nope=x",
		"gone/y was already moved as feat-b; ignoring --name gone/y=feat-b",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output doesn't say %q:\n%s", want, out)
		}
	}
	if wt := s.Path("worktrees/other/frontend"); !testkit.Exists(wt) || !s.HasRecord(wt) {
		t.Errorf("frontend/other didn't move to %s:\n%s", wt, out)
	}

	// A key without the repo finds the move too.
	if out := s.migrate("--yes", "--name", "feat=feat-b"); !strings.Contains(out, "feat was already moved as feat-b") {
		t.Errorf("output doesn't say feat was moved:\n%s", out)
	}
}

// A migrate cut short before it stopped or moved anything has nothing to
// undo: when a check before its run fails, the run stays parked, with
// the name it was moving under, for the next wisp migrate. Cancelling it
// would lose the name a --name gave it.
func TestMigrateKeepsAParkedRunWithNothingToUndoWhenACheckFails(t *testing.T) {
	s := migrateSandbox(t, "")
	s.Repo("backend")
	old := s.oldLone("backend", "feat")
	s.at19(`UPDATE task SET migrate_name = 'feat-b' WHERE name = 'backend/feat'`)
	os.RemoveAll(s.Path("src/backend/.git/worktrees/feat"))

	out, err := s.Wisp(s.Home, "migrate", "--yes")

	if err == nil || !testkit.Exists(old) || !strings.Contains(out, "couldn't follow its move") {
		t.Fatalf("wisp migrate: %v, want the repo check failed with the worktree left\n%s", err, out)
	}
	if got := s.query("SELECT state || ' ' || json_extract(input, '$.name') FROM workflow_run WHERE workflow = 'migrate'"); got != "parked feat-b" {
		t.Errorf("the converted run is %q, want it left parked, moving as feat-b", got)
	}
}

// wisp workflow resume of a migrate run before its records moved checks
// again for agents, as wisp migrate does: one working refuses, with wisp
// migrate's message, and the run stays parked.
func TestResumingAMigrateRunChecksForAgentsFirst(t *testing.T) {
	s := migrateSandbox(t, "")
	s.Repo("backend")
	old := s.oldLone("backend", "feat")
	s.oldSession("backend/feat", old)
	s.at19(`UPDATE task SET migrate_name = 'feat' WHERE name = 'backend/feat'`)
	st := s.store() // migration 20 runs here
	pane := s.Pane("backend/feat", "terminal")
	s.Tmux("set-option", "-p", "-t", pane, "@ws_pane", fakePane(1))
	tk, _ := task.FindTask(st, "backend/feat")
	if err := domainpane.Register(st, domainpane.Pane{ID: domainpane.ID(fakePane(1)), SessionID: tk.ID.Qid(), TmuxPane: pane}); err != nil {
		t.Fatal(err)
	}
	if _, err := agent.Start(st, domainpane.ID(fakePane(1)), tk.ID.Qid(), "claude", agent.SourceStartup, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := status.Set(st, status.Change{PaneID: domainpane.ID(fakePane(1)), Status: status.Working, Source: status.SourceHook}); err != nil {
		t.Fatal(err)
	}
	st.Close()
	id := s.query("SELECT display_id FROM workflow_run WHERE workflow = 'migrate'")

	out, err := s.Wisp(s.Home, "workflow", "resume", id)

	if err == nil || !strings.Contains(out, "an agent in it is working") {
		t.Errorf("wisp workflow resume: %v, want it refused for the agent working\n%s", err, out)
	}
	if got := s.query("SELECT state FROM workflow_run WHERE display_id = '" + id + "'"); got != "parked" {
		t.Errorf("the run is %q, want still parked", got)
	}
	if !s.HasSession("backend/feat") || !testkit.Exists(old) {
		t.Error("the task was stopped or moved while its agent worked")
	}
}

// The run's stop checks for agents itself, as its first check: a migrate
// run that wispd resumes as it starts, which no Ready check met, fails
// at its stop when an agent in the task's session is working, and stops
// and moves nothing.
func TestAMigrateRunsStopChecksForAgentsItself(t *testing.T) {
	s := migrateSandbox(t, "")
	s.Repo("backend")
	old := s.oldLone("backend", "feat")
	s.oldSession("backend/feat", old)
	s.at19(`UPDATE task SET migrate_name = 'feat' WHERE name = 'backend/feat'`)
	st := s.store() // migration 20 runs here
	pane := s.Pane("backend/feat", "terminal")
	s.Tmux("set-option", "-p", "-t", pane, "@ws_pane", fakePane(1))
	tk, _ := task.FindTask(st, "backend/feat")
	if err := domainpane.Register(st, domainpane.Pane{ID: domainpane.ID(fakePane(1)), SessionID: tk.ID.Qid(), TmuxPane: pane}); err != nil {
		t.Fatal(err)
	}
	if _, err := agent.Start(st, domainpane.ID(fakePane(1)), tk.ID.Qid(), "claude", agent.SourceStartup, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := status.Set(st, status.Change{PaneID: domainpane.ID(fakePane(1)), Status: status.Working, Source: status.SourceHook}); err != nil {
		t.Fatal(err)
	}
	// Cut short, with no owner: the next wispd resumes it as it starts.
	if _, err := st.DB.Exec("UPDATE workflow_run SET state = 'running', owner_pid = NULL, owner_started = NULL WHERE workflow = 'migrate'"); err != nil {
		t.Fatal(err)
	}
	st.Close()

	s.RestartWispd()
	s.WaitFor("the run to end", func() bool {
		return s.query("SELECT count(*) FROM workflow_run WHERE workflow = 'migrate' AND ended_at IS NULL") == "0"
	})

	if got := s.query("SELECT state || ': ' || error FROM workflow_run WHERE workflow = 'migrate'"); !strings.HasPrefix(got, "failed: ") || !strings.Contains(got, "an agent in it is working") {
		t.Errorf("the run is %q, want failed at its stop, for the agent working", got)
	}
	if got := s.query("SELECT a.state FROM workflow_activity a JOIN workflow_run r ON r.id = a.run_id WHERE r.workflow = 'migrate' AND a.name = 'move'"); got != "pending" {
		t.Errorf("move is %q, want pending", got)
	}
	if !s.HasSession("backend/feat") || !testkit.Exists(old) {
		t.Error("the task was stopped or moved while its agent worked")
	}
}

// wisp workflow resume of a migrate run tags a running session of the
// task's name that has no tag, made before sessions were tagged, as wisp
// migrate does, so the run stops it as the task's.
func TestResumingAMigrateRunTagsAnUntaggedSessionOfItsName(t *testing.T) {
	s := migrateSandbox(t, "")
	s.Repo("backend")
	old := s.oldLone("backend", "feat")
	s.Tmux("new-session", "-d", "-s", "backend/feat", "-n", "terminal", "-c", old) // no @ws_session
	// The snapshots wisp snapshot asks for, taken now.
	s.chore("snapshot")
	s.at19(`UPDATE task SET migrate_name = 'feat' WHERE name = 'backend/feat'`)
	if out, err := s.Wisp(s.Home, "workflow", "list"); err != nil { // migration 20 runs here
		t.Fatalf("wisp workflow list: %v\n%s", err, out)
	}
	id := s.query("SELECT display_id FROM workflow_run WHERE workflow = 'migrate'")

	out, err := s.Wisp(s.Home, "workflow", "resume", id)

	if err != nil {
		t.Fatalf("wisp workflow resume: %v\n%s", err, out)
	}
	if got := s.query("SELECT state FROM workflow_run WHERE display_id = '" + id + "'"); got != "completed" {
		t.Errorf("the run is %q, want completed:\n%s", got, out)
	}
	if !s.HasRecord(s.Path("worktrees/feat/backend")) || !s.HasSession("feat") || s.HasSession("backend/feat") {
		t.Errorf("feat wasn't moved, or its session wasn't stopped and started again as feat:\n%s", s.Tmux("list-sessions"))
	}
}

// A terminal the run's stop switched away that can't be switched back
// once the session runs again is a warning, never the run's error: the
// move completes, and the terminal stays where it went.
func TestATerminalMigrateCantSwitchBackIsAWarning(t *testing.T) {
	s := migrateSandbox(t, "")
	s.Repo("backend")
	feat := s.oldLone("backend", "feat")
	s.oldSession("backend/feat", feat)
	s.Attach("backend/feat")
	real, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	// wispd's tmux, first on its PATH, can't switch a terminal to feat.
	s.Write("bin/tmux", "#!/bin/sh\ncase \"$*\" in *switch-client*=feat:*) echo 'no switching to feat' >&2; exit 1;; esac\nexec '"+real+"' \"$@\"\n")

	out := s.migrate("--yes")

	if want := "wisp: warning: switching the terminals back to feat: "; !strings.Contains(out, want) || !strings.Contains(out, "no switching to feat") {
		t.Errorf("wisp migrate doesn't warn %q…:\n%s", want, out)
	}
	if got := s.query("SELECT state FROM workflow_run WHERE workflow = 'migrate'"); got != "completed" || !s.HasRecord(s.Path("worktrees/feat/backend")) {
		t.Errorf("the run is %q, want completed, feat moved:\n%s", got, out)
	}
	if got, _ := s.Try(s.Home, "tmux", "-L", s.Sock, "list-clients", "-F", "#{client_session}"); got != "keep" {
		t.Errorf("the terminal shows %q, want keep, where it went", got)
	}
}
