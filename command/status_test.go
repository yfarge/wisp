package command

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wisp/claude"
	"wisp/notify"
	"wisp/status"
	"wisp/store"
	"wisp/task"
)

// paneStatus is a wisp pane's status, read with wisp info's sibling: the
// database.
func (s *sandbox) paneStatus(tmuxPane string) string {
	s.t.Helper()
	out, err := s.try(s.home, "sqlite3", s.path("state/wisp/wisp.db"), "SELECT COALESCE(status, '') FROM panes WHERE tmux_pane = '"+tmuxPane+"'")
	if err != nil {
		s.t.Fatalf("sqlite3: %v\n%s", err, out)
	}
	return out
}

// The picker passes through other sessions on its way: a done pane there
// mustn't count as seen, since you never looked at it.
func TestADonePaneIsSeenOnlyWhenYouLookAtIt(t *testing.T) {
	s := newSandbox(t, "")
	s.repo("backend")
	for _, name := range []string{"l", "a"} {
		if out, err := s.wisp(s.path("src/backend"), "add", name, "--no-attach"); err != nil {
			t.Fatalf("wisp add: %v\n%s", err, out)
		}
	}
	s.attach("a")
	pane := s.pane("l", "backend:terminal")
	if out, err := s.wisp(s.home, "pane", "status", "done", "--pane", pane); err != nil {
		t.Fatalf("wisp pane status: %v\n%s", err, out)
	}

	// What the hook does once the picker passed through l to a.
	if _, err := s.wisp(s.home, "pane", "seen", pane); err != nil {
		t.Fatal(err)
	}
	if got := s.paneStatus(pane); got != "done" {
		t.Errorf("after passing through, status = %q, want done", got)
	}

	client := s.tmux("list-clients", "-F", "#{client_name}")
	s.tmux("switch-client", "-c", client, "-t", "=l")
	if _, err := s.wisp(s.home, "pane", "seen", pane); err != nil {
		t.Fatal(err)
	}
	if got := s.paneStatus(pane); got != "idle" {
		t.Errorf("after looking, status = %q, want idle", got)
	}
}

func TestAFailedTurnGetsTheFailedFace(t *testing.T) {
	for reason, want := range map[string]string{
		status.ReasonFailed:                  notify.MoodFailed,
		status.ReasonFailed + ": rate_limit": notify.MoodFailed,
		status.ReasonSetupFailed:             notify.MoodFailed,
		"permission":                         notify.MoodNeedsYou,
	} {
		if got := noteMood(status.NeedsYou, reason); got != want {
			t.Errorf("noteMood(needs_you, %q) = %s, want %s", reason, got, want)
		}
	}
}

// agentInPane makes a worktree whose terminal pane runs a process that a
// fake `claude agents --json` reports as an interactive Claude with
// agentJSON's fields. It returns the pane.
func agentInPane(t *testing.T, agentJSON string) (*sandbox, string) {
	s := newSandbox(t, "")
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	pane := s.pane("feat", "backend:terminal")
	// Something running in the pane, for Claude's process.
	s.typeIn(pane, "sleep 600 & echo $! > "+s.path("agent.pid"))
	s.waitFor("the agent process", func() bool { return exists(s.path("agent.pid")) })
	s.write("bin/claude", `#!/bin/sh
echo "[{\"pid\": $(cat `+s.path("agent.pid")+`), \"kind\": \"interactive\", `+agentJSON+`}]"
`)
	return s, pane
}

// statusLine runs the 5-second check once, with the fake claude if there
// is one, and returns the notifier's log.
func (s *sandbox) statusLine() string {
	s.t.Helper()
	log := s.path("notes.log")
	check := exec.Command(s.bin, "status-line")
	check.Dir = s.home
	check.Env = append(append([]string{}, s.env...), "PATH="+s.path("bin")+":"+os.Getenv("PATH"), "WISP_NOTIFIER=log:"+log)
	if out, err := check.CombinedOutput(); err != nil {
		s.t.Fatalf("wisp status-line: %v\n%s", err, out)
	}
	return log
}

