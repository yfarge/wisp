package command

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"wisp/lib/common/actor"
	"wisp/lib/domain-agent/agent"
	agentcaller "wisp/lib/domain-agent/caller"
	"wisp/lib/gateway/sqlite"
)

// These run wisp as Claude Code would run it for an agent: with AI_AGENT
// set (agentEnv). An agent with a task of its own runs in its task's pane
// (asAgentIn), as its task comes from the pane its process runs under.

// asAgent runs wisp, from dir, as an agent that isn't in any pane.
func (s *sandbox) asAgent(dir string, args ...string) (string, error) {
	return s.wispWith(asAgent(nil), dir, args...)
}

// asAgentOf runs wisp as the agent in pane, from dir; pane "" is an agent
// that isn't in any pane.
func (s *sandbox) asAgentOf(pane, dir string, args ...string) (string, error) {
	if pane == "" {
		return s.asAgent(dir, args...)
	}
	return s.asAgentIn(pane, dir, nil, args...)
}

func TestAnAgentsAddNeverSwitchesTheClient(t *testing.T) {
	s := newSandbox(t, "")
	s.repo("backend")
	s.attach("keep")
	socket := s.tmux("display-message", "-p", "#{socket_path}")

	// As from a shell inside tmux, where wisp add would switch the client.
	out, err := s.wispWith(asAgent([]string{"TMUX=" + socket + ",1,0"}), s.path("src/backend"), "add", "feat")
	if err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	if !s.hasSession("feat") {
		t.Fatal("feat's session isn't running")
	}
	if got := s.tmux("list-clients", "-F", "#{client_session}"); got != "keep" {
		t.Errorf("the client is on %q, want keep: an agent's add switched it", got)
	}
}

func TestAgentsCantArchiveRemoveRenameResumeOrPick(t *testing.T) {
	s := taskSandbox(t, "")
	for _, args := range [][]string{
		{"archive", "ENG-1"},
		{"remove", "ENG-1"},
		{"rename", "ENG-1", "ENG-2"},
		{"resume", "ENG-1", "--no-attach"},
		{"resume", "--all", "--no-attach"},
		{"pick"},
	} {
		out, err := s.asAgent(s.home, args...)
		if err == nil || !strings.Contains(out, "agents can't") || !strings.Contains(out, "ask the user") {
			t.Errorf("an agent's wisp %v: err = %v, want a refusal saying agents can't\n%s", args, err, out)
		}
	}
	if !s.hasSession("ENG-1") {
		t.Error("ENG-1's session stopped")
	}
	if got := s.archivedByRepo("ENG-1"); len(got) != 2 || got["backend"] || got["frontend"] {
		t.Errorf("ENG-1's worktrees: %v, want backend and frontend, not archived", got)
	}
}

