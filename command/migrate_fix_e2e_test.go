package command

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"wisp/config"
	"wisp/lib/domain-agent/agent"
	domainpane "wisp/lib/domain-session/pane"
	"wisp/lib/domain-status/status"
	"wisp/lib/domain-task/task"
)

// An agent idle when the plan was made can start a turn while earlier
// tasks move: migrate checks again just before stopping its session.
func TestMigrateChecksAgainForAgentsBeforeStoppingASession(t *testing.T) {
	s := migrateSandbox(t, "")
	s.repo("backend")
	old := s.oldLone("backend", "feat")
	s.oldSession("backend/feat", old)
	t.Setenv("WISP_TMUX_SOCKET", s.sock)
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_PANE", "")
	pane := s.pane("backend/feat", "terminal")
	s.tmux("set-option", "-p", "-t", pane, "@ws_pane", fakePane(1))
	cfg, err := config.LoadFromPath(s.path(".config/wisp/config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	st := s.store()
	defer st.Close()

	steps, err := migratePlan(st, cfg, func(*task.Worktree) []string { return nil }) // planned while it was idle
	if err != nil || len(steps) != 1 || steps[0].Skip != "" {
		t.Fatalf("plan: %+v, %v", steps, err)
	}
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

	err = migrateTask(st, cfg, steps[0], func() bool { return false })

	if err == nil || !strings.Contains(err.Error(), "working") {
		t.Errorf("migrateTask: %v, want it skipped for the agent now working", err)
	}
	if got := s.query("SELECT count(*) FROM workflow_run"); got != "0" {
		t.Errorf("%s runs, want none: the check comes before the run starts", got)
	}
	if !s.hasSession("backend/feat") || !exists(old) {
		t.Error("the task was stopped or moved while its agent worked")
	}
}

// A move that fails after the session stopped puts the session back, at
// the old place, rather than leaving a task wisp can't start.
func TestMigrateStartsTheSessionAgainWhenItsMoveFails(t *testing.T) {
	s := migrateSandbox(t, "")
	s.repo("backend")
	old := s.oldLone("backend", "feat")
	s.oldSession("backend/feat", old)
	tasks := s.path("worktrees")
	if err := os.MkdirAll(tasks, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(tasks, 0o555); err != nil { // the move can't make the task's folder
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(tasks, 0o755) }) // best-effort: lets TempDir cleanup run

	out, err := s.wisp(s.home, "migrate", "--yes")

	if err == nil {
		t.Errorf("wisp migrate succeeded:\n%s", out)
	}
	if !exists(old) {
		t.Fatal("the worktree isn't at its old place")
	}
	if !s.hasSession("backend/feat") {
		t.Errorf("the session stopped for the move isn't running again:\n%s\n%s", out, s.tmux("list-sessions"))
	}
	if got := s.query("SELECT state FROM workflow_run WHERE workflow = 'migrate'"); got != "failed" {
		t.Errorf("the run is %q, want failed: undone, holding nothing", got)
	}
}

// When git's repo can't be found, git couldn't follow the move: the step
// fails before anything stops or moves.
func TestMigrateFailsAStepWhoseRepoCantBeFound(t *testing.T) {
	s := migrateSandbox(t, "")
	s.repo("backend")
	old := s.oldLone("backend", "feat")
	s.oldSession("backend/feat", old)
	os.RemoveAll(s.path("src/backend/.git/worktrees/feat"))

	out, err := s.wisp(s.home, "migrate", "--yes")

	if err == nil || !strings.Contains(out, "can't find the backend repo") {
		t.Errorf("wisp migrate: %v, want the step failed for the repo it can't find\n%s", err, out)
	}
	if !exists(old) || !s.hasRecord(old) {
		t.Error("the worktree or its record moved")
	}
	if !s.hasSession("backend/feat") {
		t.Error("its session was stopped")
	}
}

func TestMigrateRefusesToRunTwiceAtOnce(t *testing.T) {
	s := migrateSandbox(t, "")
	s.repo("backend")
	old := s.oldLone("backend", "feat")
	if err := os.MkdirAll(s.path("state/wisp"), 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(s.path("state/wisp/migrate.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}

	out, err := s.wisp(s.home, "migrate", "--yes")

	if err == nil || !strings.Contains(out, "already running") {
		t.Errorf("wisp migrate beside another: %v, want a refusal\n%s", err, out)
	}
	if !exists(old) {
		t.Error("it moved the worktree")
	}
}

func TestMigrateNameMovesOneOfTwoSameNamedWorktreesUnderANewName(t *testing.T) {
	s := migrateSandbox(t, "")
	s.repo("backend")
	s.repo("frontend")
	b := s.oldLone("backend", "feat")
	f := s.oldLone("frontend", "feat")

	plan := s.migrate("--name", "backend/feat=feat-backend")
	if !strings.Contains(plan, s.path("worktrees/feat-backend/backend")) {
		t.Errorf("the plan doesn't show the rename:\n%s", plan)
	}
	s.migrate("--yes", "--name", "backend/feat=feat-backend")

	nb, nf := s.path("worktrees/feat-backend/backend"), s.path("worktrees/feat/frontend")
	for old, wt := range map[string]string{b: nb, f: nf} {
		if exists(old) || !exists(wt) || !s.hasRecord(wt) {
			t.Errorf("%s didn't move to %s: %+v", old, wt, s.listAll())
		}
	}
	if br := s.run(nb, "git", "branch", "--show-current"); br != "feat" {
		t.Errorf("the renamed task's branch is %q, want it kept as feat", br)
	}
	st := s.store()
	defer st.Close()
	if tk, err := task.FindTask(st, "feat-backend"); err != nil || tk.Folder != s.path("worktrees/feat-backend") {
		t.Errorf("task feat-backend: %+v, %v", tk, err)
	}
}

func TestMigrateSaysWhatNameToGiveAWorktreeNamedLikeARepo(t *testing.T) {
	s := migrateSandbox(t, "")
	s.repo("ws")
	old := s.oldLone("ws", "ws")

	out := s.migrate("--yes")
	if !strings.Contains(out, "rerun with --name ws/ws=ws-ws") {
		t.Errorf("the skip doesn't give the flag to use:\n%s", out)
	}
	if !exists(old) {
		t.Fatal("it moved")
	}

	s.migrate("--yes", "--name", "ws=ws-task")
	if wt := s.path("worktrees/ws-task/ws"); !exists(wt) || !s.hasRecord(wt) {
		t.Errorf("ws/ws didn't move to %s", wt)
	}
}

// A renamed move cut short after the folder moved is finished by the
// next run, with --name or without it.
func TestMigrateFinishesARenamedMoveCutShortWithoutTheName(t *testing.T) {
	s := migrateSandbox(t, "")
	s.repo("backend")
	old := s.oldLone("backend", "feat")
	s.at19(`UPDATE task SET migrate_name = 'feat-b' WHERE name = 'backend/feat'`)
	wt := s.path("worktrees/feat-b/backend")
	if err := os.MkdirAll(filepath.Dir(wt), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(old, wt); err != nil {
		t.Fatal(err)
	}

	s.migrate("--yes")

	if !s.hasRecord(wt) {
		t.Errorf("the record wasn't moved to %s: %+v", wt, s.listAll())
	}
	if exists(s.path("worktrees/feat")) {
		t.Error("a task feat was made")
	}
}

// A Claude you started yourself in the folder isn't wisp's to resume.
func TestMigrateSaysToRestartAClaudeStartedByHand(t *testing.T) {
	s := migrateSandbox(t, "")
	s.repo("backend")
	old := s.oldLone("backend", "feat")
	s.write("bin/claude", "#!/bin/sh\nsleep 600\n")
	if err := os.Chmod(s.path("bin/claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(s.path("bin/claude"))
	cmd.Dir = old
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }) // teardown: the process may be gone already

	out := s.migrate("--yes")

	if !strings.Contains(out, "started yourself") || !strings.Contains(out, "restart it in "+s.path("worktrees/feat")) {
		t.Errorf("wisp migrate doesn't say to restart the Claude started by hand:\n%s", out)
	}
}

// A session an earlier run stopped, cut short before the move, starts
// again where it was when this run can't move the task either.
func TestMigrateStartsAgainASessionAnEarlierRunStoppedWhenTheMoveFails(t *testing.T) {
	s := migrateSandbox(t, "")
	s.repo("backend")
	old := s.oldLone("backend", "feat")
	s.oldSession("backend/feat", old)
	if out, err := s.wisp(s.home, "snapshot"); err != nil {
		t.Fatalf("wisp snapshot: %v\n%s", err, out)
	}
	s.tmux("kill-session", "-t", "=backend/feat:")
	s.at19(`UPDATE task SET migrate_rebuild = 1 WHERE name = 'backend/feat'`)
	os.RemoveAll(s.path("src/backend/.git/worktrees/feat"))

	out, err := s.wisp(s.home, "migrate", "--yes")

	if err == nil || !exists(old) {
		t.Fatalf("wisp migrate: %v, want the step failed with the worktree left\n%s", err, out)
	}
	if !s.hasSession("backend/feat") {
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
	s.repo("backend")
	s.repo("frontend")
	s.oldLone("backend", "feat")
	s.migrate("--yes", "--name", "backend/feat=feat-b")
	if !exists(s.path("worktrees/feat-b/backend")) {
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
	if wt := s.path("worktrees/other/frontend"); !exists(wt) || !s.hasRecord(wt) {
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
	s.repo("backend")
	old := s.oldLone("backend", "feat")
	s.at19(`UPDATE task SET migrate_name = 'feat-b' WHERE name = 'backend/feat'`)
	os.RemoveAll(s.path("src/backend/.git/worktrees/feat"))

	out, err := s.wisp(s.home, "migrate", "--yes")

	if err == nil || !exists(old) || !strings.Contains(out, "couldn't follow its move") {
		t.Fatalf("wisp migrate: %v, want the repo check failed with the worktree left\n%s", err, out)
	}
	if got := s.query("SELECT state || ' ' || json_extract(input, '$.name') FROM workflow_run WHERE workflow = 'migrate'"); got != "parked feat-b" {
		t.Errorf("the converted run is %q, want it left parked, moving as feat-b", got)
	}
}

// A Ctrl-C while wisp migrate checks a task, before its run starts, stops
// the migrate there: no run starts, and nothing moves.
func TestMigrateStoppedDuringATasksChecksStartsNoRun(t *testing.T) {
	s := migrateSandbox(t, "")
	s.repo("backend")
	old := s.oldLone("backend", "feat")
	cfg, err := config.LoadFromPath(s.path(".config/wisp/config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	st := s.store()
	defer st.Close()
	steps, err := migratePlan(st, cfg, func(*task.Worktree) []string { return nil })
	if err != nil || len(steps) != 1 || steps[0].Skip != "" {
		t.Fatalf("plan: %+v, %v", steps, err)
	}

	err = migrateTask(st, cfg, steps[0], func() bool { return true }) // a Ctrl-C came

	if !errors.Is(err, errMigrateStopped) {
		t.Errorf("migrateTask: %v, want it stopped", err)
	}
	if got := s.query("SELECT count(*) FROM workflow_run"); got != "0" {
		t.Errorf("%s runs, want none", got)
	}
	if !exists(old) || !s.hasRecord(old) {
		t.Error("the task moved")
	}
}

// A Ctrl-C reaches the git and lsof wisp migrate runs to check a task,
// which then fail: that is the Ctrl-C, not a failed check, so the migrate
// stops and leaves the run cut short as it was, rather than undo it for
// that check.
func TestMigrateStoppedWhileACheckFailsLeavesTheRunAsItWas(t *testing.T) {
	s := migrateSandbox(t, "")
	s.repo("backend")
	old := s.oldLone("backend", "feat")
	s.at19(`UPDATE task SET migrate_rebuild = 1 WHERE name = 'backend/feat'`)
	cfg, err := config.LoadFromPath(s.path(".config/wisp/config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	st := s.store() // migration 20 runs here
	defer st.Close()
	os.RemoveAll(s.path("src/backend/.git/worktrees/feat")) // the repo check fails
	steps, err := migratePlan(st, cfg, func(*task.Worktree) []string { return nil })
	if err != nil || len(steps) != 1 || steps[0].Run == nil {
		t.Fatalf("plan: %+v, %v", steps, err)
	}

	err = migrateTask(st, cfg, steps[0], func() bool { return true }) // a Ctrl-C came

	if !errors.Is(err, errMigrateStopped) {
		t.Errorf("migrateTask: %v, want it stopped", err)
	}
	if got := s.query("SELECT state FROM workflow_run WHERE workflow = 'migrate'"); got != "parked" {
		t.Errorf("the converted run is %q, want it left parked", got)
	}
	if !exists(old) {
		t.Error("the worktree moved")
	}
}

// wisp workflow resume of a migrate run before its records moved checks
// again for agents, as wisp migrate does: one working refuses, with wisp
// migrate's message, and the run stays parked.
func TestResumingAMigrateRunChecksForAgentsFirst(t *testing.T) {
	s := migrateSandbox(t, "")
	s.repo("backend")
	old := s.oldLone("backend", "feat")
	s.oldSession("backend/feat", old)
	s.at19(`UPDATE task SET migrate_name = 'feat' WHERE name = 'backend/feat'`)
	st := s.store() // migration 20 runs here
	pane := s.pane("backend/feat", "terminal")
	s.tmux("set-option", "-p", "-t", pane, "@ws_pane", fakePane(1))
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

	out, err := s.wisp(s.home, "workflow", "resume", id)

	if err == nil || !strings.Contains(out, "an agent in it is working") {
		t.Errorf("wisp workflow resume: %v, want it refused for the agent working\n%s", err, out)
	}
	if got := s.query("SELECT state FROM workflow_run WHERE display_id = '" + id + "'"); got != "parked" {
		t.Errorf("the run is %q, want still parked", got)
	}
	if !s.hasSession("backend/feat") || !exists(old) {
		t.Error("the task was stopped or moved while its agent worked")
	}
}

// wisp workflow resume of a migrate run tags a running session of the
// task's name that has no tag, made before sessions were tagged, as wisp
// migrate does, so the run stops it as the task's.
func TestResumingAMigrateRunTagsAnUntaggedSessionOfItsName(t *testing.T) {
	s := migrateSandbox(t, "")
	s.repo("backend")
	old := s.oldLone("backend", "feat")
	s.tmux("new-session", "-d", "-s", "backend/feat", "-n", "terminal", "-c", old) // no @ws_session
	if out, err := s.wisp(s.home, "snapshot"); err != nil {
		t.Fatalf("wisp snapshot: %v\n%s", err, out)
	}
	s.at19(`UPDATE task SET migrate_name = 'feat' WHERE name = 'backend/feat'`)
	if out, err := s.wisp(s.home, "workflow", "list"); err != nil { // migration 20 runs here
		t.Fatalf("wisp workflow list: %v\n%s", err, out)
	}
	id := s.query("SELECT display_id FROM workflow_run WHERE workflow = 'migrate'")

	out, err := s.wisp(s.home, "workflow", "resume", id)

	if err != nil {
		t.Fatalf("wisp workflow resume: %v\n%s", err, out)
	}
	if got := s.query("SELECT state FROM workflow_run WHERE display_id = '" + id + "'"); got != "completed" {
		t.Errorf("the run is %q, want completed:\n%s", got, out)
	}
	if !s.hasRecord(s.path("worktrees/feat/backend")) || !s.hasSession("feat") || s.hasSession("backend/feat") {
		t.Errorf("feat wasn't moved, or its session wasn't stopped and started again as feat:\n%s", s.tmux("list-sessions"))
	}
}