// checkSees runs the 5-second check once with a fake claude reporting
// agentJSON's fields for an agent in a pane whose status is working, and
// returns the pane and the notifier's log.
func checkSees(t *testing.T, agentJSON string) (*sandbox, string, string) {
	s, pane := agentInPane(t, agentJSON)
	if out, err := s.wisp(s.home, "pane", "status", "working", "--agent", "claude", "--pane", pane); err != nil {
		t.Fatalf("wisp pane status: %v\n%s", err, out)
	}
	s.run(s.home, "sqlite3", s.path("state/wisp/wisp.db"), "UPDATE panes SET status_since = '2026-01-01T00:00:00Z'")
	return s, pane, s.statusLine()
}

// Claude blocked on a sandbox request fires no hook: only the 5-second
// check sees it, and you should still hear about it.
func TestTheCheckNotifiesWhenAnAgentStartsNeedingYou(t *testing.T) {
	s, pane, log := checkSees(t, `\"status\": \"busy\", \"waitingFor\": \"sandbox request\"`)
	if got := s.paneStatus(pane); got != "needs_you" {
		t.Fatalf("status = %q, want needs_you", got)
	}
	s.waitFor("a notification", func() bool {
		b, _ := os.ReadFile(log)
		return strings.Contains(string(b), "needs you")
	})
}

// The check's working → done is an Esc you pressed: no notification.
func TestTheCheckDoesntNotifyForAnInterruptedTurn(t *testing.T) {
	s, pane, log := checkSees(t, `\"status\": \"idle\"`)
	if got := s.paneStatus(pane); got != "done" {
		t.Fatalf("status = %q, want done", got)
	}
	time.Sleep(notifyDelay + time.Second)
	if b, _ := os.ReadFile(log); len(b) > 0 {
		t.Errorf("notified: %s", b)
	}
}

// The 5-second check learns of a conversation it hasn't seen (an agent
// started before install-hooks, after /clear): the old one's title goes.
func TestTheCheckLearningAnotherConversationForgetsTheOldTitle(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	w := &task.Worktree{Name: "feat", Repo: "r", RepoName: "backend", Path: t.TempDir()}
	if err := task.Create(st, w); err != nil {
		t.Fatal(err)
	}
	if err := status.Register(st, status.Pane{ID: "p1", SessionID: w.TaskID}); err != nil {
		t.Fatal(err)
	}
	if err := status.SaveAgent(st, "p1", status.AgentInfo{SessionID: "A", TranscriptPath: "/a.jsonl", Title: "Fix webhooks"}); err != nil {
		t.Fatal(err)
	}

	noProc := func(int) ([]string, string) { return nil, "" }
	learnAgent(st, "p1", claude.Agent{SessionID: "B", Cwd: w.Path}, t.TempDir(), noProc)
	if got, _ := status.GetAgent(st, "p1"); got != (status.AgentInfo{SessionID: "B"}) {
		t.Errorf("agent = %+v, want only B's id", got)
	}
}

// /resume of an older conversation: its title shows at once, not after
// its next turn.
func TestSessionStartReadsTheResumedConversationsTitle(t *testing.T) {
	s := newSandbox(t, "")
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	pane := s.pane("feat", "backend:terminal")
	s.write("b.jsonl", `{"type":"ai-title","aiTitle":"Older work"}`+"\n")
	in := `{"session_id":"B","transcript_path":"` + s.path("b.jsonl") + `","source":"resume","cwd":"` + s.path("worktrees/feat/backend") + `"}`

	hook := exec.Command(s.bin, "hook", "claude", "SessionStart")
	hook.Env = append(append([]string{}, s.env...), "TMUX_PANE="+pane)
	hook.Stdin = strings.NewReader(in)
	if out, err := hook.CombinedOutput(); err != nil {
		t.Fatalf("wisp hook: %v\n%s", err, out)
	}
	out := s.run(s.home, "sqlite3", s.path("state/wisp/wisp.db"), "SELECT COALESCE(title, '') FROM panes WHERE tmux_pane = '"+pane+"'")
	if out != "Older work" {
		t.Errorf("title = %q, want Older work", out)
	}
}

