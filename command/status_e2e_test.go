package command

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"wisp/lib/client"
	"wisp/lib/common/qid"
	"wisp/lib/domain-status/notify"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/testkit"
)

// paneStatus is a wisp pane's status, read with wisp info's sibling: the
// database. It's the status of the pane's open agent.
func (s *sandbox) paneStatus(tmuxPane string) string {
	s.T.Helper()
	out, err := s.Try(s.Home, "sqlite3", s.Path("state/wisp/wisp.db"), "SELECT COALESCE((SELECT s.status FROM status s "+
		"JOIN agent a ON a.id = s.agent_id JOIN pane p ON p.id = a.pane_id "+
		"WHERE a.ended_at IS NULL AND p.tmux_pane = '"+tmuxPane+"'), '')")
	if err != nil {
		s.T.Fatalf("sqlite3: %v\n%s", err, out)
	}
	return out
}

// The picker passes through other sessions on its way: a done pane there
// mustn't count as seen, since you never looked at it.
func TestADonePaneIsSeenOnlyWhenYouLookAtIt(t *testing.T) {
	s := newSandbox(t, "")
	s.Repo("backend")
	for _, name := range []string{"l", "a"} {
		if out, err := s.Wisp(s.Path("src/backend"), "add", name, "--no-attach"); err != nil {
			t.Fatalf("wisp add: %v\n%s", err, out)
		}
	}
	s.Attach("a")
	pane := s.Pane("l", "backend:terminal")
	if out, err := s.Wisp(s.Home, "pane", "status", "done", "--pane", pane); err != nil {
		t.Fatalf("wisp pane status: %v\n%s", err, out)
	}

	// What the hook does once the picker passed through l to a.
	if _, err := s.Wisp(s.Home, "pane", "seen", pane); err != nil {
		t.Fatal(err)
	}
	if got := s.paneStatus(pane); got != "done" {
		t.Errorf("after passing through, status = %q, want done", got)
	}

	client := s.Tmux("list-clients", "-F", "#{client_name}")
	s.Tmux("switch-client", "-c", client, "-t", "=l")
	if _, err := s.Wisp(s.Home, "pane", "seen", pane); err != nil {
		t.Fatal(err)
	}
	if got := s.paneStatus(pane); got != "idle" {
		t.Errorf("after looking, status = %q, want idle", got)
	}
}

