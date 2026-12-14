package command

import (
	"context"
	"crypto/rand"
	"errors"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wisp/lib/client"
	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/domain-agent/agent"
	agentcaller "wisp/lib/domain-agent/caller"
	"wisp/lib/domain-agent/conversation"
	"wisp/lib/domain-orchestration/migrate"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-status/notify"
	statusreport "wisp/lib/domain-status/report"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/claude"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/wire"
)

// paneStatus is a wisp pane's status, read with wisp info's sibling: the
// database. It's the status of the pane's open agent.
func (s *sandbox) paneStatus(tmuxPane string) string {
	s.t.Helper()
	out, err := s.try(s.home, "sqlite3", s.path("state/wisp/wisp.db"), "SELECT COALESCE((SELECT s.status FROM status s "+
		"JOIN agent a ON a.id = s.agent_id JOIN pane p ON p.id = a.pane_id "+
		"WHERE a.ended_at IS NULL AND p.tmux_pane = '"+tmuxPane+"'), '')")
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

// statusLine runs the sandbox wispd's status chore once, now, with the
// fake claude if there is one, then wisp status-line, which only reads
// what it left; it returns what the status line printed.
func (s *sandbox) statusLine() string {
	s.t.Helper()
	s.chore("status")
	out, err := s.wisp(s.home, "status-line")
	if err != nil {
		s.t.Fatalf("wisp status-line: %v\n%s", err, out)
	}
	return out
}

// chore runs one of the sandbox wispd's chores once, now, through its
// test route (POST /v1/test/chores/{name}): its timers are off
// (WISP_TEST_CHORES=manual, F5).
func (s *sandbox) chore(name string) {
	s.t.Helper()
	s.startWispd()
	if err := client.New(s.socket()).Do(context.Background(), 30*time.Second, http.MethodPost, "/v1/test/chores/"+name, nil, nil); err != nil {
		s.t.Fatalf("POST /v1/test/chores/%s: %v", name, err)
	}
}

// checkSees runs the 5-second check once with a fake claude reporting
// agentJSON's fields for an agent in a pane whose status is working, and
// returns the pane.
func checkSees(t *testing.T, agentJSON string) (*sandbox, string) {
	s, pane := agentInPane(t, agentJSON)
	if out, err := s.wisp(s.home, "pane", "status", "working", "--agent", "claude", "--pane", pane); err != nil {
		t.Fatalf("wisp pane status: %v\n%s", err, out)
	}
	s.run(s.home, "sqlite3", s.path("state/wisp/wisp.db"), "UPDATE status SET since = '2026-01-01T00:00:00Z'")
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
	s.waitFor("a notification", func() bool { return strings.Contains(strings.Join(s.notes(), "\n"), "needs you") })
}

// notes delivers the notes due now (POST /v1/test/chores/notify: the
// consumers, the notify chore, the consumers again) and gives the sandbox
// wispd's notifier log, one line per notification.
func (s *sandbox) notes() []string {
	s.t.Helper()
	s.chore("notify")
	b, _ := os.ReadFile(s.path("notes.log"))
	if len(b) == 0 {
		return nil
	}
	return strings.Split(strings.TrimRight(string(b), "\n"), "\n")
}

// featPane adds the task feat, with no client attached, and returns its
// terminal pane.
func featPane(t *testing.T) (*sandbox, string) {
	s := newSandbox(t, "")
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	return s, s.pane("feat", "backend:terminal")
}

func TestAStatusNotifiesOnceAfterTwoSeconds(t *testing.T) {
	s, pane := featPane(t)
	if out, err := s.wisp(s.home, "pane", "status", "needs_you", "--agent", "claude", "--pane", pane); err != nil {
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
	s.noClaude()
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	s.waitFor("the failed setup's notification", func() bool { return len(s.notes()) > 0 })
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
	s.attach("keep")
	if out, err := s.wisp(s.home, "pane", "status", "needs_you", "--agent", "claude", "--pane", pane); err != nil {
		t.Fatalf("wisp pane status: %v\n%s", err, out)
	}
	set := time.Now()
	client := s.tmux("list-clients", "-F", "#{client_name}")
	s.tmux("switch-client", "-c", client, "-t", "=feat")
	if out, err := s.wisp(s.home, "pane", "seen", pane); err != nil {
		t.Fatalf("wisp pane seen: %v\n%s", err, out)
	}
	s.tmux("switch-client", "-c", client, "-t", "=keep")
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
	s.t.Helper()
	s.startWispd() // the hook hands its event to wispd
	cmd := exec.Command(s.bin, "hook", "claude", "Stop")
	cmd.Env = append(append([]string{}, s.env...), "TMUX_PANE="+pane)
	cmd.Stdin = strings.NewReader(`{"session_id":"C","cwd":"` + s.path("worktrees/feat/backend") + `"}`)
	if out, err := cmd.CombinedOutput(); err != nil {
		s.t.Fatalf("wisp hook claude Stop: %v\n%s", err, out)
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
	s.attach("keep")
	client := s.tmux("list-clients", "-F", "#{client_name}")
	s.tmux("switch-client", "-c", client, "-t", "=feat")
	s.tmux("select-window", "-t", "=feat:backend:terminal")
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

// The 5-second check learns of a conversation it hasn't seen (an agent
// started before install-hooks, after /clear): the old one's title goes.
func TestTheCheckLearningAnotherConversationForgetsTheOldTitle(t *testing.T) {
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	w := &task.Worktree{Name: "feat", Repo: "r", RepoName: "backend", Path: t.TempDir()}
	if err := migrate.SaveOldLayout(st)(w); err != nil {
		t.Fatal(err)
	}
	if err := pane.Register(st, pane.Pane{ID: pane.ID(fakePane(1)), SessionID: w.TaskID.Qid()}); err != nil {
		t.Fatal(err)
	}
	if _, err := agent.Start(st, pane.ID(fakePane(1)), w.TaskID.Qid(), "claude", agent.SourceStartup, "A"); err != nil {
		t.Fatal(err)
	}
	if err := conversation.New(st, pane.ID(fakePane(1)), agent.Info{SessionID: "A", TranscriptPath: "/a.jsonl", Title: "Fix webhooks"}); err != nil {
		t.Fatal(err)
	}

	noProc := func(int) ([]string, string) { return nil, "" }
	statusreport.LearnAgent(st, pane.ID(fakePane(1)), w.TaskID.Qid(), claude.Agent{SessionID: "B", Cwd: w.Path}, t.TempDir(), time.Now(), noProc, nil)
	if got, _ := agent.Get(st, pane.ID(fakePane(1))); got != (agent.Info{SessionID: "B"}) {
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

	s.startWispd()
	hook := exec.Command(s.bin, "hook", "claude", "SessionStart")
	hook.Env = append(append([]string{}, s.env...), "TMUX_PANE="+pane)
	hook.Stdin = strings.NewReader(in)
	if out, err := hook.CombinedOutput(); err != nil {
		t.Fatalf("wisp hook: %v\n%s", err, out)
	}
	// wispd reads the transcript once it has answered the hook.
	s.waitFor("the conversation's title", func() bool { return s.conversationColumn(pane, "name") != "" })
	if out := s.conversationColumn(pane, "name"); out != "Older work" {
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

// inPane runs wisp as a program in the pane would, with its $TMUX and
// $TMUX_PANE.
func (s *sandbox) inPane(pane string, args ...string) {
	s.t.Helper()
	s.startWispd()
	cmd := exec.Command(s.bin, args...)
	cmd.Env = append(append([]string{}, s.env...), s.paneEnv(pane)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		s.t.Fatalf("wisp %v: %v\n%s", args, err, out)
	}
}

// agentColumn reads a column of the pane's open agent in the database.
func (s *sandbox) agentColumn(tmuxPane, column string) string {
	s.t.Helper()
	return s.run(s.home, "sqlite3", s.path("state/wisp/wisp.db"), "SELECT COALESCE(a."+column+", '') FROM agent a "+
		"JOIN pane p ON p.id = a.pane_id WHERE a.ended_at IS NULL AND p.tmux_pane = '"+tmuxPane+"'")
}

// conversationColumn reads a column of the conversation the pane's open
// agent is in.
func (s *sandbox) conversationColumn(tmuxPane, column string) string {
	s.t.Helper()
	return s.run(s.home, "sqlite3", s.path("state/wisp/wisp.db"), "SELECT COALESCE(c."+column+", '') FROM conversation c "+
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
	db := s.path("state/wisp/wisp.db")
	if got := s.run(s.home, "sqlite3", db, "SELECT COALESCE(ended_at, '') FROM agent WHERE id = '"+first+"'"); got == "" {
		t.Errorf("the first agent didn't end")
	}
	// The new agent's history starts with it.
	out, err := s.wisp(s.home, "explain", pane)
	if n := strings.Count(out, " → "); err != nil || n != 1 {
		t.Errorf("wisp explain after a fresh start = %v\n%s\nwant only the new agent's one change", err, out)
	}
}

// A status is held by the pane's agent. A report naming no harness in a
// pane with no agent starts one; clearing a pane with no agent clears
// nothing and starts none.
func TestAReportInAPaneWithNoAgentStartsOne(t *testing.T) {
	s := newSandbox(t, "")
	s.noClaude()
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	pane := s.pane("feat", "backend:terminal")
	if out, err := s.wisp(s.home, "pane", "status", "none", "--pane", pane); err != nil {
		t.Fatalf("wisp pane status none: %v\n%s", err, out)
	}
	if got := s.agentColumn(pane, "id"); got != "" {
		t.Errorf("clearing the status started agent %s", got)
	}
	if out, err := s.wisp(s.home, "pane", "status", "working", "--pane", pane); err != nil {
		t.Fatalf("wisp pane status working: %v\n%s", err, out)
	}
	if s.agentColumn(pane, "id") == "" || s.paneStatus(pane) != "working" {
		t.Errorf("after a report, agent %q with status %q; want an agent working", s.agentColumn(pane, "id"), s.paneStatus(pane))
	}
}

// openAgents counts a pane's open agents.
func (s *sandbox) openAgents(paneID string) string {
	s.t.Helper()
	return s.run(s.home, "sqlite3", s.path("state/wisp/wisp.db"),
		"SELECT COUNT(*) FROM agent WHERE ended_at IS NULL AND pane_id = '"+paneID+"'")
}

// agentRow reads columns of an agent by its id.
func (s *sandbox) agentRow(id, columns string) string {
	s.t.Helper()
	return s.run(s.home, "sqlite3", s.path("state/wisp/wisp.db"), "SELECT "+columns+" FROM agent WHERE id = '"+id+"'")
}

// Quitting Claude ends its agent, keeping its resume record; /clear's
// SessionEnd doesn't, since the same agent goes on.
func TestSessionEndEndsTheAgentButClearDoesNot(t *testing.T) {
	s, pane := titleSandbox(t, "")
	id := s.agentColumn(pane, "id")
	wsPane := s.agentColumn(pane, "pane_id")
	s.sql(`UPDATE agent SET resume_command = '["claude","--resume","C"]' WHERE id = ?`, id)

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

	q := s.tmux("split-window", "-d", "-P", "-F", "#{pane_id}", "-t", p)
	s.claudeHook(q, "SessionStart", `"source":"resume"`)

	if got := s.agentColumn(q, "id"); got != id {
		t.Fatalf("after resuming in another pane, its agent = %q, want %s", got, id)
	}
	qID := s.tmux("display-message", "-p", "-t", q, "#{@ws_pane}")
	if got := s.agentRow(id, "pane_id || ' ' || started_at || ' ' || (ended_at IS NULL)"); got != qID+" "+started+" 1" {
		t.Errorf("the agent: %q, want open in %s since %s", got, qID, started)
	}
	// Its history in p goes along: wisp explain shows it in q.
	pID := s.tmux("display-message", "-p", "-t", p, "#{@ws_pane}")
	db := s.path("state/wisp/wisp.db")
	if got := s.run(s.home, "sqlite3", db, "SELECT COUNT(*) > 0 FROM status_history WHERE agent_id = '"+id+"' AND pane_id = '"+pID+"'"); got != "1" {
		t.Errorf("the agent's history has no rows from the pane it left")
	}
	out, err := s.wisp(s.home, "explain", q)
	if err != nil || !strings.Contains(out, "hook   idle → working") {
		t.Errorf("wisp explain %s = %v\n%s\nwant the history from the pane it left", q, err, out)
	}
}

// The 5-second check finds a Claude that exited without SessionEnd and
// ends its agent. A pane that's gone, as when tmux dies, ends its agent
// too.
func TestTheCheckEndsTheAgentOfAClaudeThatExited(t *testing.T) {
	s := newSandbox(t, "")
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	pane := s.pane("feat", "backend:terminal")
	if out, err := s.wisp(s.home, "pane", "status", "working", "--agent", "claude", "--pane", pane); err != nil {
		t.Fatalf("wisp pane status: %v\n%s", err, out)
	}
	id := s.agentColumn(pane, "id")
	s.sql("UPDATE agent SET started_at = '2025-01-01T00:00:00.000000000Z' WHERE id = ?", id)
	// An agent started after the status the check reads isn't the one
	// that exited.
	later := s.tmux("split-window", "-d", "-P", "-F", "#{pane_id}", "-t", pane)
	if out, err := s.wisp(s.home, "pane", "status", "working", "--agent", "claude", "--pane", later); err != nil {
		t.Fatalf("wisp pane status: %v\n%s", err, out)
	}
	laterID := s.agentColumn(later, "id")
	taskID := "(SELECT id FROM task WHERE name = 'feat')"
	session := "(SELECT id FROM session WHERE tmux_name = 'feat')"
	gonePane, goneAgent := fakePane(2), fakeAgent(1)
	s.sql("INSERT INTO pane (id, display_id, session_id, tmux_pane, window, created_at) VALUES (?, ?, "+session+", '%999', '@0', '2026-01-01T00:00:00.000000000Z')", gonePane, displayOf(gonePane))
	s.sql("INSERT INTO agent (id, display_id, task_id, pane_id, harness, started_at) VALUES (?, ?, "+taskID+", ?, 'claude', '2026-01-01T00:00:00.000000000Z')", goneAgent, displayOf(goneAgent), gonePane)
	s.sql("INSERT INTO status (agent_id, status, since) VALUES (?, 'working', '2026-01-01T00:00:00Z')", goneAgent)
	s.run(s.home, "sqlite3", s.path("state/wisp/wisp.db"), "UPDATE status SET since = '2026-01-01T00:00:00Z'")
	s.write("bin/claude", "#!/bin/sh\necho '[]'\n") // no Claude runs

	s.statusLine()
	if got := s.agentRow(id, "ended_at IS NOT NULL"); got != "1" {
		t.Errorf("the exited Claude's agent ended: %s, want 1", got)
	}
	wsPane := s.tmux("display-message", "-p", "-t", pane, "#{@ws_pane}")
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
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	pane := s.pane("feat", "backend:terminal")
	if out, err := s.wisp(s.home, "pane", "status", "working", "--agent", "omp", "--pane", pane); err != nil {
		t.Fatalf("wisp pane status: %v\n%s", err, out)
	}
	id := s.agentColumn(pane, "id")
	if id == "" || s.agentColumn(pane, "harness") != "omp" {
		t.Fatalf("the pane's agent = %q (%s), want an omp agent", id, s.agentColumn(pane, "harness"))
	}
	if out, err := s.wisp(s.home, "pane", "status", "idle", "--agent", "omp", "--pane", pane); err != nil {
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
	if out, err := s.wisp(s.home, "pane", "status", "idle", "--agent", "claude", "--pane", pane); err != nil {
		t.Fatalf("wisp pane status: %v\n%s", err, out)
	}
	s.sql(`INSERT INTO conversation (agent_id, session_id, started_at) SELECT a.id, 's1', ? FROM agent a
		JOIN pane p ON p.id = a.pane_id WHERE a.ended_at IS NULL AND p.tmux_pane = ?`, sqlite.Now(), pane)
	s.inPane(pane, "pane", "set-resume", "--", "claude", "--resume", "s1")
	s.inPane(pane, "pane", "set-resume", "--clear")

	s.statusLine()
	if got := s.agentColumn(pane, "resume_command"); got != "" {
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
	session := "(SELECT id FROM session WHERE tmux_name = 'feat')"
	oldPane, gonePane := fakePane(3), fakePane(2)
	s.sql("INSERT INTO pane (id, display_id, session_id, tmux_pane, window, created_at) VALUES (?, ?, "+session+", ?, '@0', '2026-01-01T00:00:00.000000000Z')", oldPane, displayOf(oldPane), pane)
	s.sql("INSERT INTO pane (id, display_id, session_id, tmux_pane, window, created_at) VALUES (?, ?, "+session+", '%999', '@0', '2026-01-01T00:00:00.000000000Z')", gonePane, displayOf(gonePane))

	s.statusLine()
	db := s.path("state/wisp/wisp.db")
	if got := s.run(s.home, "sqlite3", db, "SELECT id FROM pane WHERE tmux_pane = '"+pane+"'"); got == oldPane || strings.Contains(got, "\n") {
		t.Errorf("rows at %s: %q, want only the live pane's", pane, got)
	}
	if got := s.run(s.home, "sqlite3", db, "SELECT COALESCE(tmux_pane, '') FROM pane WHERE id = '"+gonePane+"'"); got != "" {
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
	s.noClaude()
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	p := s.pane("feat", "backend:terminal")
	s.write("c.jsonl", "")
	s.claudeHook(p, "SessionStart", `"source":"startup"`)
	id := s.agentColumn(p, "id")
	if id == "" {
		t.Fatal("no agent after SessionStart")
	}
	q := s.tmux("split-window", "-d", "-P", "-F", "#{pane_id}", "-t", p)
	s.tmux("kill-pane", "-t", p)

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
	if out, err := s.wisp(s.home, "pane", "status", "working", "--agent", "claude", "--pane", pane); err != nil {
		t.Fatalf("wisp pane status: %v\n%s", err, out)
	}
	id := s.agentColumn(pane, "id")
	s.sql(`INSERT INTO conversation (agent_id, session_id, started_at) VALUES (?, 'S', ?)`, id, sqlite.Now())
	if out, err := s.wisp(s.home, "pane", "status", "none", "--pane", pane); err != nil {
		t.Fatalf("wisp pane status none: %v\n%s", err, out)
	}
	s.sql(`UPDATE agent SET ended_at = ? WHERE id = ?`, sqlite.Now(), id)

	s.statusLine()
	if got := s.agentColumn(pane, "id"); got != id {
		t.Errorf("after the check, the pane's agent = %q, want %s reopened", got, id)
	}
}

// lastActivity reads each worktree's last_activity_at, by qualified name;
// "" when none.
func lastActivity(t *testing.T, st *sqlite.Store) map[string]string {
	t.Helper()
	all, err := task.List(st)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, w := range all {
		out[w.Qualified()] = ""
		if !w.LastActivity.IsZero() {
			out[w.Qualified()] = sqlite.Stamp(w.LastActivity)
		}
	}
	return out
}

// touchTask records activity in a task's worktrees, in one transaction
// (report.TouchTask), as wispd does for a hook or a pane seen.
func touchTask(st *sqlite.Store, taskID task.ID, at time.Time) error {
	tx, err := st.DB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	if err := statusreport.TouchTask(tx, taskID, at); err != nil {
		return err
	}
	return tx.Commit()
}

func TestTouchTaskTouchesOnlyItsMembers(t *testing.T) {
	st := openTestStore(t)
	a := addTaskWorktree(t, st, "backend", "ENG-1")
	b := &task.Worktree{Name: "ENG-1", Repo: "github.com/acme/frontend", RepoName: "frontend", Path: filepath.Join(a.Folder, "frontend")}
	if err := recordAdd(st, b, a.Folder, actor.Actor{Kind: actor.User}, ""); err != nil {
		t.Fatal(err)
	}
	addTaskWorktree(t, st, "backend", "ENG-2")
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

	if err := touchTask(st, a.TaskID, at); err != nil {
		t.Fatal(err)
	}
	if err := touchTask(st, a.TaskID, at.Add(-time.Hour)); err != nil { // an older report changes nothing
		t.Fatal(err)
	}
	want := map[string]string{"backend/ENG-1": sqlite.Stamp(at), "frontend/ENG-1": sqlite.Stamp(at), "backend/ENG-2": ""}
	if got := lastActivity(t, st); !maps.Equal(got, want) {
		t.Errorf("last activity = %v, want %v", got, want)
	}
}

// A pane's session id that names no task, as for a session wisp didn't
// make, touches nothing and isn't an error.
func TestTouchTaskWithNoMembersChangesNothing(t *testing.T) {
	st := openTestStore(t)
	w := addTaskWorktree(t, st, "backend", "ENG-1")
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	if err := touchTask(st, w.TaskID, at); err != nil {
		t.Fatal(err)
	}
	before := lastActivity(t, st)

	if err := touchTask(st, "no-such-session", at.Add(time.Hour)); err != nil {
		t.Errorf("touchTask of an unknown session = %v, want nil", err)
	}
	if after := lastActivity(t, st); !maps.Equal(after, before) {
		t.Errorf("last activity = %v, want it unchanged: %v", after, before)
	}
}

// A pane wisp registers for the first time is tagged with a new pane qid.
func TestRegisterPaneTagsANewPaneWithAPaneQid(t *testing.T) {
	s := newSandbox(t, "")
	s.noClaude()
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	fresh := s.tmux("split-window", "-d", "-P", "-F", "#{pane_id}", "-t", s.pane("feat", "backend:terminal"))
	if out, err := s.wisp(s.home, "pane", "register", fresh); err != nil {
		t.Fatalf("wisp pane register: %v\n%s", err, out)
	}
	tag := s.tmux("show-options", "-pqv", "-t", fresh, "@ws_pane")
	if _, err := qid.ParseOf[qid.Pane](tag); err != nil {
		t.Errorf("@ws_pane = %q: %v", tag, err)
	}
	if got := s.run(s.home, "sqlite3", s.path("state/wisp/wisp.db"), "SELECT display_id FROM pane WHERE id = '"+tag+"'"); got != qid.Qid(tag).DisplayID() {
		t.Errorf("the pane's display_id = %q, want %q", got, qid.Qid(tag).DisplayID())
	}
}

// agentStatus is the status of a before16 sandbox's agent: status and seen,
// "" when it has none.
func (b *before16) agentStatus() string {
	b.t.Helper()
	return b.read("SELECT status || '|' || seen FROM status WHERE agent_id = '" + b.agentQid + "'")
}

// A hook in a pane tagged before migration 16 reaches the pane's agent
// through the tags' display ids.
func TestHookInAPaneTaggedBefore16RecordsItsStatus(t *testing.T) {
	b := newBefore16(t, "", true, nil)
	if out, err := b.wisp(b.home, "pane", "status", "working", "--pane", b.tmuxPane); err != nil {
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
	b.attach("feat")
	if out, err := b.wisp(b.home, "pane", "seen", b.tmuxPane); err != nil {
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
		out, err := b.wisp(b.home, "explain", arg)
		if err != nil || !strings.HasPrefix(out, "pane 77777777 (") {
			t.Errorf("wisp explain %s = %v\n%s\nwant a line starting \"pane 77777777 (\"", arg, err, out)
		}
	}
}

// RunTmuxInit stops at the first step that fails, in order.
func TestTmuxInitStopsAtTheFirstFailingStep(t *testing.T) {
	isolatedState(t)
	bin := t.TempDir()
	log := filepath.Join(bin, "calls")
	script := "#!/bin/sh\necho \"$@\" >> " + log + "\nn=0\nwhile read _; do n=$((n+1)); done < " + log + "\n[ $n -ge 3 ] && { echo boom >&2; exit 1; }\nexit 0\n"
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	if err := RunTmuxInit(nil); err == nil {
		t.Fatal("RunTmuxInit with a tmux that fails on its third call: no error")
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(data), "\n"); n != 3 {
		t.Errorf("tmux was called %d times, want 3 (the steps after the failure must not run):\n%s", n, data)
	}
}

// A task with no recorded panes has nothing to explain.
func TestExplainATaskWithNoPanesIsNotFound(t *testing.T) {
	isolatedState(t)
	st, err := sqlite.Open(sqlite.DefaultPath())
	if err != nil {
		t.Fatal(err)
	}
	addTaskWorktree(t, st, "backend", "A")
	st.Close()
	codeErr(t, RunExplain([]string{"A"}), errs.NotFound, "no panes recorded for A")
}

// withStdin gives the test a stdin of text, as Claude Code gives a hook
// its event's JSON.
func withStdin(t *testing.T, text string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "stdin")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdin
	os.Stdin = f
	t.Cleanup(func() { os.Stdin = old; f.Close() })
}

// A status problem must not get in the agent's way: wisp hook fails only
// on its usage.
func TestHookOnlyFailsOnItsUsage(t *testing.T) {
	isolatedState(t)
	usageErr(t, RunHook(nil), "usage: wisp hook claude <event>")

	withStdin(t, "{}")
	if err := RunHook([]string{"claude", "Stop"}); err != nil {
		t.Errorf("RunHook with no $TMUX_PANE = %v, want nil", err)
	}

	// A file where the state folder should be: wisp.db can't be opened.
	notAFolder := filepath.Join(t.TempDir(), "state")
	if err := os.WriteFile(notAFolder, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_STATE_HOME", notAFolder)
	t.Setenv("TMUX_PANE", "%1")
	withStdin(t, "{}")
	if err := RunHook([]string{"claude", "Stop"}); err != nil {
		t.Errorf("RunHook with a state folder that can't be opened = %v, want nil", err)
	}
}

func TestPaneStatusOutsideAPaneIsNotFound(t *testing.T) {
	isolatedState(t)
	codeErr(t, RunPane([]string{"status", "working"}), errs.NotFound, "not in a tmux pane (no $TMUX_PANE); pass --pane")
	codeErr(t, RunPane([]string{"set-resume", "--", "claude"}), errs.NotFound, "not in a tmux pane (no $TMUX_PANE); run set-resume from the agent's pane")
}

// Claude's env file ends up with one export WISP_AGENT= line, after
// what it holds, and only of a token that works: wispd isn't asked while
// the file's token holds the pane's agent. A line whose token doesn't is
// removed first, and stays removed when wispd gives no token (a 409, or
// wispd down), so the parent check decides. An answer that isn't a token
// writes nothing. The file is 0600, whoever made it.
func TestWriteClaudeTokenKeepsOnlyATokenThatWorks(t *testing.T) {
	issue := func() string {
		tok, _, err := agentcaller.Issue(string(qid.NewOf[qid.Agent](time.Now())), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	tok, holding, dead := issue(), issue(), issue()
	conflict := &wire.Error{Code: string(errs.Conflict), Message: "agent x already holds a token"}
	for _, c := range []struct {
		name, before string
		missing      bool
		mode         os.FileMode
		answer       string
		answerErr    error
		asks         bool
		after        string
		fails        bool
	}{
		{name: "no file yet", missing: true, answer: tok, asks: true, after: "export WISP_AGENT=" + tok + "\n"},
		{name: "other lines", before: "export A=1\nexport B=2", answer: tok, asks: true, after: "export A=1\nexport B=2\nexport WISP_AGENT=" + tok + "\n"},
		{name: "a file Claude made 0644", before: "export A=1\n", mode: 0o644, answer: tok, asks: true, after: "export A=1\nexport WISP_AGENT=" + tok + "\n"},
		{name: "a token that holds", before: "export A=1\nexport WISP_AGENT=" + holding + "\n", asks: false, after: "export A=1\nexport WISP_AGENT=" + holding + "\n"},
		{name: "a dead token", before: "export A=1\nexport WISP_AGENT=" + dead + "\nexport B=2\n", answer: tok, asks: true, after: "export A=1\nexport B=2\nexport WISP_AGENT=" + tok + "\n"},
		{name: "a dead token after one that holds", before: "export WISP_AGENT=" + holding + "\nexport WISP_AGENT=" + dead + "\n", asks: false, after: "export WISP_AGENT=" + holding + "\n"},
		{name: "a dead token before one that holds", before: "export WISP_AGENT=" + dead + "\nexport A=1\nexport WISP_AGENT=" + holding + "\n", asks: false, after: "export A=1\nexport WISP_AGENT=" + holding + "\n"},
		{name: "a dead token and a 409", before: "export A=1\nexport WISP_AGENT=" + dead + "\n", answerErr: conflict, asks: true, after: "export A=1\n", fails: true},
		{name: "a dead token and wispd down", before: "export WISP_AGENT=" + dead + "\nexport A=1", answerErr: errors.New("dial unix wispd.sock: connect: no such file or directory"), asks: true, after: "export A=1", fails: true},
		{name: "wispd fails", before: "export A=1\n", answerErr: conflict, asks: true, after: "export A=1\n", fails: true},
		{name: "not a token", before: "", answer: "x; touch y", asks: true, after: "", fails: true},
	} {
		dir := t.TempDir()
		file := filepath.Join(dir, "claude-env.sh")
		if !c.missing {
			mode := c.mode
			if mode == 0 {
				mode = 0o600
			}
			if err := os.WriteFile(file, []byte(c.before), mode); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(file, mode); err != nil { // past the umask
				t.Fatal(err)
			}
		}
		asked := false
		err := writeClaudeToken(file, func(t string) bool { return t == holding }, func() (string, error) { asked = true; return c.answer, c.answerErr })
		if asked != c.asks || (err != nil) != c.fails {
			t.Errorf("%s: asked %v, err %v; want asked %v, fails %v", c.name, asked, err, c.asks, c.fails)
		}
		if err != nil && c.answer != "" && strings.Contains(err.Error(), c.answer) {
			t.Errorf("%s: the error %q holds wispd's answer", c.name, err)
		}
		got, rerr := os.ReadFile(file)
		if rerr != nil {
			t.Errorf("%s: %v", c.name, rerr)
		}
		if string(got) != c.after {
			t.Errorf("%s: Claude's env file is %q, want %q", c.name, got, c.after)
		}
		if fi, err := os.Stat(file); err == nil && strings.Contains(c.after, "WISP_AGENT") && fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: Claude's env file is %v, want 0600", c.name, fi.Mode().Perm())
		}
		if left, _ := os.ReadDir(dir); len(left) != 1 {
			t.Errorf("%s: the folder holds %d files, want only Claude's env file", c.name, len(left))
		}
	}
}

// tokenForClaude asks nothing for a Claude that holds a token already
// (WISP_AGENT: /own refuses a caller that sends one), or that has no env
// file. A wrapped Claude's env file still loses each line whose token
// doesn't hold, and keeps one that does: its own token, sourced by
// Claude's Bash, is then the one that works. It logs why Claude has no
// token, except a 409: the pane's agent holds one already, which a
// /clear with a new env file meets.
func TestTokenForClaudeAsksOnlyWithoutATokenAndLogsNoConflict(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	const own, dead = "wa1.its.own", "wa1.dead.token"
	holdsOwn := func(tok string) bool { return tok == own }
	for _, c := range []struct {
		name, hookToken, before, after string
	}{
		{"a Claude holding a token, with no line", own, "export A=1\n", "export A=1\n"},
		{"a Claude holding a token, with its own line", own, "export A=1\nexport WISP_AGENT=" + own + "\n", "export A=1\nexport WISP_AGENT=" + own + "\n"},
		{"a Claude holding a token, with a dead line", own, "export WISP_AGENT=" + dead + "\nexport A=1\n", "export A=1\n"},
		{"a Claude holding a token, with its own line and a dead one", own, "export WISP_AGENT=" + own + "\nexport WISP_AGENT=" + dead + "\n", "export WISP_AGENT=" + own + "\n"},
		{"a Claude holding a dead token", dead, "export WISP_AGENT=" + dead + "\nexport A=1\n", "export A=1\n"},
	} {
		file := filepath.Join(t.TempDir(), "claude-env.sh")
		if err := os.WriteFile(file, []byte(c.before), 0o600); err != nil {
			t.Fatal(err)
		}
		env := map[string]string{"CLAUDE_ENV_FILE": file, actor.EnvToken: c.hookToken}
		asked := false
		tokenForClaude(func(k string) string { return env[k] }, holdsOwn, func() (string, error) { asked = true; return "", nil })
		if asked {
			t.Errorf("%s: wispd was asked", c.name)
		}
		if b, _ := os.ReadFile(file); string(b) != c.after {
			t.Errorf("%s: Claude's env file is %q, want %q", c.name, b, c.after)
		}
	}
	asked := false
	tokenForClaude(func(string) string { return "" }, holdsOwn, func() (string, error) { asked = true; return "", nil })
	if asked {
		t.Error("no env file: wispd was asked")
	}

	file := filepath.Join(t.TempDir(), "claude-env.sh")
	never := func(string) bool { return false }
	env := map[string]string{"CLAUDE_ENV_FILE": file}
	tokenForClaude(func(k string) string { return env[k] }, never, func() (string, error) {
		return "", &wire.Error{Code: string(errs.Conflict), Message: "agent x already holds a token"}
	})
	if b, _ := os.ReadFile(hookLog()); strings.Contains(string(b), "giving Claude its wisp token") {
		t.Errorf("a 409 is logged:\n%s", b)
	}
	tokenForClaude(func(k string) string { return env[k] }, never, func() (string, error) {
		return "", &wire.Error{Code: string(errs.NotFound), Message: "the caller isn't an open agent's process"}
	})
	if b, _ := os.ReadFile(hookLog()); !strings.Contains(string(b), "giving Claude its wisp token: not_found: ") {
		t.Errorf("hook.log = %q, want why Claude has no token", b)
	}
}

// A symlinked env file is left alone: wisp doesn't read it, rewrite it,
// append to it or change its target's mode. hook.log says why, without
// the token.
func TestASymlinkedClaudeEnvFileIsLeftAlone(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	tok, _, err := agentcaller.Issue(string(qid.NewOf[qid.Agent](time.Now())), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	target, link := filepath.Join(dir, "elsewhere.sh"), filepath.Join(dir, "claude-env.sh")
	const was = "export A=1\nexport WISP_AGENT=wa1.dead.token\n"
	if err := os.WriteFile(target, []byte(was), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(target, 0o644); err != nil { // past the umask
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	unchanged := func(what string) {
		t.Helper()
		if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
			t.Errorf("%s: Claude's env file is %v (%v), want the symlink left", what, fi.Mode(), err)
		}
		if b, _ := os.ReadFile(target); string(b) != was {
			t.Errorf("%s: the link's target holds %q, want %q", what, b, was)
		}
		if fi, err := os.Stat(target); err != nil || fi.Mode().Perm() != 0o644 {
			t.Errorf("%s: the link's target is %v (%v), want 0644", what, fi.Mode().Perm(), err)
		}
	}

	env := map[string]string{"CLAUDE_ENV_FILE": link}
	asked := false
	tokenForClaude(func(k string) string { return env[k] }, func(string) bool { return false }, func() (string, error) { asked = true; return tok, nil })
	unchanged("SessionStart")
	if asked {
		t.Error("wispd was asked for a token for a symlinked env file")
	}
	if b, _ := os.ReadFile(hookLog()); !strings.Contains(string(b), "giving Claude its wisp token: ") || !strings.Contains(string(b), "symlink") || strings.Contains(string(b), tok) {
		t.Errorf("hook.log = %q, want why Claude has no token, without the token", b)
	}

	if err := appendLine(link, "export WISP_AGENT="+tok+"\n"); err == nil || strings.Contains(err.Error(), tok) {
		t.Errorf("appendLine to a symlink = %v, want an error without the token", err)
	}
	unchanged("appendLine")
}

// wisp status-line only reads: it prints wispd's queue (GET /v1/queue),
// never opening the store, and runs no check; wispd's status chore does.
// With wispd down it prints nothing, exits 0 and kicks launchd, once
// however often tmux redraws.
func TestTheStatusLineOnlyReads(t *testing.T) {
	s, pane := featPane(t)
	if out, err := s.wisp(s.home, "pane", "status", "needs_you", "--agent", "claude", "--pane", pane); err != nil {
		t.Fatalf("wisp pane status: %v\n%s", err, out)
	}
	forbid := []string{"WISP_FORBID_STORE=1"}
	q, err := client.New(s.socket()).Queue(context.Background(), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	out, errOut, code := s.wispSplit("status-line", s.home, forbid, "", "status-line")
	if code != 0 || out != q.Line || !strings.Contains(out, "feat") || errOut != "" {
		t.Errorf("status-line = %q, %q, exit %d; want the queue's line %q", out, errOut, code, q.Line)
	}

	s.stopWispd()
	s.withoutDaemon()
	before := len(s.launchctl.Calls())
	for range 3 {
		out, errOut, code := s.wispSplit("status-line", s.home, forbid, "", "status-line")
		if code != 0 || out != "" || errOut != "" {
			t.Errorf("with wispd down: %q, %q, exit %d; want nothing, exit 0", out, errOut, code)
		}
	}
	s.launchctl.WaitCalls(before + 1) // the kick doesn't wait for launchctl
	time.Sleep(100 * time.Millisecond)
	if n := s.launchctl.Kicked(); n != 1 {
		t.Errorf("launchctl kickstart ran %d times, want once", n)
	}
}

// wisp jump goes to the pane waiting longest, as wispd's queue has it.
// With wispd down it says so and fails.
func TestJumpGoesToThePaneWaitingLongest(t *testing.T) {
	s, pane := featPane(t)
	s.attach("keep")
	if out, err := s.wisp(s.home, "pane", "status", "needs_you", "--agent", "claude", "--pane", pane); err != nil {
		t.Fatalf("wisp pane status: %v\n%s", err, out)
	}
	if out, errOut, code := s.wispSplit("jump", s.home, []string{"WISP_FORBID_STORE=1"}, "", "jump"); code != 0 {
		t.Fatalf("wisp jump: exit %d\n%s%s", code, out, errOut)
	}
	if got := s.tmux("list-clients", "-F", "#{client_session}"); got != "feat" {
		t.Errorf("the client is in %q, want feat", got)
	}

	s.stopWispd()
	s.withoutDaemon()
	_, errOut, code := s.wispSplit("jump", s.home, nil, "", "jump")
	if code != 1 || !strings.Contains(errOut, "wisp: wispd isn't answering") {
		t.Errorf("wisp jump with wispd down: exit %d, %q; want 1 and wispd isn't answering", code, errOut)
	}
}
