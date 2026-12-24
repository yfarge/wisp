package e2e

import (
	"crypto/rand"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"wisp/lib/common/actor"
	"wisp/lib/common/proc"
	"wisp/lib/common/shellquote"
	"wisp/lib/domain-agent/agent"
	agentcaller "wisp/lib/domain-agent/caller"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
	"wisp/lib/testkit"
)

// These run wisp as Claude Code would run it for an agent: with AI_AGENT
// set (testkit.AgentEnv). An agent with a task of its own runs in its task's pane
// (AsAgentIn), as its task comes from the pane its process runs under.

// asAgent runs wisp, from dir, as an agent that isn't in any pane.
func (s *sandbox) asAgent(dir string, args ...string) (string, error) {
	return s.WispWith(asAgent(nil), dir, args...)
}

// asAgentOf runs wisp as the agent in pane, from dir; pane "" is an agent
// that isn't in any pane.
func (s *sandbox) asAgentOf(pane, dir string, args ...string) (string, error) {
	if pane == "" {
		return s.asAgent(dir, args...)
	}
	return s.AsAgentIn(pane, dir, nil, args...)
}

func TestAnAgentsAddNeverSwitchesTheClient(t *testing.T) {
	s := newSandbox(t, "")
	s.Repo("backend")
	s.Attach("keep")
	socket := s.Tmux("display-message", "-p", "#{socket_path}")

	// As from a shell inside tmux, where wisp add would switch the client.
	out, err := s.WispWith(asAgent([]string{"TMUX=" + socket + ",1,0"}), s.Path("src/backend"), "add", "feat")
	if err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	if !s.HasSession("feat") {
		t.Fatal("feat's session isn't running")
	}
	if got := s.Tmux("list-clients", "-F", "#{client_session}"); got != "keep" {
		t.Errorf("the client is on %q, want keep: an agent's add switched it", got)
	}
}

func TestAgentsCantArchiveRemoveRenameResumeOrPick(t *testing.T) {
	s := taskSandbox(t, "")
	for _, args := range [][]string{
		{"archive", "cache-tab"},
		{"remove", "cache-tab"},
		{"rename", "cache-tab", "fix-login"},
		{"resume", "cache-tab", "--no-attach"},
		{"resume", "--all", "--no-attach"},
		{"pick"},
	} {
		out, err := s.asAgent(s.Home, args...)
		if err == nil || !strings.Contains(out, "agents can't") || !strings.Contains(out, "ask the user") {
			t.Errorf("an agent's wisp %v: err = %v, want a refusal saying agents can't\n%s", args, err, out)
		}
	}
	if !s.HasSession("cache-tab") {
		t.Error("cache-tab's session stopped")
	}
	if got := s.archivedByRepo("cache-tab"); len(got) != 2 || got["backend"] || got["frontend"] {
		t.Errorf("cache-tab's worktrees: %v, want backend and frontend, not archived", got)
	}
}

func TestAnAgentCanRemoveOnlyAWorktreeItAdded(t *testing.T) {
	s := newSandbox(t, testkit.AgentShell)
	s.Repo("backend")
	s.Repo("frontend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	agent := s.Pane("feat", "agent")
	if out, err := s.AsAgentIn(agent, s.Path("src/frontend"), nil, "add", "feat", "--repos", "frontend"); err != nil {
		t.Fatalf("the agent's wisp add --repos frontend: %v\n%s", err, out)
	}
	backend, frontend := s.Path("worktrees/feat/backend"), s.Path("worktrees/feat/frontend")
	if !s.HasRecord(frontend) {
		t.Fatal("the agent's add didn't add frontend")
	}

	for _, c := range []struct {
		name, pane string
		args       []string
	}{
		{"the user's worktree", agent, []string{"remove", "feat/backend"}},
		{"the user's worktree, forced", agent, []string{"remove", "--force", "feat/backend"}},
		{"its own worktree, forced", agent, []string{"remove", "--force", "feat/frontend"}},
		{"another agent's worktree", "", []string{"remove", "feat/frontend"}},
	} {
		if out, err := s.asAgentOf(c.pane, s.Home, c.args...); err == nil {
			t.Errorf("%s: an agent's wisp %v succeeded, want a refusal\n%s", c.name, c.args, out)
		}
	}
	if !s.HasRecord(backend) || !s.HasRecord(frontend) {
		t.Fatal("a refused remove removed a worktree")
	}

	if out, err := s.AsAgentIn(agent, s.Home, nil, "remove", "feat/frontend"); err != nil {
		t.Fatalf("the agent's wisp remove feat/frontend: %v\n%s", err, out)
	}
	if s.HasRecord(frontend) {
		t.Error("frontend is still there")
	}
	if !s.HasRecord(backend) {
		t.Error("backend went too")
	}
}

func TestAnAgentCantAddIntoAnotherExistingTask(t *testing.T) {
	s := newSandbox(t, testkit.AgentShell)
	s.Repo("backend")
	s.Repo("frontend")
	for _, args := range [][]string{
		{"add", "trim-logs", "--no-attach"},
		{"archive", "trim-logs"},
		{"add", "other", "--no-attach"},
	} {
		if out, err := s.Wisp(s.Path("src/backend"), args...); err != nil {
			t.Fatalf("wisp %v: %v\n%s", args, err, out)
		}
	}

	const addRefusal = "agents can't add a repo to that task: it's outside their task and its sub tasks; ask the user"
	for _, pane := range []string{"", s.Pane("other", "agent")} {
		out, err := s.asAgentOf(pane, s.Path("src/frontend"), "add", "trim-logs", "--no-attach")
		if err == nil || !strings.Contains(out, addRefusal) {
			t.Errorf("an agent's wisp add trim-logs (pane %q): err = %v, want %q\n%s", pane, err, addRefusal, out)
		}
	}
	if s.HasSession("trim-logs") {
		t.Error("trim-logs was resumed")
	}
	if got := s.archivedByRepo("trim-logs"); len(got) != 1 || !got["backend"] {
		t.Errorf("trim-logs's worktrees: %v, want backend alone, archived", got)
	}
}

func TestAnAgentsAddSaysWhatToDoNext(t *testing.T) {
	s := newSandbox(t, "setup = [\"true\"]\n[[windows]]\nname = \"terminal\"\ncommand = \"\"\n")
	s.Repo("frontend")
	out, err := s.asAgent(s.Path("src/frontend"), "add", "feat")
	if err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	for _, want := range []string{s.Path("worktrees/feat/frontend"), "frontend:setup", "wisp setup --wait feat/frontend"} {
		if !strings.Contains(out, want) {
			t.Errorf("an agent's wisp add says:\n%s\nwant it to say %q", out, want)
		}
	}
}

func TestWindowsOpenedByAnAgentDontCountAsTheAgent(t *testing.T) {
	const twoShells = "[[windows]]\nname = \"terminal\"\ncommand = \"\"\n[[windows]]\nname = \"logs\"\ncommand = \"\"\n"
	for _, c := range []struct {
		name   string
		server func(s *sandbox)
	}{
		// The agent's add starts tmux, which keeps the environment it
		// started with.
		{"a server the agent's add starts", func(s *sandbox) { s.Tmux("kill-server") }},
		{"a server started under an agent", func(s *sandbox) { s.underAnAgentsServer() }},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newSandbox(t, twoShells)
			s.Repo("backend")
			c.server(s)
			if out, err := s.asAgent(s.Path("src/backend"), "add", "feat", "--no-attach"); err != nil {
				t.Fatalf("wisp add: %v\n%s", err, out)
			}
			// The session's first window and one opened in it after.
			s.noAgentVars("feat", "backend:terminal", "backend:logs")
		})
	}
}

