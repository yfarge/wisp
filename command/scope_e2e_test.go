package command

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"wisp/lib/testkit"
)

// These follow the scope table: an agent acts on its own task and its sub
// tasks, and on nothing else. They run as P's agent, in P's agent pane.

// scopeSandbox is the scope table's fixture, where each worktree's setup
// is `true`:
//   - P has frontend and tools, which you added, and backend, which
//     P's agent added;
//   - C is P's sub task, which P's agent made, with backend and frontend;
//   - U is yours, with backend and frontend.
//
// It gives P's agent's pane, with every setup finished.
func scopeSandbox(t *testing.T) (*sandbox, string) {
	t.Helper()
	s := newSandbox(t, "setup = [\"true\"]\n"+testkit.AgentShell)
	for _, r := range []string{"backend", "frontend", "tools"} {
		s.Repo(r)
	}
	if out, err := s.Wisp(s.Path("src/frontend"), "add", "P", "--repos", "frontend,tools", "--no-attach"); err != nil {
		t.Fatalf("wisp add P: %v\n%s", err, out)
	}
	agent := s.Pane("P", "agent")
	for _, args := range [][]string{
		{"add", "P", "--repos", "backend"},
		{"add", "C", "--repos", "backend,frontend", "--no-attach"},
	} {
		if out, err := s.AsAgentIn(agent, "", nil, args...); err != nil {
			t.Fatalf("P's agent's wisp %v: %v\n%s", args, err, out)
		}
	}
	if out, err := s.Wisp(s.Path("src/frontend"), "add", "U", "--repos", "backend,frontend", "--no-attach"); err != nil {
		t.Fatalf("wisp add U: %v\n%s", err, out)
	}
	s.waitForSetups("P", "backend", "frontend", "tools")
	s.waitForSetups("C", "backend", "frontend")
	s.waitForSetups("U", "backend", "frontend")
	return s, agent
}

// waitForSetups waits for each repo's setup in a running task to succeed,
// and its setup window to close.
func (s *sandbox) waitForSetups(taskName string, repos ...string) {
	s.T.Helper()
	for _, r := range repos {
		if out, err := s.Wisp(s.Home, "setup", "--wait", taskName+"/"+r); err != nil {
			s.T.Fatalf("wisp setup --wait %s/%s: %v\n%s", taskName, r, err, out)
		}
	}
	s.WaitFor(taskName+"'s setup windows to close", func() bool {
		for w := range s.windowsOf(taskName) {
			if strings.HasSuffix(w, ":setup") {
				return false
			}
		}
		return true
	})
}

// reposOf lists a task's repos, sorted.
func (s *sandbox) reposOf(taskName string) []string {
	s.T.Helper()
	var repos []string
	for r := range s.archivedByRepo(taskName) {
		repos = append(repos, r)
	}
	slices.Sort(repos)
	return repos
}