func TestAnAgentCanRemoveOnlyAWorktreeItAdded(t *testing.T) {
	s := newSandbox(t, agentShell)
	s.repo("backend")
	s.repo("frontend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	agent := s.pane("feat", "agent")
	if out, err := s.asAgentIn(agent, s.path("src/frontend"), nil, "add", "feat", "--repos", "frontend"); err != nil {
		t.Fatalf("the agent's wisp add --repos frontend: %v\n%s", err, out)
	}
	backend, frontend := s.path("worktrees/feat/backend"), s.path("worktrees/feat/frontend")
	if !s.hasRecord(frontend) {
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
		if out, err := s.asAgentOf(c.pane, s.home, c.args...); err == nil {
			t.Errorf("%s: an agent's wisp %v succeeded, want a refusal\n%s", c.name, c.args, out)
		}
	}
	if !s.hasRecord(backend) || !s.hasRecord(frontend) {
		t.Fatal("a refused remove removed a worktree")
	}

	if out, err := s.asAgentIn(agent, s.home, nil, "remove", "feat/frontend"); err != nil {
		t.Fatalf("the agent's wisp remove feat/frontend: %v\n%s", err, out)
	}
	if s.hasRecord(frontend) {
		t.Error("frontend is still there")
	}
	if !s.hasRecord(backend) {
		t.Error("backend went too")
	}
}

func TestAnAgentCantAddIntoAnotherExistingTask(t *testing.T) {
	s := newSandbox(t, agentShell)
	s.repo("backend")
	s.repo("frontend")
	for _, args := range [][]string{
		{"add", "ENG-5", "--no-attach"},
		{"archive", "ENG-5"},
		{"add", "other", "--no-attach"},
	} {
		if out, err := s.wisp(s.path("src/backend"), args...); err != nil {
			t.Fatalf("wisp %v: %v\n%s", args, err, out)
		}
	}

	const addRefusal = "agents can't add a repo to that task: it's outside their task and its sub tasks; ask the user"
	for _, pane := range []string{"", s.pane("other", "agent")} {
		out, err := s.asAgentOf(pane, s.path("src/frontend"), "add", "ENG-5", "--no-attach")
		if err == nil || !strings.Contains(out, addRefusal) {
			t.Errorf("an agent's wisp add ENG-5 (pane %q): err = %v, want %q\n%s", pane, err, addRefusal, out)
		}
	}
	if s.hasSession("ENG-5") {
		t.Error("ENG-5 was resumed")
	}
	if got := s.archivedByRepo("ENG-5"); len(got) != 1 || !got["backend"] {
		t.Errorf("ENG-5's worktrees: %v, want backend alone, archived", got)
	}
}

func TestAnAgentsAddSaysWhatToDoNext(t *testing.T) {
	s := newSandbox(t, "setup = [\"true\"]\n[[windows]]\nname = \"terminal\"\ncommand = \"\"\n")
	s.repo("frontend")
	out, err := s.asAgent(s.path("src/frontend"), "add", "feat")
	if err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	for _, want := range []string{s.path("worktrees/feat/frontend"), "frontend:setup", "wisp setup --wait feat/frontend"} {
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
		{"a server the agent's add starts", func(s *sandbox) { s.tmux("kill-server") }},
		{"a server started under an agent", func(s *sandbox) { s.underAnAgentsServer() }},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newSandbox(t, twoShells)
			s.repo("backend")
			c.server(s)
			if out, err := s.asAgent(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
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
	s.repo("backend")
	for _, args := range [][]string{{"add", "feat", "--no-attach"}, {"archive", "feat"}} {
		if out, err := s.wisp(s.path("src/backend"), args...); err != nil {
			t.Fatalf("wisp %v: %v\n%s", args, err, out)
		}
	}
	s.underAnAgentsServer()
	if out, err := s.wisp(s.home, "resume", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp resume: %v\n%s", err, out)
	}
	s.noAgentVars("feat", "backend:terminal", "backend:logs")
}

// underAnAgentsServer gives the sandbox's tmux server the environment of
// one started under an agent: every one of actor.AgentVars, which it hands
// to the windows opened in it.
func (s *sandbox) underAnAgentsServer() {
	s.t.Helper()
	s.tmux("set-environment", "-g", "CLAUDECODE", "1")
	s.tmux("set-environment", "-g", "AI_AGENT", "claude-code")
	s.tmux("set-environment", "-g", "WISP_AGENT", "wa1.qid::agent:00000000-0000-7000-8000-000000000001.AAAAAAAAAAAAAAAAAAAAAA")
}

// noAgentVars checks that the shells in a session's windows have none of
// an agent's variables (actor.AgentVars).
func (s *sandbox) noAgentVars(session string, windows ...string) {
	s.t.Helper()
	for _, window := range windows {
		file := s.path(session + "-" + strings.ReplaceAll(window, ":", "-") + ".env")
		s.typeIn(s.pane(session, window), "env > "+file+".tmp && mv "+file+".tmp "+file)
		s.waitFor(window+"'s environment", func() bool { return exists(file) })
		b, err := os.ReadFile(file)
		if err != nil {
			s.t.Fatal(err)
		}
		for _, line := range strings.Split(string(b), "\n") {
			name, _, _ := strings.Cut(line, "=")
			if slices.Contains(actor.AgentVars(), name) {
				s.t.Errorf("%s has %s", window, line)
			}
		}
	}
}

// Removing a task's last worktree removes the task, which is the user's
// call, even when the agent added that worktree.
func TestAnAgentCantRemoveItsTasksLastWorktree(t *testing.T) {
	s := newSandbox(t, agentShell)
	s.repo("backend")
	s.repo("frontend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	agent := s.pane("feat", "agent")
	if out, err := s.asAgentIn(agent, s.path("src/frontend"), nil, "add", "feat", "--repos", "frontend"); err != nil {
		t.Fatalf("the agent's wisp add --repos frontend: %v\n%s", err, out)
	}
	if out, err := s.wisp(s.home, "remove", "feat/backend"); err != nil {
		t.Fatalf("wisp remove feat/backend: %v\n%s", err, out)
	}
	frontend := s.path("worktrees/feat/frontend")

	out, err := s.asAgentIn(agent, s.home, nil, "remove", "feat/frontend")
	if err == nil || !strings.Contains(out, "agents can't") {
		t.Errorf("an agent's wisp remove feat/frontend: err = %v, want a refusal saying agents can't\n%s", err, out)
	}
	if !s.hasSession("feat") {
		t.Error("feat's session stopped")
	}
	if !s.hasRecord(frontend) {
		t.Error("frontend's record went")
	}
	if !exists(frontend) {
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
	s.write(".config/wisp/config.toml", fmt.Sprintf("tasks_dir = %q\nsetup = [\"true\"]\n", s.path("worktrees"))+agentShell)
	s.repo("backend")
	s.repo("frontend")
	// The hook runs under the agent's pane; the user's archive is made as
	// from outside tmux, so it would stop the session rather than switch
	// a client.
	s.write("src/frontend/.git/hooks/post-checkout", "#!/bin/sh\nif test -e $HOME/archive-now; then rm $HOME/archive-now; "+
		"env -u CLAUDECODE -u AI_AGENT -u TMUX -u TMUX_PANE -u GIT_DIR -u GIT_WORK_TREE -u GIT_INDEX_FILE "+s.bin+" archive feat >$HOME/archive.out 2>&1; "+
		"echo $? >$HOME/archive.code; fi; true\n")
	if err := os.Chmod(s.path("src/frontend/.git/hooks/post-checkout"), 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	pane := s.pane("feat", "agent")
	s.write("archive-now", "")

	out, err := s.asAgentOutlivingItsPane(pane, s.path("worktrees/feat"), nil, "add", "--repos", "frontend")
	if err != nil {
		t.Fatalf("the agent's add: %v\n%s", err, out)
	}
	if exists(s.path("archive-now")) {
		t.Fatal("the hook didn't run wisp archive")
	}
	code, _ := os.ReadFile(s.path("archive.code"))
	said, _ := os.ReadFile(s.path("archive.out"))
	if strings.TrimSpace(string(code)) != "1" || !strings.Contains(string(said), "feat is busy: add run ") {
		t.Errorf("the archive during the add exited %q, saying:\n%s\nwant 1, saying feat is busy with the add", code, said)
	}
	if !s.hasSession("feat") {
		t.Error("feat's session stopped")
	}
	if got := s.archivedByRepo("feat"); len(got) != 2 || got["backend"] || got["frontend"] {
		t.Errorf("feat's worktrees: %v, want backend and frontend, neither archived", got)
	}
	if strings.Contains(out, "archived") {
		t.Errorf("the add says the task was archived:\n%s", out)
	}

	if out, err := s.wisp(s.home, "archive", "feat"); err != nil {
		t.Fatalf("wisp archive after the add: %v\n%s", err, out)
	}
	if s.hasSession("feat") {
		t.Error("feat's session still runs after the archive")
	}
	if got := s.archivedByRepo("feat"); len(got) != 2 || !got["backend"] || !got["frontend"] {
		t.Errorf("feat's worktrees: %v, want backend and frontend, both archived", got)
	}
}

// An agent's add to a sub task the user archived keeps the new worktree
// archived with the task, and never set up; the user's resume sets it up.
func TestResumeSetsUpAWorktreeAnAgentAddedToAnArchivedTask(t *testing.T) {
	s := newSandbox(t, "setup = [\"true\"]\n"+agentShell)
	s.repo("backend")
	s.repo("frontend")
	if out, err := s.wisp(s.path("src/backend"), "add", "P", "--no-attach"); err != nil {
		t.Fatalf("wisp add P: %v\n%s", err, out)
	}
	agent := s.pane("P", "agent")
	if out, err := s.asAgentIn(agent, "", nil, "add", "C", "--repos", "backend", "--no-attach"); err != nil {
		t.Fatalf("P's agent's wisp add C: %v\n%s", err, out)
	}
	if out, err := s.wisp(s.home, "archive", "C"); err != nil {
		t.Fatalf("wisp archive C: %v\n%s", err, out)
	}

	out, err := s.asAgentIn(agent, "", nil, "add", "C", "--repos", "frontend")
	if err != nil {
		t.Fatalf("P's agent's wisp add C --repos frontend: %v\n%s", err, out)
	}
	if s.hasSession("C") {
		t.Error("the agent's add brought the archived task back")
	}
	if got := s.archivedByRepo("C"); len(got) != 2 || !got["backend"] || !got["frontend"] {
		t.Errorf("C's worktrees: %v, want backend and frontend, both archived", got)
	}
	if !strings.Contains(out, "archived") {
		t.Errorf("the add doesn't say the task is archived:\n%s", out)
	}

	if out, err := s.wisp(s.path("src/backend"), "resume", "C", "--no-attach"); err != nil {
		t.Fatalf("wisp resume: %v\n%s", err, out)
	}
	if out, err := s.wisp(s.path("src/backend"), "setup", "--wait", "C/frontend"); err != nil {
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
	s := newSandbox(t, agentShell)
	s.repo("backend")
	s.repo("frontend")
	s.write("src/frontend/.git/hooks/post-checkout", "#!/bin/sh\ntest -e $HOME/stop-now && rm $HOME/stop-now && tmux -L "+s.sock+" kill-session -t =feat; true\n")
	if err := os.Chmod(s.path("src/frontend/.git/hooks/post-checkout"), 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	pane := s.pane("feat", "agent")
	s.write("stop-now", "")

	out, err := s.asAgentOutlivingItsPane(pane, s.path("worktrees/feat"), nil, "add", "--repos", "frontend")
	if err != nil {
		t.Fatalf("the agent's add: %v\n%s", err, out)
	}
	if exists(s.path("stop-now")) {
		t.Fatal("the hook didn't stop the session")
	}
	if s.hasSession("feat") {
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
	s.t.Helper()
	st, err := sqlite.Open(s.path("state/wisp/wisp.db"))
	if err != nil {
		s.t.Fatal(err)
	}
	defer st.Close()
	var n int
	err = st.DB.QueryRow(`SELECT COUNT(*) FROM setup_run WHERE exit_code = 0 AND worktree_id =
		(SELECT w.id FROM worktree w JOIN task_member m ON m.worktree_id = w.id
		WHERE w.repo_name = ? AND m.task_id = (SELECT id FROM task WHERE name = ?))`,
		repo, taskName).Scan(&n)
	if err != nil {
		s.t.Fatal(err)
	}
	return n
}

// An agent's add of a new sub task is cut short after its checkout (its
// wisp dies). The agent's next add to that task finishes it first, then
// plans its own from the task as the finish left it (Decision 12):
// running, so the new repo's windows open in its session, and the agent
// is told of no window that isn't there.
func TestAnAgentsNextAddFinishesItsAddCutShortBeforePlanning(t *testing.T) {
	s := newSandbox(t, "")
	s.write(".config/wisp/config.toml", fmt.Sprintf("tasks_dir = %q\nsetup = [\"true\"]\n", s.path("worktrees"))+agentShell)
	s.repo("backend")
	s.repo("frontend")
	if out, err := s.wisp(s.path("src/backend"), "add", "P", "--no-attach"); err != nil {
		t.Fatalf("wisp add P: %v\n%s", err, out)
	}
	agent := s.pane("P", "agent")
	if out, err := s.asAgentIn(agent, s.path("src/backend"), []string{"WISP_FAIL_ACTIVITY=add/checkout:backend=die"}, "add", "C"); err == nil {
		t.Fatalf("the agent's add of C didn't die at its checkout:\n%s", out)
	}
	if got := s.query("SELECT state FROM workflow_run WHERE task = 'C'"); got != "running" {
		t.Fatalf("C's add is %q, want running: cut short", got)
	}
	if s.hasSession("C") {
		t.Fatal("C's session runs: the add wasn't cut short before its windows")
	}

	out, err := s.asAgentIn(agent, s.path("src/frontend"), nil, "add", "C", "--repos", "frontend")
	if err != nil {
		t.Fatalf("the agent's add of frontend to C: %v\n%s", err, out)
	}
	if !strings.Contains(out, "wisp: finishing the add of C that was cut short (run ") {
		t.Errorf("the add doesn't say it finished the one cut short:\n%s", out)
	}
	if strings.Contains(out, "stopped meanwhile") {
		t.Errorf("the add kept C stopped, from what it read before the finish:\n%s", out)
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
	// The add cut short, finished first, tells the agent of its own
	// worktree too, as it would have.
	if !strings.Contains(out, "wisp: added C/backend\n") || !strings.Contains(out, "setup: running in the backend:setup window") {
		t.Errorf("the add finished first doesn't tell the agent of C/backend and its setup window:\n%s", out)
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
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	return s, s.pane("feat", "backend:terminal")
}

// wrapped types `wisp agent claude -- sh -c script` into pane, as an
// agent window types its command, and waits for it to finish. It gives
// what wisp agent wrote to stderr.
func (s *sandbox) wrapped(pane, script string) string {
	s.t.Helper()
	n := agentRuns.Add(1)
	errFile, done := s.path(fmt.Sprintf("wrapped-%d.err", n)), s.path(fmt.Sprintf("wrapped-%d.done", n))
	s.typeIn(pane, shellQuote(s.bin)+" agent claude -- sh -c "+shellQuote(script)+" 2>"+shellQuote(errFile)+"; touch "+shellQuote(done))
	s.waitFor("wisp agent's command to finish", func() bool { return exists(done) })
	b, err := os.ReadFile(errFile)
	if err != nil {
		s.t.Fatal(err)
	}
	return string(b)
}

// tokenIn reads the token a wrapped command wrote to file, and checks it
// names the pane's open agent and matches its stored hash.
func (s *sandbox) tokenIn(file, tmuxPane string) string {
	s.t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		s.t.Fatal(err)
	}
	tok := string(b)
	id, _, ok := agentcaller.Parse(tok)
	if !ok {
		s.t.Fatalf("the command's WISP_AGENT is %q, want a token", tok)
	}
	st := s.store()
	defer st.Close()
	open := s.query("SELECT a.id FROM agent a JOIN pane p ON p.id = a.pane_id WHERE a.ended_at IS NULL AND p.tmux_pane = '" + tmuxPane + "'")
	if open != id {
		s.t.Fatalf("the pane's open agents are %q, want only the token's, %s", open, id)
	}
	row, found, err := agent.ByID(st.DB, agent.ID(id))
	if err != nil || !found || !row.HasToken || !agentcaller.ClaimOf(tok).Matches(row.TokenHash) {
		s.t.Fatalf("agent %s = %+v, %v, %v: want its stored hash to match the token", id, row, found, err)
	}
	return tok
}

// In a wisp task's pane, wisp agent claude -- runs the command in its
// place with a token for the pane's agent, which wispd started.
func TestAgentExecsWithTheToken(t *testing.T) {
	s, pane := inAgentPane(t)
	out := s.path("out")
	if stderr := s.wrapped(pane, `printf %s "$WISP_AGENT" > `+shellQuote(out)); stderr != "" {
		t.Errorf("wisp agent wrote to stderr: %s", stderr)
	}
	s.tokenIn(out, pane)
}

// The token reaches the command wisp agent runs, and nothing else: not
// the pane's shell, not tmux's environment, not a stored run, not
// wispd's log.
func TestTheTokenStaysOutOfThePanesShell(t *testing.T) {
	s, pane := inAgentPane(t)
	out := s.path("out")
	// The agent adds a sub task, which stores a run, with the token in
	// its environment.
	s.wrapped(pane, `printf %s "$WISP_AGENT" > `+shellQuote(out)+` && cd `+shellQuote(s.path("src/backend"))+` && `+shellQuote(s.bin)+` add feat-sub --no-attach`)
	tok := s.tokenIn(out, pane)
	_, secret, _ := agentcaller.Parse(tok)
	if !s.hasSession("feat-sub") {
		t.Fatal("the agent's add didn't run")
	}

	shell := s.path("shell")
	s.typeIn(pane, `printf %s "${WISP_AGENT-unset}" > `+shellQuote(shell)+`.tmp && mv `+shellQuote(shell)+`.tmp `+shellQuote(shell))
	s.waitFor("the pane's shell", func() bool { return exists(shell) })
	if b, _ := os.ReadFile(shell); string(b) != "unset" {
		t.Errorf("the pane's shell has WISP_AGENT=%q", b)
	}
	for _, args := range [][]string{{"show-environment", "-g"}, {"show-environment", "-t", "feat"}, {"show-environment", "-t", "feat-sub"}} {
		// -WISP_AGENT marks it removed (tmux.KeepAgentOut).
		if env := s.tmux(args...); slices.ContainsFunc(strings.Split(env, "\n"), func(l string) bool { return strings.HasPrefix(l, "WISP_AGENT=") }) || strings.Contains(env, secret) {
			t.Errorf("tmux %v holds the token:\n%s", args, env)
		}
	}
	if n := s.query("SELECT count(*) FROM workflow_run WHERE env LIKE '%" + secret + "%' OR env LIKE '%WISP_AGENT%'"); n != "0" {
		t.Errorf("%s runs store the token, want none", n)
	}
	if n := s.query("SELECT count(*) FROM workflow_run"); n == "0" {
		t.Error("no run was stored: the check above checked nothing")
	}
	for _, f := range []string{"state/wisp/wisp.db", "state/wisp/wisp.db-wal"} {
		if b, _ := os.ReadFile(s.path(f)); strings.Contains(string(b), secret) {
			t.Errorf("%s holds the token's secret", f)
		}
	}
	if strings.Contains(s.wispd.stderr.String(), secret) {
		t.Error("wispd's log holds the token's secret")
	}
}

// Without wispd, or outside tmux, wisp agent still runs the command,
// with no token, and says why.
func TestAgentWithoutWispdStillStarts(t *testing.T) {
	s := newSandbox(t, "").withoutDaemon()
	socket := s.tmux("display-message", "-p", "#{socket_path}")
	keep := s.tmux("display-message", "-p", "-t", "=keep:", "#{pane_id}")
	for name, env := range map[string][]string{
		"no wispd":     {"TMUX=" + socket + ",1,0", "TMUX_PANE=" + keep},
		"outside tmux": nil,
	} {
		ran := s.path(strings.ReplaceAll(name, " ", "-"))
		stdout, stderr, code := s.wispSplit(name, s.home, env, "", "agent", "claude", "--", "sh", "-c", `printf %s "${WISP_AGENT-none}" > `+shellQuote(ran))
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
	socket := s.tmux("display-message", "-p", "#{socket_path}")
	keep := s.tmux("display-message", "-p", "-t", "=keep:", "#{pane_id}")
	for _, c := range []struct {
		name string
		env  []string
		why  string
	}{
		{"a pane outside wisp's tasks", []string{"TMUX=" + socket + ",1,0", "TMUX_PANE=" + keep}, "isn't in a wisp task's session"},
		{"an agent", asAgent([]string{"TMUX=" + socket + ",1,0", "TMUX_PANE=" + pane}), "agents can't start an agent in a pane"},
	} {
		ran := s.path(strings.ReplaceAll(c.name, " ", "-"))
		_, stderr, code := s.wispSplit(c.name, s.home, c.env, "", "agent", "claude", "--", "sh", "-c", `printf %s "${WISP_AGENT-none}" > `+shellQuote(ran))
		if code != 0 || !strings.HasPrefix(stderr, "wisp: starting without a wisp token: ") || !strings.Contains(stderr, c.why) {
			t.Errorf("%s: exit %d, stderr %q; want 0 and why: %s", c.name, code, stderr, c.why)
		}
		if b, _ := os.ReadFile(ran); string(b) != "none" {
			t.Errorf("%s: the command ran with WISP_AGENT %q, want none", c.name, b)
		}
	}
}

// A Claude wisp agent started reports its own SessionStart, startup:
// the agent wispd started for it goes on, and its token still matches.
func TestAWrappedStartIsOneAgent(t *testing.T) {
	s, pane := inAgentPane(t)
	out, payload := s.path("out"), s.path("session-start.json")
	s.write("session-start.json", `{"session_id":"C","transcript_path":"`+s.path("c.jsonl")+`","cwd":"`+s.path("worktrees/feat/backend")+`","source":"startup"}`)
	s.wrapped(pane, `printf %s "$WISP_AGENT" > `+shellQuote(out)+` && `+shellQuote(s.bin)+` hook claude SessionStart < `+shellQuote(payload))
	s.tokenIn(out, pane)
}

// A command whose program wisp agent can't find, such as a function the
// user's shell defines, still runs: through $SHELL -c, without a token,
// and wisp agent says why.
func TestAgentRunsAProgramItCantFindThroughTheShell(t *testing.T) {
	s := newSandbox(t, "").withoutDaemon()
	out := s.path("ran")
	s.write("fake-shell", "#!/bin/sh\nmy_claude() { printf '%s' \"$1 ${WISP_AGENT-none}\" > "+shellQuote(out)+"; }\n[ \"$1\" = -c ] || exit 9\neval \"$2\"\n")
	if err := os.Chmod(s.path("fake-shell"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, stderr, code := s.wispSplit("unknown program", s.home, []string{"SHELL=" + s.path("fake-shell")}, "", "agent", "claude", "--", "my_claude", "--model")
	if code != 0 || !strings.HasPrefix(stderr, "wisp: starting without a wisp token: ") || !strings.Contains(stderr, "my_claude") {
		t.Errorf("exit %d, stderr %q; want 0 and why, naming my_claude", code, stderr)
	}
	if b, err := os.ReadFile(out); err != nil || string(b) != "--model none" {
		t.Errorf("the shell ran %q (%v), want the function with its argument and no token", b, err)
	}
}