// A session brought back is opened as wisp add opens one.
func TestResumedWindowsDontCountAsAnAgent(t *testing.T) {
	s := newSandbox(t, "[[windows]]\nname = \"terminal\"\ncommand = \"\"\n[[windows]]\nname = \"logs\"\ncommand = \"\"\n")
	s.Repo("backend")
	for _, args := range [][]string{{"add", "feat", "--no-attach"}, {"archive", "feat"}} {
		if out, err := s.Wisp(s.Path("src/backend"), args...); err != nil {
			t.Fatalf("wisp %v: %v\n%s", args, err, out)
		}
	}
	s.underAnAgentsServer()
	if out, err := s.Wisp(s.Home, "resume", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp resume: %v\n%s", err, out)
	}
	s.noAgentVars("feat", "backend:terminal", "backend:logs")
}

// underAnAgentsServer gives the sandbox's tmux server the environment of
// one started under an agent: every one of actor.AgentVars, which it hands
// to the windows opened in it.
func (s *sandbox) underAnAgentsServer() {
	s.T.Helper()
	s.Tmux("set-environment", "-g", "CLAUDECODE", "1")
	s.Tmux("set-environment", "-g", "AI_AGENT", "claude-code")
	s.Tmux("set-environment", "-g", "WISP_AGENT", "wa1.qid::agent:00000000-0000-7000-8000-000000000001.AAAAAAAAAAAAAAAAAAAAAA")
}

// noAgentVars checks that the shells in a session's windows have none of
// an agent's variables (actor.AgentVars).
func (s *sandbox) noAgentVars(session string, windows ...string) {
	s.T.Helper()
	for _, window := range windows {
		file := s.Path(session + "-" + strings.ReplaceAll(window, ":", "-") + ".env")
		s.TypeIn(s.Pane(session, window), "env > "+file+".tmp && mv "+file+".tmp "+file)
		s.WaitFor(window+"'s environment", func() bool { return testkit.Exists(file) })
		b, err := os.ReadFile(file)
		if err != nil {
			s.T.Fatal(err)
		}
		for _, line := range strings.Split(string(b), "\n") {
			name, _, _ := strings.Cut(line, "=")
			if slices.Contains(actor.AgentVars(), name) {
				s.T.Errorf("%s has %s", window, line)
			}
		}
	}
}

