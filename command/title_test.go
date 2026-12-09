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
	s := newSandbox(t, "")
	s.repo("backend")
	if out, err := s.wisp(s.path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	pane := s.pane("feat", "backend:terminal")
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

	out, err := s.asAgent(pane, s.home, "title", "Notification layout")
	if err != nil || !strings.Contains(out, "next message") {
		t.Fatalf("wisp title: %v\n%s", err, out)
	}
	if got := sessionTitle(t, s.claudeHook(pane, "UserPromptSubmit", `"prompt":"go on"`)); got != "Notification layout" {
		t.Errorf("the next message's hook set %q", got)
	}
	if got := s.paneColumn(pane, "title"); got != "Notification layout" {
		t.Errorf("the picker shows %q", got)
	}
	if again := s.claudeHook(pane, "UserPromptSubmit", `"prompt":"and again"`); again != "" {
		t.Errorf("the name went out twice: %s", again)
	}
}

// A name the user gives with /rename stays: wisp tells it from its own by
// the last name it set.
func TestTheUsersRenameWinsOverTheAgentsName(t *testing.T) {
	s, pane := titleSandbox(t, "")
	if out, err := s.asAgent(pane, s.home, "title", "Notification layout"); err != nil {
		t.Fatalf("wisp title: %v\n%s", err, out)
	}
	s.claudeHook(pane, "UserPromptSubmit", `"prompt":"go on"`)
	// Claude Code records the hook's name, as it records /rename's.
	s.write("c.jsonl", `{"type":"custom-title","customTitle":"Notification layout"}`+"\n")

	// wisp's own name may be changed.
	if out, err := s.asAgent(pane, s.home, "title", "Title hook"); err != nil || !strings.Contains(out, "next message") {
		t.Fatalf("renaming wisp's name: %v\n%s", err, out)
	}
	// The user renames before their next message: theirs stays.
	s.write("c.jsonl", `{"type":"custom-title","customTitle":"Notification layout"}`+"\n"+
		`{"type":"custom-title","customTitle":"Mine"}`+"\n")
	if answer := s.claudeHook(pane, "UserPromptSubmit", `"prompt":"go on"`); answer != "" {
		t.Errorf("the hook renamed the user's conversation: %s", answer)
	}
	out, err := s.asAgent(pane, s.home, "title", "Another")
	if err != nil || !strings.Contains(out, `"Mine"`) {
		t.Errorf("an agent naming a conversation the user named: %v\n%s", err, out)
	}
	if answer := s.claudeHook(pane, "UserPromptSubmit", `"prompt":"go on"`); answer != "" {
		t.Errorf("the hook renamed the user's conversation: %s", answer)
	}
}

// wisp title is an agent's: the user names a conversation with /rename.
func TestOnlyAnAgentInATaskNamesItsConversation(t *testing.T) {
	s, pane := titleSandbox(t, "")
	_ = pane
	if out, err := s.wisp(s.home, "title", "Mine"); err == nil || !strings.Contains(out, "/rename") {
		t.Errorf("the user ran wisp title: %v\n%s", err, out)
	}
	if out, err := s.asAgent("", s.home, "title", "Mine"); err == nil {
		t.Errorf("an agent outside a task's pane ran wisp title: %s", out)
	}
}