// setupRunsOf counts the setup runs of a task's worktrees.
func (s *sandbox) setupRunsOf(taskName string) int {
	s.T.Helper()
	st := s.store()
	defer st.Close()
	var n int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM setup_run WHERE worktree_id IN
		(SELECT worktree_id FROM task_member WHERE task_id = (SELECT id FROM task WHERE name = ?))`, taskName).Scan(&n); err != nil {
		s.T.Fatal(err)
	}
	return n
}

// refused checks that an agent's command failed with exit 1 and said want.
func refused(t *testing.T, args []string, out string, err error, want string) {
	t.Helper()
	if err == nil || err.Error() != "exit status 1" || !strings.Contains(out, want) {
		t.Errorf("an agent's wisp %v: err = %v, want exit 1 saying %q\n%s", args, err, want, out)
	}
}

func TestAnAgentArchivesRenamesAndResumesOnlyItsSubTasks(t *testing.T) {
	s, agent := scopeSandbox(t)
	s.Attach("keep")
	const archiveText = "agents can't archive a task: it stops every agent in the task; ask the user"
	for _, name := range []string{"P", "U"} {
		args := []string{"archive", name}
		out, err := s.AsAgentIn(agent, "", nil, args...)
		refused(t, args, out, err, archiveText)
		if !s.HasSession(name) {
			t.Errorf("%s's session stopped", name)
		}
	}

	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"resume", "P"}, "agents can't resume a task: it restarts every agent in the task; ask the user"},
		{[]string{"resume", "U"}, "agents can't resume a task: it restarts every agent in the task; ask the user"},
		{[]string{"rename", "P", "P2"}, "agents can't rename a task: it moves the task's folder, branches and session under its agents; ask the user"},
		{[]string{"rename", "U", "U2"}, "agents can't rename a task: it moves the task's folder, branches and session under its agents; ask the user"},
	} {
		out, err := s.AsAgentIn(agent, "", nil, c.args...)
		refused(t, c.args, out, err, c.want)
	}
	if fmt.Sprint(s.reposOf("P"), s.reposOf("U")) != "[backend frontend tools] [backend frontend]" {
		t.Errorf("P's repos = %v and U's = %v, want them as they were", s.reposOf("P"), s.reposOf("U"))
	}

	if out, err := s.AsAgentIn(agent, "", nil, "archive", "C"); err != nil {
		t.Fatalf("P's agent's wisp archive C: %v\n%s", err, out)
	}
	if got := s.archivedByRepo("C"); !got["backend"] || !got["frontend"] || s.HasSession("C") {
		t.Errorf("after archive C: worktrees %v and session running %v, want both archived and no session", got, s.HasSession("C"))
	}

	if out, err := s.AsAgentIn(agent, "", nil, "resume", "C"); err != nil {
		t.Fatalf("P's agent's wisp resume C: %v\n%s", err, out)
	}
	if !s.HasSession("C") {
		t.Error("C's session isn't running after resume C")
	}
	if got := s.Tmux("list-clients", "-F", "#{client_session}"); got != "keep" {
		t.Errorf("the client is on %q, want keep: an agent's resume switched it", got)
	}

	if out, err := s.AsAgentIn(agent, "", nil, "archive", "C"); err != nil {
		t.Fatalf("P's agent's second wisp archive C: %v\n%s", err, out)
	}
	if out, err := s.AsAgentIn(agent, "", nil, "rename", "C", "C2"); err != nil {
		t.Fatalf("P's agent's wisp rename C C2: %v\n%s", err, out)
	}
	if got := s.reposOf("C2"); fmt.Sprint(got) != "[backend frontend]" {
		t.Errorf("C2's repos = %v, want backend and frontend", got)
	}
}

func TestAnAgentRemovesWorktreesByTheScopeTable(t *testing.T) {
	s, agent := scopeSandbox(t)
	// C goes whole, so its remove looks for listeners in C's block: one
	// off the range real tasks hold.
	s.SQL(`UPDATE port_block SET number = 4402 WHERE task_id = (SELECT id FROM task WHERE name = 'C')`)
	for _, c := range []struct {
		args   []string
		refuse string // "" when it may
	}{
		{[]string{"remove", "P/backend"}, ""},
		{[]string{"remove", "P/frontend"}, "agents can't remove that worktree: their task's agents didn't add it; ask the user"},
		{[]string{"remove", "C/frontend"}, ""},
		{[]string{"remove", "U/backend"}, "agents can't remove that worktree: it's outside their task and its sub tasks; ask the user"},
		{[]string{"remove", "C"}, ""},
		{[]string{"remove", "P"}, "agents can't remove a whole task, or its last worktree: it deletes the task its agents work in; ask the user"},
	} {
		out, err := s.AsAgentIn(agent, "", nil, c.args...)
		if c.refuse != "" {
			refused(t, c.args, out, err, c.refuse)
		} else if err != nil {
			t.Errorf("P's agent's wisp %v: %v\n%s", c.args, err, out)
		}
	}
	for name, want := range map[string]string{"P": "[frontend tools]", "C": "[]", "U": "[backend frontend]"} {
		if got := s.reposOf(name); fmt.Sprint(got) != want {
			t.Errorf("%s's repos = %v, want %s", name, got, want)
		}
	}
	if !s.HasSession("P") || s.HasSession("C") || !s.HasSession("U") {
		t.Errorf("sessions running: P %v, C %v, U %v; want P and U", s.HasSession("P"), s.HasSession("C"), s.HasSession("U"))
	}
}

func TestAnAgentCanForceNothing(t *testing.T) {
	s, agent := scopeSandbox(t)
	args := []string{"remove", "C/frontend", "--force"}
	out, err := s.AsAgentIn(agent, "", nil, args...)
	refused(t, args, out, err, "agents can't force a remove: it throws away unsaved work; ask the user")
	if got := s.reposOf("C"); fmt.Sprint(got) != "[backend frontend]" {
		t.Errorf("C's repos = %v, want backend and frontend", got)
	}
}

func TestAnAgentAddsReposAndRerunsSetupOnlyInScope(t *testing.T) {
	s, agent := scopeSandbox(t)
	runs := s.setupRunsOf("U")

	if out, err := s.AsAgentIn(agent, "", nil, "add", "C", "--repos", "tools", "--no-attach"); err != nil {
		t.Fatalf("P's agent's wisp add C --repos tools: %v\n%s", err, out)
	}
	if got := s.reposOf("C"); fmt.Sprint(got) != "[backend frontend tools]" {
		t.Errorf("C's repos = %v, want backend, frontend and tools", got)
	}
	s.waitForSetups("C", "tools")
	before := s.setupRunsOf("C")
	if out, err := s.AsAgentIn(agent, "", nil, "setup", "C"); err != nil {
		t.Fatalf("P's agent's wisp setup C: %v\n%s", err, out)
	}
	if got := s.setupRunsOf("C"); got != before+3 {
		t.Errorf("C has %d setup runs after setup C, want %d", got, before+3)
	}

	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"add", "U", "--repos", "tools", "--no-attach"}, "agents can't add a repo to that task: it's outside their task and its sub tasks; ask the user"},
		{[]string{"setup", "U"}, "agents can't rerun that task's setup: it's outside their task and its sub tasks; ask the user"},
	} {
		out, err := s.AsAgentIn(agent, "", nil, c.args...)
		refused(t, c.args, out, err, c.want)
	}
	if got := s.reposOf("U"); fmt.Sprint(got) != "[backend frontend]" {
		t.Errorf("U's repos = %v, want backend and frontend", got)
	}
	if got := s.setupRunsOf("U"); got != runs {
		t.Errorf("U has %d setup runs, want %d, as before", got, runs)
	}
}

func TestAnAgentSetsItsSubTasksOutcomeLine(t *testing.T) {
	s, agent := scopeSandbox(t)
	if out, err := s.AsAgentIn(agent, "", nil, "about", "C", "x"); err != nil {
		t.Fatalf("P's agent's wisp about C x: %v\n%s", err, out)
	}
	if got := s.aboutOf("C"); got != "x" {
		t.Errorf("C's about = %q, want x", got)
	}
	args := []string{"about", "U", "x"}
	out, err := s.AsAgentIn(agent, "", nil, args...)
	refused(t, args, out, err, "agents can't set another task's outcome line: it belongs to that task's agents; ask the user")
	if got := s.aboutOf("U"); got != "" {
		t.Errorf("U's about = %q, want none", got)
	}
}

// An agent with no task has an empty scope, but it can still start a
// task, which has no parent.
func TestAnAgentWithNoTaskCanStillStartOne(t *testing.T) {
	s, _ := scopeSandbox(t)
	if out, err := s.asAgent(s.Path("src/backend"), "add", "N", "--repos", "backend", "--no-attach"); err != nil {
		t.Fatalf("wisp add N from outside tmux: %v\n%s", err, out)
	}
	st := s.store()
	defer st.Close()
	var parent string
	if err := st.DB.QueryRow(`SELECT COALESCE(parent_id, '') FROM task WHERE name = 'N'`).Scan(&parent); err != nil {
		t.Fatal(err)
	}
	if parent != "" {
		t.Errorf("N's parent = %q, want none", parent)
	}
}

func TestAnAgentMarksOnlyInScope(t *testing.T) {
	s, agent := scopeSandbox(t)
	for _, name := range []string{"P", "C"} {
		if out, err := s.AsAgentIn(agent, "", nil, "done", name, "x"); err != nil {
			t.Errorf("P's agent's wisp done %s x: %v\n%s", name, err, out)
		}
	}
	args := []string{"done", "U", "x"}
	out, err := s.AsAgentIn(agent, "", nil, args...)
	refused(t, args, out, err, "agents can't mark that task ready to remove: it's outside their task and its sub tasks; ask the user")
	for name, want := range map[string]string{"P": "x", "C": "x", "U": "NULL"} {
		if got, _ := s.doneColumnsOf(name); got != want {
			t.Errorf("%s's done_reason = %q, want %q", name, got, want)
		}
	}
	if got := s.events("done_marked", "U", ""); len(got) != 0 {
		t.Errorf("done_marked events for U = %+v, want none", got)
	}
}

// A setup run's window is a pane of the run's own task's session: an
// agent that names another task's pane, as its own run's window, is
// refused, and that pane gets no setup status.
func TestAnAgentCantAimItsSetupRunAtAnotherTasksPane(t *testing.T) {
	s, agent := scopeSandbox(t)
	pRun := s.latestRun("P", "backend")
	other := s.Pane("U", "backend:terminal")
	marks := func() string {
		return s.idOf(`SELECT (SELECT COUNT(*) FROM setup_run r JOIN pane p ON p.id = r.pane_id WHERE p.tmux_pane = ?) || ' ' ||
			(SELECT COUNT(*) FROM status_history h JOIN pane p ON p.id = h.pane_id WHERE p.tmux_pane = ?)`, other, other)
	}
	before := marks()
	args := []string{"_setup", pRun, "P/backend"}
	out, err := s.AsAgentIn(agent, "", []string{"TMUX_PANE=" + other}, args...)
	refused(t, args, out, err, "pane "+other+" isn't in P's session")
	if after := marks(); after != before {
		t.Errorf("U's pane %s: setup runs and status changes %s, want %s as before", other, after, before)
	}
}

// idOf reads one id from the sandbox's database.
func (s *sandbox) idOf(query string, args ...any) string {
	s.T.Helper()
	st := s.store()
	defer st.Close()
	var id string
	if err := st.DB.QueryRow(query, args...).Scan(&id); err != nil {
		s.T.Fatal(err)
	}
	return id
}

// worktreeID is a task's worktree's qid.
func (s *sandbox) worktreeID(taskName, repo string) string {
	s.T.Helper()
	return s.idOf(`SELECT w.id FROM worktree w JOIN task_member m ON m.worktree_id = w.id
		JOIN task t ON t.id = m.task_id WHERE t.name = ? AND w.repo_name = ?`, taskName, repo)
}

// latestRun is a task's worktree's newest setup run's id.
func (s *sandbox) latestRun(taskName, repo string) string {
	s.T.Helper()
	return s.idOf(`SELECT id FROM setup_run WHERE worktree_id = ? ORDER BY seq DESC LIMIT 1`, s.worktreeID(taskName, repo))
}

// wisp's internal commands follow the scope table too: wispd checks
// wisp _setup against its run's task, and the run must be the worktree's
// it names; by its qid or its display id.
func TestAnAgentsInternalCommandsFollowTheScopeTable(t *testing.T) {
	s, agent := scopeSandbox(t)
	uRun := s.latestRun("U", "backend")
	uDisplay := s.idOf(`SELECT display_id FROM setup_run WHERE id = ?`, uRun)
	finished := len(s.events("setup_finished", "U", "backend"))
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"_setup", uRun, "U/backend"}, "agents can't rerun that task's setup: it's outside their task and its sub tasks; ask the user"},
		{[]string{"_setup", uRun, "C/backend"}, "setup run " + uDisplay + " isn't C/backend's"},
		{[]string{"_setup", uDisplay, "C/backend"}, "setup run " + uDisplay + " isn't C/backend's"},
	} {
		out, err := s.AsAgentIn(agent, "", nil, c.args...)
		refused(t, c.args, out, err, c.want)
	}
	if got := len(s.events("setup_finished", "U", "backend")); got != finished {
		t.Errorf("U/backend has %d setup_finished events, want %d, as before", got, finished)
	}
	if got := s.reposOf("C"); fmt.Sprint(got) != "[backend frontend]" {
		t.Errorf("C's repos = %v, want backend and frontend", got)
	}
}

// An agent removing the repo whose window it runs in hands its run off to
// a detached _run, which has no AI_AGENT and runs as the run's caller;
// the event still names the agent, its task and its pane. _run works out
// the agent's scope again, so closing the repo's windows, which checks the
// scope table, is allowed (preflight finding 20).
func TestAnAgentRemovesTheRepoItRunsIn(t *testing.T) {
	s := newSandbox(t, testkit.AgentShell)
	s.Repo("backend")
	s.Repo("frontend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	if out, err := s.AsAgentIn(s.Pane("feat", "agent"), s.Path("src/frontend"), nil, "add", "feat", "--repos", "frontend"); err != nil {
		t.Fatalf("the agent's wisp add --repos frontend: %v\n%s", err, out)
	}
	pane := s.Pane("feat", "frontend:terminal")
	wsPane := s.Tmux("show-options", "-p", "-v", "-t", pane, "@ws_pane")
	frontend := s.Path("worktrees/feat/frontend")

	out, err := s.AsAgentOutlivingItsPane(pane, "", nil, "remove", "feat/frontend")
	if err != nil {
		t.Fatalf("the agent's wisp remove feat/frontend: %v\n%s", err, out)
	}
	if !strings.Contains(out, "wisp: remove goes on in wispd: wisp workflow show ") {
		t.Fatalf("the remove didn't go on in wispd:\n%s", out)
	}
	s.WaitFor("frontend's record to go", func() bool { return !s.HasRecord(frontend) })
	for w := range s.windowsOf("feat") {
		if strings.HasPrefix(w, "frontend:") {
			t.Errorf("feat's window %s is still open", w)
		}
	}
	got := s.events("worktree_removed", "feat", "frontend")
	if len(got) != 1 || got[0].Actor.Kind != "agent" || got[0].Actor.Task != "feat" || wsPane == "" || got[0].Actor.Pane != wsPane {
		t.Errorf("worktree_removed events = %+v, want one by feat's agent in pane %s", got, wsPane)
	}
	if !s.HasRecord(s.Path("worktrees/feat/backend")) {
		t.Error("backend went too")
	}
}