// set-resume has no --pane: outside tmux it mustn't suggest one.
func TestSetResumeOutsideTmuxDoesntSuggestAFlagItLacks(t *testing.T) {
	s := newSandbox(t, "")
	out, err := s.wisp(s.home, "pane", "set-resume", "--", "claude")
	if err == nil {
		t.Fatalf("set-resume outside tmux succeeded: %s", out)
	}
	if strings.Contains(out, "--pane") || !strings.Contains(out, "TMUX_PANE") {
		t.Errorf("message = %q", out)
	}
}

// inPane runs wisp as a program in the pane would, with its $TMUX_PANE.
func (s *sandbox) inPane(pane string, args ...string) {
	s.t.Helper()
	cmd := exec.Command(s.bin, args...)
	cmd.Env = append(append([]string{}, s.env...), "TMUX_PANE="+pane)
	if out, err := cmd.CombinedOutput(); err != nil {
		s.t.Fatalf("wisp %v: %v\n%s", args, err, out)
	}
}

// paneColumn reads a column of the pane's row in the database.
func (s *sandbox) paneColumn(tmuxPane, column string) string {
	s.t.Helper()
	return s.run(s.home, "sqlite3", s.path("state/wisp/wisp.db"), "SELECT COALESCE("+column+", '') FROM panes WHERE tmux_pane = '"+tmuxPane+"'")
}

// An agent that clears its own resume command (set-resume --clear) isn't
// to be resumed: the 5-second check mustn't record it again.
func TestSetResumeClearStaysCleared(t *testing.T) {
	s, pane := agentInPane(t, `\"status\": \"idle\", \"sessionId\": \"s1\"`)
	if out, err := s.wisp(s.home, "pane", "status", "idle", "--agent", "claude", "--pane", pane); err != nil {
		t.Fatalf("wisp pane status: %v\n%s", err, out)
	}
	s.sql("UPDATE panes SET agent_session_id = 's1' WHERE tmux_pane = ?", pane)
	s.inPane(pane, "pane", "set-resume", "--", "claude", "--resume", "s1")
	s.inPane(pane, "pane", "set-resume", "--clear")

	s.statusLine()
	if got := s.paneColumn(pane, "resume_command"); got != "" {
		t.Errorf("resume command = %s, want none", got)
	}
}

// noClaude makes `claude agents` fail in the sandbox, so the check runs
// without asking a real Claude.
func (s *sandbox) noClaude() { s.write("bin/claude", "#!/bin/sh\nexit 1\n") }

// tmux reuses %N after a restart: a gone pane's row, with or without a
// status, mustn't keep a %N that now belongs to another pane.
func TestTheCheckForgetsTheTmuxPlaceOfGonePanes(t *testing.T) {
	s := newSandbox(t, "")
	s.noClaude()
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	pane := s.pane("feat", "backend:terminal")
	if _, err := s.wisp(s.home, "pane", "register", pane); err != nil {
		t.Fatal(err)
	}
	session := "(SELECT id FROM tasks WHERE tmux_name = 'feat')"
	s.sql("INSERT INTO panes (id, task_id, tmux_pane, window) VALUES ('old', "+session+", ?, '@0')", pane)
	s.sql("INSERT INTO panes (id, task_id, tmux_pane, window) VALUES ('gone', " + session + ", '%999', '@0')")

	s.statusLine()
	db := s.path("state/wisp/wisp.db")
	if got := s.run(s.home, "sqlite3", db, "SELECT id FROM panes WHERE tmux_pane = '"+pane+"'"); got == "old" || strings.Contains(got, "\n") {
		t.Errorf("rows at %s: %q, want only the live pane's", pane, got)
	}
	if got := s.run(s.home, "sqlite3", db, "SELECT COALESCE(tmux_pane, '') FROM panes WHERE id = 'gone'"); got != "" {
		t.Errorf("gone pane still at %s", got)
	}
}