// agentInPane makes a worktree whose terminal pane runs a process that a
// fake `claude agents --json` reports as an interactive Claude with
// agentJSON's fields. It returns the pane.
func agentInPane(t *testing.T, agentJSON string) (*sandbox, string) {
	s := newSandbox(t, "")
	s.Repo("backend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	pane := s.Pane("feat", "backend:terminal")
	// Something running in the pane, for Claude's process.
	s.TypeIn(pane, "sleep 600 & echo $! > "+s.Path("agent.pid"))
	s.WaitFor("the agent process", func() bool { return testkit.Exists(s.Path("agent.pid")) })
	s.Write("bin/claude", `#!/bin/sh
echo "[{\"pid\": $(cat `+s.Path("agent.pid")+`), \"kind\": \"interactive\", `+agentJSON+`}]"
`)
	return s, pane
}

// statusLine runs the sandbox wispd's status chore once, now, with the
// fake claude if there is one, then wisp status-line, which only reads
// what it left; it returns what the status line printed.
func (s *sandbox) statusLine() string {
	s.T.Helper()
	s.chore("status")
	out, err := s.Wisp(s.Home, "status-line")
	if err != nil {
		s.T.Fatalf("wisp status-line: %v\n%s", err, out)
	}
	return out
}

// chore runs one of the sandbox wispd's chores once, now, through its
// test route (POST /v1/test/chores/{name}): its timers are off
// (WISP_TEST_CHORES=manual, F5).
func (s *sandbox) chore(name string) {
	s.T.Helper()
	s.StartWispd()
	if err := client.New(s.Socket()).Do(context.Background(), 30*time.Second, http.MethodPost, "/v1/test/chores/"+name, nil, nil); err != nil {
		s.T.Fatalf("POST /v1/test/chores/%s: %v", name, err)
	}
}

// checkSees runs the 5-second check once with a fake claude reporting
// agentJSON's fields for an agent in a pane whose status is working, and
// returns the pane.
func checkSees(t *testing.T, agentJSON string) (*sandbox, string) {
	s, pane := agentInPane(t, agentJSON)
	if out, err := s.Wisp(s.Home, "pane", "status", "working", "--agent", "claude", "--pane", pane); err != nil {
		t.Fatalf("wisp pane status: %v\n%s", err, out)
	}
	s.Run(s.Home, "sqlite3", s.Path("state/wisp/wisp.db"), "UPDATE status SET since = '2026-01-01T00:00:00Z'")
	s.statusLine()
	return s, pane
}

// Claude blocked on a sandbox request fires no hook: only the 5-second
// check sees it, and you should still hear about it.
func TestTheCheckNotifiesWhenAnAgentStartsNeedingYou(t *testing.T) {
	s, pane := checkSees(t, `\"status\": \"busy\", \"waitingFor\": \"sandbox request\"`)
	if got := s.paneStatus(pane); got != "needs_you" {
		t.Fatalf("status = %q, want needs_you", got)
	}
	s.WaitFor("a notification", func() bool { return strings.Contains(strings.Join(s.notes(), "\n"), "needs you") })
}

// notes delivers the notes due now (POST /v1/test/chores/notify: the
// consumers, the notify chore, the consumers again) and gives the sandbox
// wispd's notifier log, one line per notification.
func (s *sandbox) notes() []string {
	s.T.Helper()
	s.chore("notify")
	b, _ := os.ReadFile(s.Path("notes.log"))
	if len(b) == 0 {
		return nil
	}
	return strings.Split(strings.TrimRight(string(b), "\n"), "\n")
}

// featPane adds the task feat, with no client attached, and returns its
// terminal pane.
func featPane(t *testing.T) (*sandbox, string) {
	s := newSandbox(t, "")
	s.Repo("backend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	return s, s.Pane("feat", "backend:terminal")
}

func TestAStatusNotifiesOnceAfterTwoSeconds(t *testing.T) {
	s, pane := featPane(t)
	if out, err := s.Wisp(s.Home, "pane", "status", "needs_you", "--agent", "claude", "--pane", pane); err != nil {
		t.Fatalf("wisp pane status: %v\n%s", err, out)
	}
	if got := s.notes(); len(got) != 0 {
		t.Fatalf("notifications at once = %q, want none before %v", got, notify.Delay)
	}
	time.Sleep(notify.Delay + time.Second)
	s.notes()
	got := s.notes()
	if len(got) != 1 {
		t.Fatalf("notifications = %q, want exactly one", got)
	}
	if _, fields, _ := strings.Cut(got[0], "\t"); fields != "feat\tneeds you\t"+pane {
		t.Errorf("notification = %q, want feat, needs you and %s", fields, pane)
	}
}

// A failed setup needs you and is notified once, with the failed text.
func TestAFailedSetupNotifiesOnce(t *testing.T) {
	s := newSandbox(t, "setup = [\"exit 3\"]\n[[windows]]\nname = \"terminal\"\ncommand = \"\"\n")
	s.NoClaude()
	s.Repo("backend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	s.WaitFor("the failed setup's notification", func() bool { return len(s.notes()) > 0 })
	time.Sleep(notify.Delay + time.Second)
	got := s.notes()
	t.Logf("notifications: %q", got)
	if len(got) != 1 {
		t.Fatalf("notifications = %q, want exactly one", got)
	}
	if _, fields, _ := strings.Cut(got[0], "\t"); !strings.HasPrefix(fields, "feat\tneeds you (setup failed)\t") {
		t.Errorf("notification = %q, want feat and needs you (setup failed)", fields)
	}
}

// Decision 16: looking at the pane before the notification is due drops
// it, even if you look away again before then.
func TestLookingAtThePaneMeanwhileDropsIt(t *testing.T) {
	s, pane := featPane(t)
	s.Attach("keep")
	if out, err := s.Wisp(s.Home, "pane", "status", "needs_you", "--agent", "claude", "--pane", pane); err != nil {
		t.Fatalf("wisp pane status: %v\n%s", err, out)
	}
	set := time.Now()
	client := s.Tmux("list-clients", "-F", "#{client_name}")
	s.Tmux("switch-client", "-c", client, "-t", "=feat")
	if out, err := s.Wisp(s.Home, "pane", "seen", pane); err != nil {
		t.Fatalf("wisp pane seen: %v\n%s", err, out)
	}
	s.Tmux("switch-client", "-c", client, "-t", "=keep")
	if d := time.Since(set); d > time.Second {
		t.Fatalf("looked after %v, want within 1 s", d)
	}
	time.Sleep(3*time.Second - time.Since(set))
	if got := s.notes(); len(got) != 0 {
		t.Errorf("notifications = %q, want none", got)
	}
}

// stopHook runs wisp's Claude Code Stop hook as the agent in the pane, as
// Claude Code does when a turn ends.
func (s *sandbox) stopHook(pane string) {
	s.T.Helper()
	s.StartWispd() // the hook hands its event to wispd
	cmd := exec.Command(s.Bin, "hook", "claude", "Stop")
	cmd.Env = append(append([]string{}, s.Env...), "TMUX_PANE="+pane)
	cmd.Stdin = strings.NewReader(`{"session_id":"C","cwd":"` + s.Path("worktrees/feat/backend") + `"}`)
	if out, err := cmd.CombinedOutput(); err != nil {
		s.T.Fatalf("wisp hook claude Stop: %v\n%s", err, out)
	}
}

// A turn that ends in a pane you aren't looking at notifies once.
func TestAStopHookInAnUnfocusedPaneNotifiesOnce(t *testing.T) {
	s, pane := featPane(t)
	s.stopHook(pane)

	time.Sleep(notify.Delay + time.Second)
	if got := s.paneStatus(pane); got != "done" {
		t.Fatalf("status = %q, want done", got)
	}
	s.notes()
	got := s.notes()
	if len(got) != 1 {
		t.Fatalf("notifications = %q, want exactly one", got)
	}
	if _, fields, _ := strings.Cut(got[0], "\t"); fields != "feat\tdone\t"+pane {
		t.Errorf("notification = %q, want feat, done and %s", fields, pane)
	}
}

// A turn that ends in the pane you're looking at notifies nothing.
func TestAStopHookInTheFocusedPaneNotifiesNothing(t *testing.T) {
	s, pane := featPane(t)
	s.Attach("keep")
	client := s.Tmux("list-clients", "-F", "#{client_name}")
	s.Tmux("switch-client", "-c", client, "-t", "=feat")
	s.Tmux("select-window", "-t", "=feat:backend:terminal")
	s.stopHook(pane)

	time.Sleep(notify.Delay + time.Second)
	if got := s.paneStatus(pane); got != "idle" {
		t.Errorf("status = %q, want idle: you watched it finish", got)
	}
	if got := s.notes(); len(got) != 0 {
		t.Errorf("notifications = %q, want none", got)
	}
}

// The check's working → done is an Esc you pressed: no notification.
func TestTheCheckDoesntNotifyForAnInterruptedTurn(t *testing.T) {
	s, pane := checkSees(t, `\"status\": \"idle\"`)
	if got := s.paneStatus(pane); got != "done" {
		t.Fatalf("status = %q, want done", got)
	}
	time.Sleep(notify.Delay + time.Second)
	if got := s.notes(); len(got) > 0 {
		t.Errorf("notified: %q", got)
	}
}

// /resume of an older conversation: its title shows at once, not after
// its next turn.
func TestSessionStartReadsTheResumedConversationsTitle(t *testing.T) {
	s := newSandbox(t, "")
	s.Repo("backend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	pane := s.Pane("feat", "backend:terminal")
	s.Write("b.jsonl", `{"type":"ai-title","aiTitle":"Older work"}`+"\n")
	in := `{"session_id":"B","transcript_path":"` + s.Path("b.jsonl") + `","source":"resume","cwd":"` + s.Path("worktrees/feat/backend") + `"}`

	s.StartWispd()
	hook := exec.Command(s.Bin, "hook", "claude", "SessionStart")
	hook.Env = append(append([]string{}, s.Env...), "TMUX_PANE="+pane)
	hook.Stdin = strings.NewReader(in)
	if out, err := hook.CombinedOutput(); err != nil {
		t.Fatalf("wisp hook: %v\n%s", err, out)
	}
	// wispd reads the transcript once it has answered the hook.
	s.WaitFor("the conversation's title", func() bool { return s.conversationColumn(pane, "name") != "" })
	if out := s.conversationColumn(pane, "name"); out != "Older work" {
		t.Errorf("title = %q, want Older work", out)
	}
}

// set-resume has no --pane: outside tmux it mustn't suggest one.
func TestSetResumeOutsideTmuxDoesntSuggestAFlagItLacks(t *testing.T) {
	s := newSandbox(t, "")
	out, err := s.Wisp(s.Home, "pane", "set-resume", "--", "claude")
	if err == nil {
		t.Fatalf("set-resume outside tmux succeeded: %s", out)
	}
	if strings.Contains(out, "--pane") || !strings.Contains(out, "TMUX_PANE") {
		t.Errorf("message = %q", out)
	}
}

// inPane runs wisp as a program in the pane would, with its $TMUX and
// $TMUX_PANE.
func (s *sandbox) inPane(pane string, args ...string) {
	s.T.Helper()
	s.StartWispd()
	cmd := exec.Command(s.Bin, args...)
	cmd.Env = append(append([]string{}, s.Env...), s.paneEnv(pane)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		s.T.Fatalf("wisp %v: %v\n%s", args, err, out)
	}
}

// agentColumn reads a column of the pane's open agent in the database.
func (s *sandbox) agentColumn(tmuxPane, column string) string {
	s.T.Helper()
	return s.Run(s.Home, "sqlite3", s.Path("state/wisp/wisp.db"), "SELECT COALESCE(a."+column+", '') FROM agent a "+
		"JOIN pane p ON p.id = a.pane_id WHERE a.ended_at IS NULL AND p.tmux_pane = '"+tmuxPane+"'")
}

// conversationColumn reads a column of the conversation the pane's open
// agent is in.
func (s *sandbox) conversationColumn(tmuxPane, column string) string {
	s.T.Helper()
	return s.Run(s.Home, "sqlite3", s.Path("state/wisp/wisp.db"), "SELECT COALESCE(c."+column+", '') FROM conversation c "+
		"JOIN agent a ON a.id = c.agent_id JOIN pane p ON p.id = a.pane_id "+
		"WHERE a.ended_at IS NULL AND p.tmux_pane = '"+tmuxPane+"' ORDER BY c.started_at DESC LIMIT 1")
}

// A pane's agent follows Claude's SessionStart: /clear and compaction keep
// it, a fresh start ends it and begins another.
func TestSessionStartKeepsOrReplacesThePanesAgent(t *testing.T) {
	s, pane := titleSandbox(t, "")
	first := s.agentColumn(pane, "id")
	if first == "" || s.agentColumn(pane, "harness") != "claude" {
		t.Fatalf("after a fresh start, the pane's agent = %q (%s)", first, s.agentColumn(pane, "harness"))
	}
	s.claudeHook(pane, "SessionStart", `"source":"clear"`)
	s.claudeHook(pane, "SessionStart", `"source":"compact"`)
	if got := s.agentColumn(pane, "id"); got != first {
		t.Errorf("after /clear and compaction, the pane's agent = %q, want %s", got, first)
	}

	s.claudeHook(pane, "SessionStart", `"source":"startup"`)
	second := s.agentColumn(pane, "id")
	if second == "" || second == first {
		t.Errorf("after a fresh start, the pane's agent = %q, want a new one", second)
	}
	db := s.Path("state/wisp/wisp.db")
	if got := s.Run(s.Home, "sqlite3", db, "SELECT COALESCE(ended_at, '') FROM agent WHERE id = '"+first+"'"); got == "" {
		t.Errorf("the first agent didn't end")
	}
	// The new agent's history starts with it.
	out, err := s.Wisp(s.Home, "explain", pane)
	if n := strings.Count(out, " → "); err != nil || n != 1 {
		t.Errorf("wisp explain after a fresh start = %v\n%s\nwant only the new agent's one change", err, out)
	}
}

// A status is held by the pane's agent. A report naming no harness in a
// pane with no agent starts one; clearing a pane with no agent clears
// nothing and starts none.
func TestAReportInAPaneWithNoAgentStartsOne(t *testing.T) {
	s := newSandbox(t, "")
	s.NoClaude()
	s.Repo("backend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	pane := s.Pane("feat", "backend:terminal")
	if out, err := s.Wisp(s.Home, "pane", "status", "none", "--pane", pane); err != nil {
		t.Fatalf("wisp pane status none: %v\n%s", err, out)
	}
	if got := s.agentColumn(pane, "id"); got != "" {
		t.Errorf("clearing the status started agent %s", got)
	}
	if out, err := s.Wisp(s.Home, "pane", "status", "working", "--pane", pane); err != nil {
		t.Fatalf("wisp pane status working: %v\n%s", err, out)
	}
	if s.agentColumn(pane, "id") == "" || s.paneStatus(pane) != "working" {
		t.Errorf("after a report, agent %q with status %q; want an agent working", s.agentColumn(pane, "id"), s.paneStatus(pane))
	}
}

// openAgents counts a pane's open agents.
func (s *sandbox) openAgents(paneID string) string {
	s.T.Helper()
	return s.Run(s.Home, "sqlite3", s.Path("state/wisp/wisp.db"),
		"SELECT COUNT(*) FROM agent WHERE ended_at IS NULL AND pane_id = '"+paneID+"'")
}

// agentRow reads columns of an agent by its id.
func (s *sandbox) agentRow(id, columns string) string {
	s.T.Helper()
	return s.Run(s.Home, "sqlite3", s.Path("state/wisp/wisp.db"), "SELECT "+columns+" FROM agent WHERE id = '"+id+"'")
}

// Quitting Claude ends its agent, keeping its resume record; /clear's
// SessionEnd doesn't, since the same agent goes on.
func TestSessionEndEndsTheAgentButClearDoesNot(t *testing.T) {
	s, pane := titleSandbox(t, "")
	id := s.agentColumn(pane, "id")
	wsPane := s.agentColumn(pane, "pane_id")
	s.SQL(`UPDATE agent SET resume_command = '["claude","--resume","C"]' WHERE id = ?`, id)

	s.claudeHook(pane, "SessionEnd", `"reason":"clear"`)
	if got := s.agentColumn(pane, "id"); got != id {
		t.Fatalf("after /clear's SessionEnd, the pane's agent = %q, want %s open", got, id)
	}

	s.claudeHook(pane, "SessionEnd", `"reason":"prompt_input_exit"`)
	if got := s.openAgents(wsPane); got != "0" {
		t.Errorf("after quitting, the pane has %s open agents, want none", got)
	}
	if got := s.agentRow(id, "ended_at IS NOT NULL, resume_command"); got != `1|["claude","--resume","C"]` {
		t.Errorf("the quit agent: %q, want it ended with its resume record", got)
	}
}

// /resume inside Claude ends its session and starts another: the same
// agent goes on, even in a conversation wisp doesn't know.
func TestSessionEndForAResumeKeepsTheAgent(t *testing.T) {
	s, pane := titleSandbox(t, "")
	id := s.agentColumn(pane, "id")
	s.claudeHook(pane, "SessionEnd", `"reason":"resume"`)
	s.claudeHook(pane, "SessionStart", `"source":"resume","session_id":"unknown"`)
	if got := s.agentColumn(pane, "id"); got != id {
		t.Errorf("after /resume, the pane's agent = %q, want %s", got, id)
	}
}

// You quit Claude in one pane and resume its conversation in another: it's
// the same agent, now in the other pane, with its history.
func TestResumeInAnotherPaneReopensTheQuitAgent(t *testing.T) {
	s, p := titleSandbox(t, "")
	id := s.agentColumn(p, "id")
	started := s.agentRow(id, "started_at")
	s.claudeHook(p, "UserPromptSubmit", `"prompt":"go on"`) // a status change in p
	s.claudeHook(p, "SessionEnd", `"reason":"prompt_input_exit"`)

	q := s.Tmux("split-window", "-d", "-P", "-F", "#{pane_id}", "-t", p)
	s.claudeHook(q, "SessionStart", `"source":"resume"`)

	if got := s.agentColumn(q, "id"); got != id {
		t.Fatalf("after resuming in another pane, its agent = %q, want %s", got, id)
	}
	qID := s.Tmux("display-message", "-p", "-t", q, "#{@ws_pane}")
	if got := s.agentRow(id, "pane_id || ' ' || started_at || ' ' || (ended_at IS NULL)"); got != qID+" "+started+" 1" {
		t.Errorf("the agent: %q, want open in %s since %s", got, qID, started)
	}
	// Its history in p goes along: wisp explain shows it in q.
	pID := s.Tmux("display-message", "-p", "-t", p, "#{@ws_pane}")
	db := s.Path("state/wisp/wisp.db")
	if got := s.Run(s.Home, "sqlite3", db, "SELECT COUNT(*) > 0 FROM status_history WHERE agent_id = '"+id+"' AND pane_id = '"+pID+"'"); got != "1" {
		t.Errorf("the agent's history has no rows from the pane it left")
	}
	out, err := s.Wisp(s.Home, "explain", q)
	if err != nil || !strings.Contains(out, "hook   idle → working") {
		t.Errorf("wisp explain %s = %v\n%s\nwant the history from the pane it left", q, err, out)
	}
}

// The 5-second check finds a Claude that exited without SessionEnd and
// ends its agent. A pane that's gone, as when tmux dies, ends its agent
// too.
func TestTheCheckEndsTheAgentOfAClaudeThatExited(t *testing.T) {
	s := newSandbox(t, "")
	s.Repo("backend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	pane := s.Pane("feat", "backend:terminal")
	if out, err := s.Wisp(s.Home, "pane", "status", "working", "--agent", "claude", "--pane", pane); err != nil {
		t.Fatalf("wisp pane status: %v\n%s", err, out)
	}
	id := s.agentColumn(pane, "id")
	s.SQL("UPDATE agent SET started_at = '2025-01-01T00:00:00.000000000Z' WHERE id = ?", id)
	// An agent started after the status the check reads isn't the one
	// that exited.
	later := s.Tmux("split-window", "-d", "-P", "-F", "#{pane_id}", "-t", pane)
	if out, err := s.Wisp(s.Home, "pane", "status", "working", "--agent", "claude", "--pane", later); err != nil {
		t.Fatalf("wisp pane status: %v\n%s", err, out)
	}
	laterID := s.agentColumn(later, "id")
	taskID := "(SELECT id FROM task WHERE name = 'feat')"
	session := "(SELECT id FROM session WHERE tmux_name = 'feat')"
	gonePane, goneAgent := fakePane(2), fakeAgent(1)
	s.SQL("INSERT INTO pane (id, display_id, session_id, tmux_pane, window, created_at) VALUES (?, ?, "+session+", '%999', '@0', '2026-01-01T00:00:00.000000000Z')", gonePane, displayOf(gonePane))
	s.SQL("INSERT INTO agent (id, display_id, task_id, pane_id, harness, started_at) VALUES (?, ?, "+taskID+", ?, 'claude', '2026-01-01T00:00:00.000000000Z')", goneAgent, displayOf(goneAgent), gonePane)
	s.SQL("INSERT INTO status (agent_id, status, since) VALUES (?, 'working', '2026-01-01T00:00:00Z')", goneAgent)
	s.Run(s.Home, "sqlite3", s.Path("state/wisp/wisp.db"), "UPDATE status SET since = '2026-01-01T00:00:00Z'")
	s.Write("bin/claude", "#!/bin/sh\necho '[]'\n") // no Claude runs

	s.statusLine()
	if got := s.agentRow(id, "ended_at IS NOT NULL"); got != "1" {
		t.Errorf("the exited Claude's agent ended: %s, want 1", got)
	}
	wsPane := s.Tmux("display-message", "-p", "-t", pane, "#{@ws_pane}")
	if got := s.openAgents(wsPane); got != "0" {
		t.Errorf("the pane has %s open agents after the check, want none", got)
	}
	if got := s.agentRow(laterID, "ended_at IS NULL"); got != "1" {
		t.Errorf("an agent started after the status the check read ended")
	}
	// A gone pane's harness went with it: restore reopens its agent.
	if got := s.agentRow(goneAgent, "ended_at IS NOT NULL"); got != "1" {
		t.Errorf("the gone pane's agent is still open")
	}
}

// A harness that reports by hand gets an agent in its pane, named by it.
func TestAHarnessReportingByHandGetsAnAgent(t *testing.T) {
	s := newSandbox(t, "")
	s.Repo("backend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	pane := s.Pane("feat", "backend:terminal")
	if out, err := s.Wisp(s.Home, "pane", "status", "working", "--agent", "omp", "--pane", pane); err != nil {
		t.Fatalf("wisp pane status: %v\n%s", err, out)
	}
	id := s.agentColumn(pane, "id")
	if id == "" || s.agentColumn(pane, "harness") != "omp" {
		t.Fatalf("the pane's agent = %q (%s), want an omp agent", id, s.agentColumn(pane, "harness"))
	}
	if out, err := s.Wisp(s.Home, "pane", "status", "idle", "--agent", "omp", "--pane", pane); err != nil {
		t.Fatalf("wisp pane status: %v\n%s", err, out)
	}
	if got := s.agentColumn(pane, "id"); got != id {
		t.Errorf("a second report gave agent %q, want %s kept", got, id)
	}
}

// An agent that clears its own resume command (set-resume --clear) isn't
// to be resumed: the 5-second check mustn't record it again.
func TestSetResumeClearStaysCleared(t *testing.T) {
	s, pane := agentInPane(t, `\"status\": \"idle\", \"sessionId\": \"s1\"`)
	if out, err := s.Wisp(s.Home, "pane", "status", "idle", "--agent", "claude", "--pane", pane); err != nil {
		t.Fatalf("wisp pane status: %v\n%s", err, out)
	}
	s.SQL(`INSERT INTO conversation (agent_id, session_id, started_at) SELECT a.id, 's1', ? FROM agent a
		JOIN pane p ON p.id = a.pane_id WHERE a.ended_at IS NULL AND p.tmux_pane = ?`, sqlite.Now(), pane)
	s.inPane(pane, "pane", "set-resume", "--", "claude", "--resume", "s1")
	s.inPane(pane, "pane", "set-resume", "--clear")

	s.statusLine()
	if got := s.agentColumn(pane, "resume_command"); got != "" {
		t.Errorf("resume command = %s, want none", got)
	}
}

// tmux reuses %N after a restart: a gone pane's row, with or without a
// status, mustn't keep a %N that now belongs to another pane.
func TestTheCheckForgetsTheTmuxPlaceOfGonePanes(t *testing.T) {
	s := newSandbox(t, "")
	s.NoClaude()
	s.Repo("backend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	pane := s.Pane("feat", "backend:terminal")
	if _, err := s.Wisp(s.Home, "pane", "register", pane); err != nil {
		t.Fatal(err)
	}
	session := "(SELECT id FROM session WHERE tmux_name = 'feat')"
	oldPane, gonePane := fakePane(3), fakePane(2)
	s.SQL("INSERT INTO pane (id, display_id, session_id, tmux_pane, window, created_at) VALUES (?, ?, "+session+", ?, '@0', '2026-01-01T00:00:00.000000000Z')", oldPane, displayOf(oldPane), pane)
	s.SQL("INSERT INTO pane (id, display_id, session_id, tmux_pane, window, created_at) VALUES (?, ?, "+session+", '%999', '@0', '2026-01-01T00:00:00.000000000Z')", gonePane, displayOf(gonePane))

	s.statusLine()
	db := s.Path("state/wisp/wisp.db")
	if got := s.Run(s.Home, "sqlite3", db, "SELECT id FROM pane WHERE tmux_pane = '"+pane+"'"); got == oldPane || strings.Contains(got, "\n") {
		t.Errorf("rows at %s: %q, want only the live pane's", pane, got)
	}
	if got := s.Run(s.Home, "sqlite3", db, "SELECT COALESCE(tmux_pane, '') FROM pane WHERE id = '"+gonePane+"'"); got != "" {
		t.Errorf("gone pane still at %s", got)
	}
}

// An agent's pane moved to another window (break-pane, join-pane) takes
// its icon along: the window it left doesn't keep it.
func TestAWindowIconFollowsAMovedPane(t *testing.T) {
	s := newSandbox(t, "")
	s.NoClaude()
	s.Repo("backend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	terminal := s.Pane("feat", "backend:terminal")
	agent := s.Tmux("split-window", "-d", "-P", "-F", "#{pane_id}", "-t", terminal)
	if out, err := s.Wisp(s.Home, "pane", "status", "working", "--pane", agent); err != nil {
		t.Fatalf("wisp pane status: %v\n%s", err, out)
	}
	from := s.Tmux("display-message", "-p", "-t", agent, "#{window_id}")
	icon := func(window string) string { return s.Tmux("show-options", "-wqv", "-t", window, "@ws_icon") }
	if icon(from) == "" {
		t.Fatal("no icon before the move")
	}

	s.Tmux("break-pane", "-d", "-s", agent)
	to := s.Tmux("display-message", "-p", "-t", agent, "#{window_id}")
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
	s.Repo("backend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	pane := s.Pane("feat", "backend:terminal")
	if out, err := s.Wisp(s.Home, "pane", "status", "working", "--agent", "claude", "--pane", pane); err != nil {
		t.Fatalf("wisp pane status: %v\n%s", err, out)
	}
	// A claude whose turn ends at once: its Stop hook runs under it, as
	// Claude Code runs hooks.
	s.Write("bin/claude", "#!/bin/sh\necho '{\"session_id\":\"inner\"}' | "+s.Bin+" hook claude Stop\n")
	claudeRun := func(args ...string) {
		cmd := exec.Command(s.Path("bin/claude"), args...)
		cmd.Env = append(append([]string{}, s.Env...), "TMUX_PANE="+pane)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("claude %v: %v\n%s", args, err, out)
		}
	}

	claudeRun("-p", "summarise the diff")
	if got := s.paneStatus(pane); got != "working" {
		t.Errorf("after a -p run, status = %q, want working", got)
	}
	if got := s.conversationColumn(pane, "session_id"); got != "" {
		t.Errorf("after a -p run, conversation = %q, want none", got)
	}

	claudeRun() // the pane's own agent ending its turn does count
	if got := s.paneStatus(pane); got != "done" {
		t.Errorf("after the agent's Stop, status = %q, want done", got)
	}
}

// A pane that dies takes its agent's harness with it: its agent ends, and
// resuming its conversation in another pane reopens it there.
func TestAGonePanesAgentIsReopenedByAResumeInAnotherPane(t *testing.T) {
	s := newSandbox(t, "")
	s.NoClaude()
	s.Repo("backend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	p := s.Pane("feat", "backend:terminal")
	s.Write("c.jsonl", "")
	s.claudeHook(p, "SessionStart", `"source":"startup"`)
	id := s.agentColumn(p, "id")
	if id == "" {
		t.Fatal("no agent after SessionStart")
	}
	q := s.Tmux("split-window", "-d", "-P", "-F", "#{pane_id}", "-t", p)
	s.Tmux("kill-pane", "-t", p)

	s.statusLine()
	if got := s.agentRow(id, "ended_at IS NOT NULL"); got != "1" {
		t.Fatalf("the dead pane's agent ended: %s, want 1", got)
	}
	s.claudeHook(q, "SessionStart", `"source":"resume"`)
	if got := s.agentColumn(q, "id"); got != id {
		t.Errorf("after resuming its conversation in another pane, the agent = %q, want %s", got, id)
	}
}

// Claude quit and its SessionEnd ended its agent, but the check's list
// of running Claudes still shows it. The check then reopens that agent
// rather than start an empty one in its conversation.
func TestTheCheckReopensTheEndedAgentOfTheConversationItSees(t *testing.T) {
	s, pane := agentInPane(t, `\"status\": \"busy\", \"sessionId\": \"S\"`)
	if out, err := s.Wisp(s.Home, "pane", "status", "working", "--agent", "claude", "--pane", pane); err != nil {
		t.Fatalf("wisp pane status: %v\n%s", err, out)
	}
	id := s.agentColumn(pane, "id")
	s.SQL(`INSERT INTO conversation (agent_id, session_id, started_at) VALUES (?, 'S', ?)`, id, sqlite.Now())
	if out, err := s.Wisp(s.Home, "pane", "status", "none", "--pane", pane); err != nil {
		t.Fatalf("wisp pane status none: %v\n%s", err, out)
	}
	s.SQL(`UPDATE agent SET ended_at = ? WHERE id = ?`, sqlite.Now(), id)

	s.statusLine()
	if got := s.agentColumn(pane, "id"); got != id {
		t.Errorf("after the check, the pane's agent = %q, want %s reopened", got, id)
	}
}

// A pane wisp registers for the first time is tagged with a new pane qid.
func TestRegisterPaneTagsANewPaneWithAPaneQid(t *testing.T) {
	s := newSandbox(t, "")
	s.NoClaude()
	s.Repo("backend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	fresh := s.Tmux("split-window", "-d", "-P", "-F", "#{pane_id}", "-t", s.Pane("feat", "backend:terminal"))
	if out, err := s.Wisp(s.Home, "pane", "register", fresh); err != nil {
		t.Fatalf("wisp pane register: %v\n%s", err, out)
	}
	tag := s.Tmux("show-options", "-pqv", "-t", fresh, "@ws_pane")
	if _, err := qid.ParseOf[qid.Pane](tag); err != nil {
		t.Errorf("@ws_pane = %q: %v", tag, err)
	}
	if got := s.Run(s.Home, "sqlite3", s.Path("state/wisp/wisp.db"), "SELECT display_id FROM pane WHERE id = '"+tag+"'"); got != qid.Qid(tag).DisplayID() {
		t.Errorf("the pane's display_id = %q, want %q", got, qid.Qid(tag).DisplayID())
	}
}

// agentStatus is the status of a before16 sandbox's agent: status and seen,
// "" when it has none.
func (b *before16) agentStatus() string {
	b.T.Helper()
	return b.read("SELECT status || '|' || seen FROM status WHERE agent_id = '" + b.agentQid + "'")
}

// A hook in a pane tagged before migration 16 reaches the pane's agent
// through the tags' display ids.
func TestHookInAPaneTaggedBefore16RecordsItsStatus(t *testing.T) {
	b := newBefore16(t, "", true, nil)
	if out, err := b.Wisp(b.Home, "pane", "status", "working", "--pane", b.tmuxPane); err != nil {
		t.Fatalf("wisp pane status: %v\n%s", err, out)
	}
	if got := b.agentStatus(); got != "working|1" {
		t.Errorf("the agent's status = %q, want working", got)
	}
	if got := b.read("SELECT task_id || ' ' || pane_id || ' ' || (ended_at IS NULL) FROM agent"); got != b.taskQid+" "+b.paneQid+" 1" {
		t.Errorf("agents: %q, want only the open agent of %s in %s", got, b.taskQid, b.paneQid)
	}
	if session, pane := b.tags(); session != "k7wq2m3x" || pane != "77777777" {
		t.Errorf("tmux tags: @ws_session %q, @ws_pane %q; want them unchanged", session, pane)
	}
}

// Looking at a done pane tagged before migration 16 marks its agent's
// status seen.
func TestFocusInAPaneTaggedBefore16MarksItSeen(t *testing.T) {
	b := newBefore16(t, "", true, func(*before16) []string {
		return []string{`INSERT INTO status (agent_id, status, since, seen) VALUES ('a3a3a3a3', 'done', '2026-11-01T09:00:03Z', 0)`}
	})
	b.Attach("feat")
	if out, err := b.Wisp(b.Home, "pane", "seen", b.tmuxPane); err != nil {
		t.Fatalf("wisp pane seen: %v\n%s", err, out)
	}
	if got := b.agentStatus(); got != "idle|1" {
		t.Errorf("after looking, the agent's status = %q, want idle and seen", got)
	}
}

// Claude quitting in a pane tagged before migration 16 ends the pane's
// agent: its conversation isn't left open to be resumed twice.
func TestSessionEndInAPaneTaggedBefore16EndsItsAgent(t *testing.T) {
	b := newBefore16(t, "", true, func(*before16) []string {
		return []string{`INSERT INTO status (agent_id, status, since) VALUES ('a3a3a3a3', 'working', '2026-11-01T09:00:03Z')`}
	})
	b.claudeHook(b.tmuxPane, "SessionEnd", `"reason":"prompt_input_exit"`)
	if got := b.read("SELECT COUNT(*) || ' ' || SUM(ended_at IS NOT NULL) FROM agent"); got != "1 1" {
		t.Errorf("agents, ended: %q; want the pane's one agent, ended", got)
	}
	if got := b.agentStatus(); got != "" {
		t.Errorf("the ended agent's status = %q, want none", got)
	}
}

// The 5-second check finds a pane tagged before migration 16 where its row
// says: its agent is live, not gone.
func TestTheCheckKeepsTheAgentOfAPaneTaggedBefore16(t *testing.T) {
	b := newBefore16(t, "", true, func(*before16) []string {
		return []string{`INSERT INTO status (agent_id, status, since) VALUES ('a3a3a3a3', 'working', '2026-11-01T09:00:03Z')`}
	})
	b.statusLine()
	if got := b.read("SELECT (ended_at IS NULL) || ' ' || COALESCE(p.tmux_pane, '') FROM agent a JOIN pane p ON p.id = a.pane_id"); got != "1 "+b.tmuxPane {
		t.Errorf("open, pane: %q; want the agent open in %s", got, b.tmuxPane)
	}
	if got := b.agentStatus(); got != "working|1" {
		t.Errorf("the agent's status = %q, want working", got)
	}
}

// wisp explain takes a pane's display id or qid, and shows the display id.
func TestExplainShowsTheDisplayID(t *testing.T) {
	b := newBefore16(t, "", true, nil)
	for _, arg := range []string{"77777777", b.paneQid, b.tmuxPane} {
		out, err := b.Wisp(b.Home, "explain", arg)
		if err != nil || !strings.HasPrefix(out, "pane 77777777 (") {
			t.Errorf("wisp explain %s = %v\n%s\nwant a line starting \"pane 77777777 (\"", arg, err, out)
		}
	}
}

// wisp status-line only reads: it prints wispd's queue (GET /v1/queue),
// never opening the store, and runs no check; wispd's status chore does.
// With wispd down it prints nothing, exits 0 and kicks launchd, once
// however often tmux redraws.
func TestTheStatusLineOnlyReads(t *testing.T) {
	s, pane := featPane(t)
	if out, err := s.Wisp(s.Home, "pane", "status", "needs_you", "--agent", "claude", "--pane", pane); err != nil {
		t.Fatalf("wisp pane status: %v\n%s", err, out)
	}
	forbid := []string{"WISP_FORBID_STORE=1"}
	q, err := client.New(s.Socket()).Queue(context.Background(), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	out, errOut, code := s.WispSplit("status-line", s.Home, forbid, "", "status-line")
	if code != 0 || out != q.Line || !strings.Contains(out, "feat") || errOut != "" {
		t.Errorf("status-line = %q, %q, exit %d; want the queue's line %q", out, errOut, code, q.Line)
	}

	s.StopWispd()
	s.WithoutDaemon()
	before := len(s.Launchctl.Calls())
	for range 3 {
		out, errOut, code := s.WispSplit("status-line", s.Home, forbid, "", "status-line")
		if code != 0 || out != "" || errOut != "" {
			t.Errorf("with wispd down: %q, %q, exit %d; want nothing, exit 0", out, errOut, code)
		}
	}
	s.Launchctl.WaitCalls(before + 1) // the kick doesn't wait for launchctl
	time.Sleep(100 * time.Millisecond)
	if n := s.Launchctl.Kicked(); n != 1 {
		t.Errorf("launchctl kickstart ran %d times, want once", n)
	}
}

// wisp jump goes to the pane waiting longest, as wispd's queue has it.
// With wispd down it says so and fails.
func TestJumpGoesToThePaneWaitingLongest(t *testing.T) {
	s, pane := featPane(t)
	s.Attach("keep")
	if out, err := s.Wisp(s.Home, "pane", "status", "needs_you", "--agent", "claude", "--pane", pane); err != nil {
		t.Fatalf("wisp pane status: %v\n%s", err, out)
	}
	if out, errOut, code := s.WispSplit("jump", s.Home, []string{"WISP_FORBID_STORE=1"}, "", "jump"); code != 0 {
		t.Fatalf("wisp jump: exit %d\n%s%s", code, out, errOut)
	}
	if got := s.Tmux("list-clients", "-F", "#{client_session}"); got != "feat" {
		t.Errorf("the client is in %q, want feat", got)
	}

	s.StopWispd()
	s.WithoutDaemon()
	_, errOut, code := s.WispSplit("jump", s.Home, nil, "", "jump")
	if code != 1 || !strings.Contains(errOut, "wisp: wispd isn't answering") {
		t.Errorf("wisp jump with wispd down: exit %d, %q; want 1 and wispd isn't answering", code, errOut)
	}
}