// Removing a task's last worktree removes the task, which is the user's
// call, even when the agent added that worktree.
func TestAnAgentCantRemoveItsTasksLastWorktree(t *testing.T) {
	s := newSandbox(t, testkit.AgentShell)
	s.Repo("backend")
	s.Repo("frontend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	agent := s.Pane("feat", "agent")
	if out, err := s.AsAgentIn(agent, s.Path("src/frontend"), nil, "add", "feat", "--repos", "frontend"); err != nil {
		t.Fatalf("the agent's wisp add --repos frontend: %v\n%s", err, out)
	}
	if out, err := s.Wisp(s.Home, "remove", "feat/backend"); err != nil {
		t.Fatalf("wisp remove feat/backend: %v\n%s", err, out)
	}
	frontend := s.Path("worktrees/feat/frontend")

	out, err := s.AsAgentIn(agent, s.Home, nil, "remove", "feat/frontend")
	if err == nil || !strings.Contains(out, "agents can't") {
		t.Errorf("an agent's wisp remove feat/frontend: err = %v, want a refusal saying agents can't\n%s", err, out)
	}
	if !s.HasSession("feat") {
		t.Error("feat's session stopped")
	}
	if !s.HasRecord(frontend) {
		t.Error("frontend's record went")
	}
	if !testkit.Exists(frontend) {
		t.Error("frontend's folder went")
	}
}

// The user archives a task while its agent's add is still running (here,
// from git's post-checkout hook as the add makes the new worktree): the
// add's run holds the task, so the archive is refused as busy, and changes
// nothing (Decision 12). The add finishes with the session running, and
// the archive after it stops the task whole. (An add that finds its task
// archived meanwhile, as before archive took the task's lock, keeps the
// new worktree archived: domain-orchestration/add's
// TestAnAgentsJoinToATaskStoppedMeanwhileKeepsItStopped.)
func TestYourArchiveDuringAnAgentsAddIsRefusedAsBusy(t *testing.T) {
	s := newSandbox(t, "")
	s.Write(".config/wisp/config.toml", fmt.Sprintf("tasks_dir = %q\nsetup = [\"true\"]\n", s.Path("worktrees"))+testkit.AgentShell)
	s.Repo("backend")
	s.Repo("frontend")
	// The hook runs under the agent's pane; the user's archive is made as
	// from outside tmux, so it would stop the session rather than switch
	// a client.
	s.Write("src/frontend/.git/hooks/post-checkout", "#!/bin/sh\nif test -e $HOME/archive-now; then rm $HOME/archive-now; "+
		"env -u CLAUDECODE -u AI_AGENT -u TMUX -u TMUX_PANE -u GIT_DIR -u GIT_WORK_TREE -u GIT_INDEX_FILE WISP_FORBID_STORE=1 "+s.Bin+" archive feat >$HOME/archive.out 2>&1; "+
		"echo $? >$HOME/archive.code; fi; true\n")
	if err := os.Chmod(s.Path("src/frontend/.git/hooks/post-checkout"), 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	pane := s.Pane("feat", "agent")
	s.Write("archive-now", "")

	out, err := s.AsAgentOutlivingItsPane(pane, s.Path("worktrees/feat"), nil, "add", "--repos", "frontend")
	if err != nil {
		t.Fatalf("the agent's add: %v\n%s", err, out)
	}
	if testkit.Exists(s.Path("archive-now")) {
		t.Fatal("the hook didn't run wisp archive")
	}
	code, _ := os.ReadFile(s.Path("archive.code"))
	said, _ := os.ReadFile(s.Path("archive.out"))
	if strings.TrimSpace(string(code)) != "1" || !strings.Contains(string(said), "feat is busy: add run ") {
		t.Errorf("the archive during the add exited %q, saying:\n%s\nwant 1, saying feat is busy with the add", code, said)
	}
	if !s.HasSession("feat") {
		t.Error("feat's session stopped")
	}
	if got := s.archivedByRepo("feat"); len(got) != 2 || got["backend"] || got["frontend"] {
		t.Errorf("feat's worktrees: %v, want backend and frontend, neither archived", got)
	}
	if strings.Contains(out, "archived") {
		t.Errorf("the add says the task was archived:\n%s", out)
	}

	if out, err := s.Wisp(s.Home, "archive", "feat"); err != nil {
		t.Fatalf("wisp archive after the add: %v\n%s", err, out)
	}
	if s.HasSession("feat") {
		t.Error("feat's session still runs after the archive")
	}
	if got := s.archivedByRepo("feat"); len(got) != 2 || !got["backend"] || !got["frontend"] {
		t.Errorf("feat's worktrees: %v, want backend and frontend, both archived", got)
	}
}

// An agent's add to a sub task the user archived keeps the new worktree
// archived with the task, and never set up; the user's resume sets it up.
func TestResumeSetsUpAWorktreeAnAgentAddedToAnArchivedTask(t *testing.T) {
	s := newSandbox(t, "setup = [\"true\"]\n"+testkit.AgentShell)
	s.Repo("backend")
	s.Repo("frontend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "P", "--no-attach"); err != nil {
		t.Fatalf("wisp add P: %v\n%s", err, out)
	}
	agent := s.Pane("P", "agent")
	if out, err := s.AsAgentIn(agent, "", nil, "add", "C", "--repos", "backend", "--no-attach"); err != nil {
		t.Fatalf("P's agent's wisp add C: %v\n%s", err, out)
	}
	if out, err := s.Wisp(s.Home, "archive", "C"); err != nil {
		t.Fatalf("wisp archive C: %v\n%s", err, out)
	}

	out, err := s.AsAgentIn(agent, "", nil, "add", "C", "--repos", "frontend")
	if err != nil {
		t.Fatalf("P's agent's wisp add C --repos frontend: %v\n%s", err, out)
	}
	if s.HasSession("C") {
		t.Error("the agent's add brought the archived task back")
	}
	if got := s.archivedByRepo("C"); len(got) != 2 || !got["backend"] || !got["frontend"] {
		t.Errorf("C's worktrees: %v, want backend and frontend, both archived", got)
	}
	if !strings.Contains(out, "archived") {
		t.Errorf("the add doesn't say the task is archived:\n%s", out)
	}

	if out, err := s.Wisp(s.Path("src/backend"), "resume", "C", "--no-attach"); err != nil {
		t.Fatalf("wisp resume: %v\n%s", err, out)
	}
	if out, err := s.Wisp(s.Path("src/backend"), "setup", "--wait", "C/frontend"); err != nil {
		t.Fatalf("wisp setup --wait: %v\n%s", err, out)
	}
	if n := s.succeededSetups("C", "frontend"); n == 0 {
		t.Error("resume didn't set up the worktree the agent added while the task was archived")
	}
}

// The task's session stops while its agent's add is still running, but the
// task isn't archived: the add keeps the new worktree, not archived, and
// doesn't bring the session back.
func TestAnAgentsAddKeepsANewWorktreeOfAStoppedTaskUnarchived(t *testing.T) {
	s := newSandbox(t, testkit.AgentShell)
	s.Repo("backend")
	s.Repo("frontend")
	s.Write("src/frontend/.git/hooks/post-checkout", "#!/bin/sh\ntest -e $HOME/stop-now && rm $HOME/stop-now && tmux -L "+s.Sock+" kill-session -t =feat; true\n")
	if err := os.Chmod(s.Path("src/frontend/.git/hooks/post-checkout"), 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	pane := s.Pane("feat", "agent")
	s.Write("stop-now", "")

	out, err := s.AsAgentOutlivingItsPane(pane, s.Path("worktrees/feat"), nil, "add", "--repos", "frontend")
	if err != nil {
		t.Fatalf("the agent's add: %v\n%s", err, out)
	}
	if testkit.Exists(s.Path("stop-now")) {
		t.Fatal("the hook didn't stop the session")
	}
	if s.HasSession("feat") {
		t.Error("the agent's add brought the stopped session back")
	}
	if got := s.archivedByRepo("feat"); len(got) != 2 || got["backend"] || got["frontend"] {
		t.Errorf("feat's worktrees: %v, want backend and frontend, neither archived", got)
	}
	if !strings.Contains(out, "its session stopped meanwhile") {
		t.Errorf("the add doesn't say the session stopped:\n%s", out)
	}
}

// succeededSetups counts a worktree's setup runs that exited 0.
func (s *sandbox) succeededSetups(taskName, repo string) int {
	s.T.Helper()
	st, err := sqlite.Open(s.Path("state/wisp/wisp.db"))
	if err != nil {
		s.T.Fatal(err)
	}
	defer st.Close()
	var n int
	err = st.DB.QueryRow(`SELECT COUNT(*) FROM setup_run WHERE exit_code = 0 AND worktree_id =
		(SELECT w.id FROM worktree w JOIN task_member m ON m.worktree_id = w.id
		WHERE w.repo_name = ? AND m.task_id = (SELECT id FROM task WHERE name = ?))`,
		repo, taskName).Scan(&n)
	if err != nil {
		s.T.Fatal(err)
	}
	return n
}

// An agent's add of a new sub task is cut short after its checkout: wispd
// dies (die). The next wispd finishes the run as it starts, as its stored
// caller, and the agent's add, reaching it again, ends as the run does.
// The agent's next add to that task plans from the task as the finish
// left it (Decision 12): running, so the new repo's windows open in its
// session, and the agent is told of no window that isn't there.
func TestAnAgentsAddCutShortIsFinishedByTheNextWispd(t *testing.T) {
	s := newSandbox(t, "")
	s.Write(".config/wisp/config.toml", fmt.Sprintf("tasks_dir = %q\nsetup = [\"true\"]\n", s.Path("worktrees"))+testkit.AgentShell)
	s.Repo("backend")
	s.Repo("frontend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "P", "--no-attach"); err != nil {
		t.Fatalf("wisp add P: %v\n%s", err, out)
	}
	agent := s.Pane("P", "agent")
	old := s.Wispd
	wait := s.AsAgentStarting(agent, s.Path("src/backend"), []string{"WISP_FAIL_ACTIVITY=add/checkout:backend=die"}, "add", "C")
	if code := old.ExitCode(t); code != -1 {
		t.Fatalf("wispd exited %d, want -1: killed at C's checkout", code)
	}
	if got := s.query("SELECT state FROM workflow_run WHERE task = 'C'"); got != "running" {
		t.Fatalf("C's add is %q, want running: cut short", got)
	}
	if s.HasSession("C") {
		t.Fatal("C's session runs: the add wasn't cut short before its windows")
	}
	id := s.query("SELECT display_id FROM workflow_run WHERE task = 'C'")
	// The add finds wispd gone and asks launchd for it: with the next one
	// slower to start than that, it waits.
	s.WaitFor("the add to kick launchd", func() bool { return s.Launchctl.Kicked() > 0 })
	s.RestartWispd() // what launchd does
	if out, err := wait(); err != nil {
		t.Fatalf("the agent's add of C, once the next wispd finished it: %v\n%s", err, out)
	}
	if want := "wispd: resuming " + id + " (add of C)"; !strings.Contains(s.Wispd.Log(), want) {
		t.Errorf("wispd's log doesn't say %q:\n%s", want, s.Wispd.Log())
	}

	out, err := s.AsAgentIn(agent, s.Path("src/frontend"), nil, "add", "C", "--repos", "frontend")
	if err != nil {
		t.Fatalf("the agent's add of frontend to C: %v\n%s", err, out)
	}
	if strings.Contains(out, "stopped meanwhile") || strings.Contains(out, "cut short") {
		t.Errorf("the add kept C stopped, or says it finished one cut short:\n%s", out)
	}
	windows := s.windowsOf("C")
	for _, w := range []string{"agent", "backend:terminal", "frontend:terminal"} {
		if _, ok := windows[w]; !ok {
			t.Errorf("C has no %s window: %v", w, windows)
		}
	}
	if !strings.Contains(out, "setup: running in the frontend:setup window") {
		t.Errorf("the add doesn't tell the agent of frontend's setup window:\n%s", out)
	}
	if got := s.query("SELECT group_concat(state) FROM workflow_run WHERE task = 'C'"); got != "completed,completed" {
		t.Errorf("C's runs are %q, want both completed", got)
	}
}

// inAgentPane is a sandbox with task feat added, its wispd running, and
// the pane of feat's backend:terminal window, a shell.
func inAgentPane(t *testing.T) (*sandbox, string) {
	t.Helper()
	s := newSandbox(t, "")
	s.Repo("backend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	return s, s.Pane("feat", "backend:terminal")
}

// agentRuns numbers the files of this file's runs in a sandbox.
var agentRuns atomic.Int32

// wrapped types `wisp agent claude -- sh -c script` into pane, as an
// agent window types its command, and waits for it to finish. It gives
// what wisp agent wrote to stderr.
func (s *sandbox) wrapped(pane, script string) string {
	s.T.Helper()
	n := agentRuns.Add(1)
	errFile, done := s.Path(fmt.Sprintf("wrapped-%d.err", n)), s.Path(fmt.Sprintf("wrapped-%d.done", n))
	s.TypeIn(pane, shellquote.Quote(s.Bin)+" agent claude -- sh -c "+shellquote.Quote(script)+" 2>"+shellquote.Quote(errFile)+"; touch "+shellquote.Quote(done))
	s.WaitFor("wisp agent's command to finish", func() bool { return testkit.Exists(done) })
	b, err := os.ReadFile(errFile)
	if err != nil {
		s.T.Fatal(err)
	}
	return string(b)
}

// tokenIn reads the token a wrapped command wrote to file, and checks it
// names the pane's open agent and matches its stored hash.
func (s *sandbox) tokenIn(file, tmuxPane string) string {
	s.T.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		s.T.Fatal(err)
	}
	return s.paneToken(string(b), tmuxPane)
}

// paneToken checks that tok is a token of the pane's open agent: it names
// that agent, matches its stored hash, and caller.Decide takes it for
// that agent, in the pane's task. It gives tok.
func (s *sandbox) paneToken(tok, tmuxPane string) string {
	s.T.Helper()
	id, _, ok := actor.Parse(tok)
	if !ok {
		s.T.Fatalf("the command's WISP_AGENT is %q, want a token", tok)
	}
	st := s.store()
	defer st.Close()
	open := s.query("SELECT a.id FROM agent a JOIN pane p ON p.id = a.pane_id WHERE a.ended_at IS NULL AND p.tmux_pane = '" + tmuxPane + "'")
	if open != id {
		s.T.Fatalf("the pane's open agents are %q, want only the token's, %s", open, id)
	}
	row, found, err := agent.ByID(st.DB, agent.ID(id))
	if err != nil || !found || !row.HasToken || !agentcaller.ClaimOf(tok).Matches(row.TokenHash) {
		s.T.Fatalf("agent %s = %+v, %v, %v: want its stored hash to match the token", id, row, found, err)
	}
	if a := s.decideToken(tok); a.Kind != actor.Agent || a.AgentID != id || a.TaskID == "" {
		s.T.Fatalf("the token decides %+v, want agent %s in its pane's task", a, id)
	}
	return tok
}

// decideToken is who caller.Decide takes a caller that sends tok for.
func (s *sandbox) decideToken(tok string) actor.Actor {
	s.T.Helper()
	st := s.store()
	defer st.Close()
	unread := func() error { return fmt.Errorf("a token's caller needs no ps or tmux") }
	a, err := agentcaller.Decide(agentcaller.Evidence{
		Token: agentcaller.ClaimOf(tok),
		Procs: func() ([]proc.Proc, error) { return nil, unread() },
		Panes: func() ([]tmux.Pane, error) { return nil, unread() },
	}, storeLookups(st))
	if err != nil {
		s.T.Fatalf("deciding a token's caller: %v", err)
	}
	return a
}

// tokenStaysOut checks that a token's secret reached none of: the pane's
// shell, tmux's environment (global, and each session's), wisp.db and its
// WAL, wispd's log and hook.log. Its check of the shell types into the
// pane, so wispd runs after it.
func (s *sandbox) tokenStaysOut(tmuxPane, secret string, sessions ...string) {
	s.T.Helper()
	shell := s.Path(fmt.Sprintf("shell-%d", agentRuns.Add(1)))
	s.TypeIn(tmuxPane, `printf %s "${WISP_AGENT-unset}" > `+shellquote.Quote(shell)+`.tmp && mv `+shellquote.Quote(shell)+`.tmp `+shellquote.Quote(shell))
	s.WaitFor("the pane's shell", func() bool { return testkit.Exists(shell) })
	if b, _ := os.ReadFile(shell); string(b) != "unset" {
		s.T.Errorf("the pane's shell has WISP_AGENT=%q", b)
	}
	envs := [][]string{{"show-environment", "-g"}}
	for _, name := range sessions {
		envs = append(envs, []string{"show-environment", "-t", name})
	}
	for _, args := range envs {
		// -WISP_AGENT marks it removed (tmux.KeepAgentOut).
		if env := s.Tmux(args...); slices.ContainsFunc(strings.Split(env, "\n"), func(l string) bool { return strings.HasPrefix(l, "WISP_AGENT=") }) || strings.Contains(env, secret) {
			s.T.Errorf("tmux %v holds the token:\n%s", args, env)
		}
	}
	for _, f := range []string{"state/wisp/wisp.db", "state/wisp/wisp.db-wal", "state/wisp/logs/hook.log"} {
		if b, _ := os.ReadFile(s.Path(f)); strings.Contains(string(b), secret) {
			s.T.Errorf("%s holds the token's secret", f)
		}
	}
	if s.Wispd != nil && strings.Contains(s.Wispd.Log(), secret) {
		s.T.Error("wispd's log holds the token's secret")
	}
}

// In a wisp task's pane, wisp agent claude -- runs the command in its
// place with a token for the pane's agent, which wispd started.
func TestAgentExecsWithTheToken(t *testing.T) {
	s, pane := inAgentPane(t)
	out := s.Path("out")
	if stderr := s.wrapped(pane, `printf %s "$WISP_AGENT" > `+shellquote.Quote(out)); stderr != "" {
		t.Errorf("wisp agent wrote to stderr: %s", stderr)
	}
	s.tokenIn(out, pane)
}

// The token reaches the command wisp agent runs, and nothing else: not
// the pane's shell, not tmux's environment, not a stored run, not
// wispd's log.
func TestTheTokenStaysOutOfThePanesShell(t *testing.T) {
	s, pane := inAgentPane(t)
	out := s.Path("out")
	// The agent adds a sub task, which stores a run, with the token in
	// its environment.
	s.wrapped(pane, `printf %s "$WISP_AGENT" > `+shellquote.Quote(out)+` && cd `+shellquote.Quote(s.Path("src/backend"))+` && `+shellquote.Quote(s.Bin)+` add feat-sub --no-attach`)
	tok := s.tokenIn(out, pane)
	_, secret, _ := actor.Parse(tok)
	if !s.HasSession("feat-sub") {
		t.Fatal("the agent's add didn't run")
	}

	s.tokenStaysOut(pane, secret, "feat", "feat-sub")
	if n := s.query("SELECT count(*) FROM workflow_run WHERE env LIKE '%" + secret + "%' OR env LIKE '%WISP_AGENT%'"); n != "0" {
		t.Errorf("%s runs store the token, want none", n)
	}
	if n := s.query("SELECT count(*) FROM workflow_run"); n == "0" {
		t.Error("no run was stored: the check above checked nothing")
	}
}

// Without wispd, or outside tmux, wisp agent still runs the command,
// with no token, and says why.
func TestAgentWithoutWispdStillStarts(t *testing.T) {
	s := newSandbox(t, "").WithoutDaemon()
	socket := s.Tmux("display-message", "-p", "#{socket_path}")
	keep := s.Tmux("display-message", "-p", "-t", "=keep:", "#{pane_id}")
	for name, env := range map[string][]string{
		"no wispd":     {"TMUX=" + socket + ",1,0", "TMUX_PANE=" + keep},
		"outside tmux": nil,
	} {
		ran := s.Path(strings.ReplaceAll(name, " ", "-"))
		stdout, stderr, code := s.WispSplit(name, s.Home, env, "", "agent", "claude", "--", "sh", "-c", `printf %s "${WISP_AGENT-none}" > `+shellquote.Quote(ran))
		if code != 0 {
			t.Errorf("%s: exit %d\n%s%s", name, code, stdout, stderr)
		}
		if !strings.HasPrefix(stderr, "wisp: starting without a wisp token: ") || strings.Count(stderr, "\n") != 1 {
			t.Errorf("%s: stderr = %q, want one line saying it starts without a token, and why", name, stderr)
		}
		if b, err := os.ReadFile(ran); err != nil || string(b) != "none" {
			t.Errorf("%s: the command ran with WISP_AGENT %q (%v), want it run without one", name, b, err)
		}
	}
}

// A pane outside every wisp task, or an agent, gets no token: the command
// runs without one, and wisp agent says why.
func TestAgentOutsideAWispPaneOrAsAnAgentStartsWithoutAToken(t *testing.T) {
	s, pane := inAgentPane(t)
	socket := s.Tmux("display-message", "-p", "#{socket_path}")
	keep := s.Tmux("display-message", "-p", "-t", "=keep:", "#{pane_id}")
	for _, c := range []struct {
		name string
		env  []string
		why  string
	}{
		{"a pane outside wisp's tasks", []string{"TMUX=" + socket + ",1,0", "TMUX_PANE=" + keep}, "isn't in a wisp task's session"},
		{"an agent", asAgent([]string{"TMUX=" + socket + ",1,0", "TMUX_PANE=" + pane}), "agents can't start an agent in a pane"},
	} {
		ran := s.Path(strings.ReplaceAll(c.name, " ", "-"))
		_, stderr, code := s.WispSplit(c.name, s.Home, c.env, "", "agent", "claude", "--", "sh", "-c", `printf %s "${WISP_AGENT-none}" > `+shellquote.Quote(ran))
		if code != 0 || !strings.HasPrefix(stderr, "wisp: starting without a wisp token: ") || !strings.Contains(stderr, c.why) {
			t.Errorf("%s: exit %d, stderr %q; want 0 and why: %s", c.name, code, stderr, c.why)
		}
		if b, _ := os.ReadFile(ran); string(b) != "none" {
			t.Errorf("%s: the command ran with WISP_AGENT %q, want none", c.name, b)
		}
	}
}

// A Claude wisp agent started reports its own SessionStart: the agent
// wispd started for it goes on, and its token still matches, whatever
// Claude's source. Here a startup, then a /resume of a conversation whose
// agent has ended, which would otherwise reopen that agent.
func TestAWrappedStartIsOneAgent(t *testing.T) {
	s, pane := inAgentPane(t)
	s.claudeHook(pane, "SessionStart", `"source":"startup"`)         // a Claude you started, in conversation C
	s.claudeHook(pane, "SessionEnd", `"reason":"prompt_input_exit"`) // it quits: its agent ends
	out := s.Path("out")
	script := `printf %s "$WISP_AGENT" > ` + shellquote.Quote(out)
	for _, c := range []struct{ name, fields string }{
		{"startup.json", `"session_id":"D","source":"startup"`},
		{"resume.json", `"session_id":"C","source":"resume"`},
	} {
		s.Write(c.name, `{`+c.fields+`,"transcript_path":"`+s.Path("c.jsonl")+`","cwd":"`+s.Path("worktrees/feat/backend")+`"}`)
		script += ` && ` + shellquote.Quote(s.Bin) + ` hook claude SessionStart < ` + shellquote.Quote(s.Path(c.name))
	}
	s.wrapped(pane, script)
	s.tokenIn(out, pane)
}

// sessionStartIn runs wisp's SessionStart hook for a Claude you started
// in pane, as Claude Code runs it: typed into the pane's shell, so it runs
// under the pane's processes, with testkit.AgentEnv, Claude's env file in
// CLAUDE_ENV_FILE ("" for none), env's VAR=value pairs, and a payload of
// fields (its session_id and source) on its input. It gives the hook's
// output, and an error when it exits non-zero. It doesn't start wispd: a
// test that wants it calls s.StartWispd first (F23).
func (s *sandbox) sessionStartIn(pane, envFile, fields string, env ...string) (string, error) {
	s.T.Helper()
	name := fmt.Sprintf("session-start-%d.json", agentRuns.Add(1))
	s.Write(name, `{`+fields+`,"transcript_path":"`+s.Path("c.jsonl")+`","cwd":"`+s.Path("worktrees/feat/backend")+`"}`)
	words := []string{"env", testkit.AgentEnv}
	if envFile != "" {
		words = append(words, shellquote.Quote("CLAUDE_ENV_FILE="+envFile))
	}
	for _, w := range append(env, s.Bin, "hook", "claude", "SessionStart") {
		words = append(words, shellquote.Quote(w))
	}
	return s.RunTyped(pane, strings.Join(words, " ")+" < "+shellquote.Quote(s.Path(name)), false, "SessionStart")
}

// envTokens are the tokens Claude's env file exports as WISP_AGENT, one
// for each line that does.
func envTokens(t *testing.T, file string) []string {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var toks []string
	for _, line := range strings.Split(string(b), "\n") {
		if tok, ok := strings.CutPrefix(line, "export WISP_AGENT="); ok {
			toks = append(toks, tok)
		}
	}
	return toks
}

// oneToken is the one token Claude's env file exports; it fails the test
// when there isn't exactly one.
func oneToken(t *testing.T, file string) string {
	t.Helper()
	toks := envTokens(t, file)
	if len(toks) != 1 {
		b, _ := os.ReadFile(file)
		t.Fatalf("Claude's env file exports WISP_AGENT %d times, want once:\n%s", len(toks), b)
	}
	return toks[0]
}

// A Claude you start yourself in a wisp task's pane gets its pane's
// agent's token at SessionStart, in Claude's env file, which Claude Code
// sources for its Bash tool: one export WISP_AGENT= line. A /clear that
// sees the same file (Claude Code's hooks get Claude's environment, not
// the file's exports), whose token still works, adds or replaces
// nothing; a file whose token is dead loses it; a Claude that holds a
// token already gets nothing. The token goes nowhere else.
func TestSessionStartWritesTheTokenToClaudesEnvFile(t *testing.T) {
	s, pane := inAgentPane(t)
	s.StartWispd() // the hook is typed into the pane (F23)
	envFile := s.Path("claude-env.sh")
	if out, err := s.sessionStartIn(pane, envFile, `"session_id":"A","source":"startup"`); err != nil {
		t.Fatalf("SessionStart: %v\n%s", err, out)
	}
	tok := s.paneToken(oneToken(t, envFile), pane)
	before, _ := os.ReadFile(envFile)

	if out, err := s.sessionStartIn(pane, envFile, `"session_id":"B","source":"clear"`); err != nil {
		t.Fatalf("SessionStart after /clear: %v\n%s", err, out)
	}
	if after, _ := os.ReadFile(envFile); string(after) != string(before) {
		t.Errorf("after /clear, Claude's env file is\n%s\nwant it as it was:\n%s", after, before)
	}
	s.paneToken(tok, pane)

	// An env file whose token is dead loses its line. The pane's agent
	// holds a token already (409), so it gets no other: the parent check
	// decides, and the agent's token stays as it was.
	stale := s.Path("claude-env-stale.sh")
	id, _, _ := actor.Parse(tok)
	forged, _, err := actor.Issue(id, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s.Write("claude-env-stale.sh", "export A=1\nexport WISP_AGENT="+forged+"\n")
	if out, err := s.sessionStartIn(pane, stale, `"session_id":"B","source":"clear"`); err != nil {
		t.Fatalf("SessionStart with a dead token in Claude's env file: %v\n%s", err, out)
	}
	if b, _ := os.ReadFile(stale); string(b) != "export A=1\n" {
		t.Errorf("after a 409, Claude's env file is %q, want its dead line gone and no other", b)
	}
	s.paneToken(tok, pane)

	held := s.Path("claude-env-held.sh")
	if out, err := s.sessionStartIn(pane, held, `"session_id":"B","source":"clear"`, "WISP_AGENT="+tok); err != nil {
		t.Fatalf("SessionStart of a Claude holding a token: %v\n%s", err, out)
	}
	if b, _ := os.ReadFile(held); len(b) != 0 {
		t.Errorf("a Claude holding a token got an env file of\n%s\nwant nothing", b)
	}
	s.paneToken(tok, pane)

	_, secret, _ := actor.Parse(tok)
	s.tokenStaysOut(pane, secret, "feat")
}

// With wispd down, SessionStart spools its event and exits 0, and writes
// no token; wispd records the pane's agent when it starts. The next
// SessionStart with wispd up writes one.
func TestSessionStartWithWispdDownWritesNoToken(t *testing.T) {
	s, pane := inAgentPane(t)
	s.StopWispd()
	envFile := s.Path("claude-env.sh")
	if out, err := s.sessionStartIn(pane, envFile, `"session_id":"A","source":"startup"`); err != nil {
		t.Fatalf("SessionStart with wispd down: %v, want exit 0\n%s", err, out)
	}
	if toks := envTokens(t, envFile); len(toks) != 0 {
		t.Errorf("with wispd down, Claude's env file exports WISP_AGENT=%v, want no token", toks)
	}
	if n := len(s.spooled()); n != 1 {
		t.Errorf("with wispd down, spool/new holds %d envelopes, want the SessionStart", n)
	}
	if b, _ := os.ReadFile(s.Path("state/wisp/logs/hook.log")); !strings.Contains(string(b), "giving Claude its wisp token: ") {
		t.Errorf("hook.log doesn't say why Claude has no token:\n%s", b)
	}

	s.StartWispd() // drains the spool before it serves
	if s.agentColumn(pane, "id") == "" {
		t.Error("once wispd started, the spooled SessionStart recorded no agent for the pane")
	}
	if out, err := s.sessionStartIn(pane, envFile, `"session_id":"A","source":"clear"`); err != nil {
		t.Fatalf("SessionStart with wispd up: %v\n%s", err, out)
	}
	s.paneToken(oneToken(t, envFile), pane)
}

// A /resume of a conversation whose agent has ended reopens that agent,
// which holds no token: the one it held stays dead. The SessionStart
// that reopens it replaces the dead token in Claude's env file with a new
// one.
func TestAResumedAgentGetsANewTokenAtSessionStart(t *testing.T) {
	s, pane := inAgentPane(t)
	s.StartWispd() // the hook is typed into the pane (F23)
	first := s.Path("claude-env-a.sh")
	if out, err := s.sessionStartIn(pane, first, `"session_id":"A","source":"startup"`); err != nil {
		t.Fatalf("SessionStart of A: %v\n%s", err, out)
	}
	old := s.paneToken(oneToken(t, first), pane)
	s.claudeHook(pane, "SessionEnd", `"reason":"prompt_input_exit"`) // A's Claude quits: its agent ends

	second := s.Path("claude-env-b.sh")
	if out, err := s.sessionStartIn(pane, second, `"session_id":"B","source":"startup"`); err != nil {
		t.Fatalf("SessionStart of B: %v\n%s", err, out)
	}
	b := s.paneToken(oneToken(t, second), pane)

	// The resume gets A's env file back, with A's old token, which the
	// reopen killed: the hook replaces it.
	if out, err := s.sessionStartIn(pane, first, `"session_id":"A","source":"resume"`); err != nil {
		t.Fatalf("SessionStart of A's resume: %v\n%s", err, out)
	}
	tok := s.paneToken(oneToken(t, first), pane)
	oldID, _, _ := actor.Parse(old)
	if id, _, _ := actor.Parse(tok); id != oldID || tok == old {
		t.Errorf("the resume's token is for %s, want a new one for A's agent, %s", id, oldID)
	}
	for name, dead := range map[string]string{"A's old token": old, "B's token": b} {
		if a := s.decideToken(dead); a.Kind != actor.Agent || a.AgentID != "" || a.TaskID != "" {
			t.Errorf("%s decides %+v, want an agent with no task", name, a)
		}
	}
}

// A Claude wisp agent started holds its token in its environment, but
// Claude's Bash sources its env file over it. When that file still
// exports an earlier agent's token, as a conversation started before the
// upgrade and resumed after it leaves, the wrapped Claude's SessionStart
// removes the dead line and asks wispd for nothing, so Claude's Bash has
// the live token.
func TestAWrappedSessionStartRemovesADeadTokenFromClaudesEnvFile(t *testing.T) {
	s, pane := inAgentPane(t)
	s.StartWispd() // the hook is typed into the pane (F23)
	envFile := s.Path("claude-env.sh")
	s.Write("claude-env.sh", "export A=1\n")
	if out, err := s.sessionStartIn(pane, envFile, `"session_id":"A","source":"startup"`); err != nil {
		t.Fatalf("SessionStart of A: %v\n%s", err, out)
	}
	dead := s.paneToken(oneToken(t, envFile), pane)

	// The resume is wrapped: wisp agent starts the pane's next agent, so
	// A's token dies, and runs Claude with the new one.
	s.Write("resume.json", `{"session_id":"A","source":"resume","transcript_path":"`+s.Path("c.jsonl")+`","cwd":"`+s.Path("worktrees/feat/backend")+`"}`)
	out := s.Path("out")
	script := "env " + testkit.AgentEnv + " CLAUDE_ENV_FILE=" + shellquote.Quote(envFile) + " " + shellquote.Quote(s.Bin) + " hook claude SessionStart < " + shellquote.Quote(s.Path("resume.json")) +
		" && . " + shellquote.Quote(envFile) + ` && printf %s "$WISP_AGENT" > ` + shellquote.Quote(out)
	if stderr := s.wrapped(pane, script); stderr != "" {
		t.Errorf("wisp agent wrote to stderr:\n%s", stderr)
	}
	if b, _ := os.ReadFile(envFile); string(b) != "export A=1\n" {
		t.Errorf("Claude's env file is %q, want its dead line gone and no other", b)
	}
	live := s.tokenIn(out, pane) // Claude's Bash, having sourced its env file
	if live == dead {
		t.Fatal("the wrapped Claude's token is A's")
	}
	if a := s.decideToken(dead); a.Kind != actor.Agent || a.AgentID != "" || a.TaskID != "" {
		t.Errorf("A's token decides %+v, want an agent with no task", a)
	}
}

// A command whose program wisp agent can't find, such as a function the
// user's shell defines, still runs: through $SHELL -c, without a token,
// and wisp agent says why.
func TestAgentRunsAProgramItCantFindThroughTheShell(t *testing.T) {
	s := newSandbox(t, "").WithoutDaemon()
	out := s.Path("ran")
	s.Write("fake-shell", "#!/bin/sh\nmy_claude() { printf '%s' \"$1 ${WISP_AGENT-none}\" > "+shellquote.Quote(out)+"; }\n[ \"$1\" = -c ] || exit 9\neval \"$2\"\n")
	if err := os.Chmod(s.Path("fake-shell"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, stderr, code := s.WispSplit("unknown program", s.Home, []string{"SHELL=" + s.Path("fake-shell")}, "", "agent", "claude", "--", "my_claude", "--model")
	if code != 0 || !strings.HasPrefix(stderr, "wisp: starting without a wisp token: ") || !strings.Contains(stderr, "my_claude") {
		t.Errorf("exit %d, stderr %q; want 0 and why, naming my_claude", code, stderr)
	}
	if b, err := os.ReadFile(out); err != nil || string(b) != "--model none" {
		t.Errorf("the shell ran %q (%v), want the function with its argument and no token", b, err)
	}
}

// asAgent is env with testkit.AgentEnv added, for a wisp run as an agent's.
func asAgent(env []string) []string {
	return append(append([]string{}, env...), testkit.AgentEnv)
}