// An agent's pane moved to another window (break-pane, join-pane) takes
// its icon along: the window it left doesn't keep it.
func TestAWindowIconFollowsAMovedPane(t *testing.T) {
	s := newSandbox(t, "")
	s.noClaude()
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	terminal := s.pane("feat", "backend:terminal")
	agent := s.tmux("split-window", "-d", "-P", "-F", "#{pane_id}", "-t", terminal)
	if out, err := s.wisp(s.home, "pane", "status", "working", "--pane", agent); err != nil {
		t.Fatalf("wisp pane status: %v\n%s", err, out)
	}
	from := s.tmux("display-message", "-p", "-t", agent, "#{window_id}")
	icon := func(window string) string { return s.tmux("show-options", "-wqv", "-t", window, "@ws_icon") }
	if icon(from) == "" {
		t.Fatal("no icon before the move")
	}

	s.tmux("break-pane", "-d", "-s", agent)
	to := s.tmux("display-message", "-p", "-t", agent, "#{window_id}")
	s.statusLine()
	if got := icon(from); got != "" {
		t.Errorf("window %s it left shows %q", from, got)
	}
	if got := icon(to); got == "" {
		t.Errorf("window %s it moved to shows no icon", to)
	}
}

// A `claude -p` run inside an agent's pane (the agent ran it, or a script
// did) has the pane's $TMUX_PANE, so its hooks reach wisp too. They aren't
// the pane's agent: they mustn't change its status or conversation.
func TestAPrintRunInsideAPaneLeavesItsStatusAlone(t *testing.T) {
	s := newSandbox(t, "")
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	pane := s.pane("feat", "backend:terminal")
	if out, err := s.wisp(s.home, "pane", "status", "working", "--agent", "claude", "--pane", pane); err != nil {
		t.Fatalf("wisp pane status: %v\n%s", err, out)
	}
	// A claude whose turn ends at once: its Stop hook runs under it, as
	// Claude Code runs hooks.
	s.write("bin/claude", "#!/bin/sh\necho '{\"session_id\":\"inner\"}' | "+s.bin+" hook claude Stop\n")
	claudeRun := func(args ...string) {
		cmd := exec.Command(s.path("bin/claude"), args...)
		cmd.Env = append(append([]string{}, s.env...), "TMUX_PANE="+pane)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("claude %v: %v\n%s", args, err, out)
		}
	}

	claudeRun("-p", "summarise the diff")
	if got := s.paneStatus(pane); got != "working" {
		t.Errorf("after a -p run, status = %q, want working", got)
	}
	if got := s.paneColumn(pane, "agent_session_id"); got != "" {
		t.Errorf("after a -p run, conversation = %q, want none", got)
	}

	claudeRun() // the pane's own agent ending its turn does count
	if got := s.paneStatus(pane); got != "done" {
		t.Errorf("after the agent's Stop, status = %q, want done", got)
	}
}

// A notification says what happened, and in which conversation, in its
// subtitle, and the task's outcome line in its body. macOS cuts a subtitle
// at about 33 characters but wraps the body, so the outcome goes where it
// fits; "done" or "needs you" leads the subtitle, so a cut keeps it.
func TestANotificationCarriesTheTasksOutcome(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	w := &task.Worktree{Name: "feat", Repo: "r", RepoName: "backend", Path: t.TempDir()}
	if err := task.Create(st, w); err != nil {
		t.Fatal(err)
	}
	if err := status.Register(st, status.Pane{ID: "p1", SessionID: w.TaskID, TmuxPane: "%7"}); err != nil {
		t.Fatal(err)
	}
	if err := status.SaveAgent(st, "p1", status.AgentInfo{SessionID: "A", Title: "Host function for entity notes"}); err != nil {
		t.Fatal(err)
	}
	p := &status.Pane{ID: "p1", SessionID: w.TaskID, TmuxPane: "%7", Status: status.Done}

	n := noteFor(st, p, "ENG-3768")
	if n.Title != "ENG-3768" || n.Subtitle != "" || n.Message != "done · Host function for entity notes" {
		t.Errorf("with no outcome: %+v", n)
	}
	if err := task.SetAbout(st, w.TaskID, "Ship the batch RFC · draft in review"); err != nil {
		t.Fatal(err)
	}
	n = noteFor(st, p, "ENG-3768")
	if n.Subtitle != "done · Host function for entity notes" || n.Message != "Ship the batch RFC · draft in review" || n.Pane != "%7" || n.Mood != notify.MoodDone {
		t.Errorf("with an outcome: %+v", n)
	}
}
