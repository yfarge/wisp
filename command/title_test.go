package command

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"strings"
	"testing"

	"wisp/lib/testkit"
)

// titleSandbox is a task whose pane holds an agent's conversation, C, with
// the given transcript.
func titleSandbox(t *testing.T, transcript string) (*sandbox, string) {
	t.Helper()
	s := newSandbox(t, testkit.AgentShell)
	s.Repo("backend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	pane := s.Pane("feat", "agent")
	s.Write("c.jsonl", transcript)
	s.claudeHook(pane, "SessionStart", `"source":"startup"`)
	return s, pane
}

// claudeHook runs wisp's Claude Code hook for event in the pane, for
// conversation C, and returns what it answers Claude Code.
func (s *sandbox) claudeHook(pane, event, more string) string {
	s.T.Helper()
	in := `{"session_id":"C","transcript_path":"` + s.Path("c.jsonl") + `","cwd":"` + s.Path("worktrees/feat/backend") + `",` + more + `}`
	s.StartWispd() // the hook hands its event to wispd
	cmd := exec.Command(s.Bin, "hook", "claude", event)
	cmd.Env = append(append([]string{}, s.Env...), "TMUX_PANE="+pane)
	cmd.Stdin = strings.NewReader(in)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		s.T.Fatalf("wisp hook claude %s: %v\n%s", event, err, errOut.String())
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

	out, err := s.AsAgentIn(pane, s.Home, nil, "title", "Notification layout")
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

	out, err := s.AsAgentIn(pane, s.Home, nil, "title", "Notification layout")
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

	if out, err := s.AsAgentIn(pane, s.Home, nil, "about", "feat", "Fix export timeouts · exploring"); err != nil {
		t.Fatalf("wisp about: %v\n%s", err, out)
	}
	changed := reminder(t, s.claudeHook(pane, "UserPromptSubmit", `"prompt":"go on"`))
	if !strings.Contains(changed, `"Fix export timeouts"`) || !strings.Contains(changed, "wisp title") {
		t.Errorf("the reminder after the goal changed: %q", changed)
	}

	if out, err := s.AsAgentIn(pane, s.Home, nil, "about", "feat", "Fix export timeouts · PR open"); err != nil {
		t.Fatalf("wisp about: %v\n%s", err, out)
	}
	if again := s.claudeHook(pane, "UserPromptSubmit", `"prompt":"go on"`); again != "" {
		t.Errorf("reminded after only the state changed: %s", again)
	}
}

// paneEnv is what tmux puts in the environment of a process in pane:
// $TMUX, naming the sandbox's server, and $TMUX_PANE.
func (s *sandbox) paneEnv(pane string) []string {
	s.T.Helper()
	return []string{"TMUX=" + s.Tmux("display-message", "-p", "#{socket_path}") + ",1,0", "TMUX_PANE=" + pane}
}

// asUserIn runs wisp as you would in the pane, with its $TMUX and
// $TMUX_PANE.
func (s *sandbox) asUserIn(pane string, args ...string) (string, error) {
	s.T.Helper()
	s.StartWispd()
	cmd := exec.Command(s.Bin, args...)
	cmd.Dir = s.Home
	cmd.Env = append(append(append([]string{}, s.Env...), testkit.ForbidStoreFor(args)...), s.paneEnv(pane)...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// You name your conversation as an agent does, from the pane Claude runs in.
func TestTitleNamesYourConversation(t *testing.T) {
	s, pane := titleSandbox(t, `{"type":"ai-title","aiTitle":"Wayfinder map"}`+"\n")
	out, err := s.asUserIn(pane, "title", "Notification layout")
	if err != nil || !strings.Contains(out, "next message") {
		t.Fatalf("wisp title as the user: %v\n%s", err, out)
	}
	if got := sessionTitle(t, s.claudeHook(pane, "UserPromptSubmit", `"prompt":"go on"`)); got != "Notification layout" {
		t.Errorf("the next message's hook set %q", got)
	}
}

// Outside a pane with an open agent there is no conversation to name.
func TestTitleOutsideAnAgentsPane(t *testing.T) {
	s, _ := titleSandbox(t, "")
	want := "wisp title names the conversation of an agent in a wisp task's pane; this isn't one"
	if out, err := s.Wisp(s.Home, "title", "Mine"); err == nil || !strings.Contains(out, want) {
		t.Errorf("you, outside a pane: %v\n%s", err, out)
	}
	if out, err := s.asAgent(s.Home, "title", "Mine"); err == nil || !strings.Contains(out, want) {
		t.Errorf("an agent outside a task's pane: %v\n%s", err, out)
	}
	other := s.Tmux("split-window", "-d", "-P", "-F", "#{pane_id}", "-t", s.Pane("feat", "backend:terminal"))
	if out, err := s.asUserIn(other, "title", "Mine"); err == nil || !strings.Contains(out, want) {
		t.Errorf("you, in a pane with no agent: %v\n%s", err, out)
	}
}

// A pane whose open agent has no conversation yet has none to name, and
// wisp title says that, not that the pane has no agent.
func TestTitleBeforeTheAgentsFirstConversation(t *testing.T) {
	s, pane := inAgentPane(t)
	s.StartWispd()
	s.wrapped(pane, "true") // wisp agent starts the pane's agent; Claude hasn't started a conversation
	if s.agentColumn(pane, "id") == "" {
		t.Fatal("wisp agent started no agent in the pane")
	}
	want := "wisp title names the conversation of this pane's agent, which has none yet"
	if out, err := s.asUserIn(pane, "title", "Mine"); err == nil || !strings.Contains(out, want) {
		t.Errorf("wisp title before the agent's first conversation: %v\n%s", err, out)
	}
}
