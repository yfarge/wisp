package command

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

// titleSandbox is a task whose pane holds an agent's conversation, C, with
// the given transcript.
func titleSandbox(t *testing.T, transcript string) (*sandbox, string) {
	t.Helper()
	s := newSandbox(t, agentShell)
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	pane := s.pane("feat", "agent")
	s.write("c.jsonl", transcript)
	s.claudeHook(pane, "SessionStart", `"source":"startup"`)
	return s, pane
}

// claudeHook runs wisp's Claude Code hook for event in the pane, for
// conversation C, and returns what it answers Claude Code.
func (s *sandbox) claudeHook(pane, event, more string) string {
	s.t.Helper()
	in := `{"session_id":"C","transcript_path":"` + s.path("c.jsonl") + `","cwd":"` + s.path("worktrees/feat/backend") + `",` + more + `}`
	cmd := exec.Command(s.bin, "hook", "claude", event)
	cmd.Env = append(append([]string{}, s.env...), "TMUX_PANE="+pane)
	cmd.Stdin = strings.NewReader(in)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		s.t.Fatalf("wisp hook claude %s: %v\n%s", event, err, errOut.String())
	}
	return strings.TrimSpace(out.String())
}

// sessionTitle is the title a hook's answer sets, "" for none.
func sessionTitle(t *testing.T, answer string) string {
	t.Helper()
	if answer == "" {
		return ""
	}
	var a struct {
		Specific struct {
			Event string `json:"hookEventName"`
			Title string `json:"sessionTitle"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(answer), &a); err != nil || a.Specific.Event != "UserPromptSubmit" {
		t.Fatalf("the hook answered %q", answer)
	}
	return a.Specific.Title
}

// Claude Code lets a hook name a conversation only as a prompt arrives, so
// an agent's name goes out with the user's next message, once.
func TestAnAgentNamesItsConversationOnTheUsersNextMessage(t *testing.T) {
	s, pane := titleSandbox(t, `{"type":"ai-title","aiTitle":"Wayfinder map"}`+"\n")

	out, err := s.asAgentIn(pane, s.home, nil, "title", "Notification layout")
	if err != nil || !strings.Contains(out, "next message") {
		t.Fatalf("wisp title: %v\n%s", err, out)
	}
	if got := sessionTitle(t, s.claudeHook(pane, "UserPromptSubmit", `"prompt":"go on"`)); got != "Notification layout" {
		t.Errorf("the next message's hook set %q", got)
	}
	if got := s.conversationColumn(pane, "name"); got != "Notification layout" {
		t.Errorf("the picker shows %q", got)
	}
	if again := s.claudeHook(pane, "UserPromptSubmit", `"prompt":"and again"`); again != "" {
		t.Errorf("the name went out twice: %s", again)
	}
}

// The agent keeps its conversation's name current, so its name replaces any
// earlier one, a /rename's included.
func TestAnAgentsNameReplacesARename(t *testing.T) {
	s, pane := titleSandbox(t, `{"type":"custom-title","customTitle":"fix-redis-flag-server-setup"}`+"\n")
	s.claudeHook(pane, "UserPromptSubmit", `"prompt":"go on"`) // the first message's reminder

	out, err := s.asAgentIn(pane, s.home, nil, "title", "Notification layout")
	if err != nil || !strings.Contains(out, "next message") {
		t.Fatalf("wisp title: %v\n%s", err, out)
	}
	if got := sessionTitle(t, s.claudeHook(pane, "UserPromptSubmit", `"prompt":"go on"`)); got != "Notification layout" {
		t.Errorf("the next message's hook set %q", got)
	}
}

// reminder is the context a hook's answer adds for the agent, "" for none.
func reminder(t *testing.T, answer string) string {
	t.Helper()
	if answer == "" {
		return ""
	}
	var a struct {
		Specific struct {
			Event   string `json:"hookEventName"`
			Context string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(answer), &a); err != nil || a.Specific.Event != "UserPromptSubmit" {
		t.Fatalf("the hook answered %q", answer)
	}
	return a.Specific.Context
}

// Agents forget to rename, so wisp reminds one with the user's message: the
// first it sees in a conversation, and the first after the task's goal
// changes. A change of state alone doesn't need a new name.
func TestWispRemindsTheAgentToNameItsConversation(t *testing.T) {
	s, pane := titleSandbox(t, `{"type":"ai-title","aiTitle":"Wayfinder map"}`+"\n")

	first := reminder(t, s.claudeHook(pane, "UserPromptSubmit", `"prompt":"go on"`))
	if !strings.Contains(first, `"Wayfinder map"`) || !strings.Contains(first, "wisp title") {
		t.Errorf("the first message's reminder: %q", first)
	}
	if again := s.claudeHook(pane, "UserPromptSubmit", `"prompt":"and again"`); again != "" {
		t.Errorf("reminded twice: %s", again)
	}

	if out, err := s.asAgentIn(pane, s.home, nil, "about", "feat", "Fix export timeouts · exploring"); err != nil {
		t.Fatalf("wisp about: %v\n%s", err, out)
	}
	changed := reminder(t, s.claudeHook(pane, "UserPromptSubmit", `"prompt":"go on"`))
	if !strings.Contains(changed, `"Fix export timeouts"`) || !strings.Contains(changed, "wisp title") {
		t.Errorf("the reminder after the goal changed: %q", changed)
	}

	if out, err := s.asAgentIn(pane, s.home, nil, "about", "feat", "Fix export timeouts · PR open"); err != nil {
		t.Fatalf("wisp about: %v\n%s", err, out)
	}
	if again := s.claudeHook(pane, "UserPromptSubmit", `"prompt":"go on"`); again != "" {
		t.Errorf("reminded after only the state changed: %s", again)
	}
}

// wisp title is an agent's: the user names a conversation with /rename.
func TestOnlyAnAgentInATaskNamesItsConversation(t *testing.T) {
	s, pane := titleSandbox(t, "")
	_ = pane
	if out, err := s.wisp(s.home, "title", "Mine"); err == nil || !strings.Contains(out, "/rename") {
		t.Errorf("the user ran wisp title: %v\n%s", err, out)
	}
	if out, err := s.asAgent(s.home, "title", "Mine"); err == nil {
		t.Errorf("an agent outside a task's pane ran wisp title: %s", out)
	}
}
