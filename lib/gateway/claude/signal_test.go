package claude

import (
	"strings"
	"testing"
)

// Each event and input wisp acts on gives its signal; everything else
// gives Nothing.
func TestSignalOfEveryEvent(t *testing.T) {
	for _, c := range []struct {
		event, input string
		want         Signal
	}{
		{"UserPromptSubmit", `{}`, Prompted},
		{"PostToolUse", `{"tool_name":"Bash"}`, ToolRan},
		// PostToolUse fires only for a tool that succeeded.
		{"PostToolUseFailure", `{"tool_name":"Bash","error":"exit 1"}`, ToolRan},
		// Your Esc aborted it.
		{"PostToolUseFailure", `{"tool_name":"Bash","is_interrupt":true}`, Nothing},
		{"PreToolUse", `{"tool_name":"AskUserQuestion"}`, Asked},
		{"PreToolUse", `{"tool_name":"Bash"}`, Nothing},
		{"PermissionRequest", `{"tool_name":"Bash"}`, NeedsApproval},
		{"Notification", `{"notification_type":"permission_prompt"}`, NeedsApproval},
		{"Notification", `{"notification_type":"elicitation_dialog"}`, Asked},
		{"Notification", `{"notification_type":"elicitation_url_dialog"}`, Asked},
		{"Notification", `{"notification_type":"elicitation_response"}`, Answered},
		{"Notification", `{"notification_type":"elicitation_complete"}`, Answered},
		{"Notification", `{"notification_type":"idle_prompt"}`, Nothing},
		{"Notification", `{"notification_type":"auth_success"}`, Nothing},
		{"Stop", `{}`, Stopped},
		{"StopFailure", `{"error":"rate_limit"}`, StopFailed},
		{"StopFailure", `{}`, StopFailed},
		{"SessionStart", `{"source":"startup"}`, Started},
		{"SessionStart", `{"source":"resume"}`, Started},
		// Compaction happens mid-turn.
		{"SessionStart", `{"source":"compact"}`, Nothing},
		{"SessionEnd", `{}`, Ended},
		{"SubagentStop", `{}`, Nothing},
		{"CwdChanged", `{"new_cwd":"/w"}`, Nothing},
		{"NoSuchEvent", `{}`, Nothing},
	} {
		in, err := ParseInput(strings.NewReader(c.input))
		if err != nil {
			t.Fatal(err)
		}
		if got := SignalOf(c.event, in); got != c.want {
			t.Errorf("SignalOf(%s, %s) = %d, want %d", c.event, c.input, got, c.want)
		}
	}
}

// ErrorText is the text of StopFailure's error: a string as it is, an
// object's type, code or message, anything else as Go prints it.
func TestErrorTextOfEachShape(t *testing.T) {
	for _, c := range []struct {
		in   any
		want string
	}{
		{nil, ""},
		{"rate_limit", "rate_limit"},
		{map[string]any{"type": "rate_limit", "message": "slow down"}, "rate_limit"},
		{map[string]any{"code": "overloaded"}, "overloaded"},
		{map[string]any{"message": "slow down"}, "slow down"},
		{[]any{"a", "b"}, "a b"},
	} {
		if got := ErrorText(c.in); got != c.want {
			t.Errorf("ErrorText(%v) = %q, want %q", c.in, got, c.want)
		}
	}
}
