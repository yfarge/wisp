package status

import (
	"strings"
	"testing"

	"wisp/lib/gateway/claude"
)

func TestMapHookEvents(t *testing.T) {
	cases := []struct {
		event string
		input string
		want  Action
	}{
		{"UserPromptSubmit", `{}`, Action{Kind: KindSet, Status: Working}},
		{"PostToolUse", `{"tool_name":"Bash"}`, Action{Kind: KindSet, Status: Working}},
		{"PreToolUse", `{"tool_name":"AskUserQuestion"}`, Action{Kind: KindSet, Status: NeedsYou, Reason: ReasonQuestion}},
		{"PreToolUse", `{"tool_name":"Bash"}`, Action{Kind: KindIgnore}},
		{"PermissionRequest", `{"tool_name":"Bash"}`, Action{Kind: KindSet, Status: NeedsYou, Reason: ReasonApproval}},
		{"Notification", `{"notification_type":"permission_prompt"}`, Action{Kind: KindSet, Status: NeedsYou, Reason: ReasonApproval}},
		{"Notification", `{"notification_type":"elicitation_dialog"}`, Action{Kind: KindSet, Status: NeedsYou, Reason: ReasonQuestion}},
		{"Notification", `{"notification_type":"elicitation_url_dialog"}`, Action{Kind: KindSet, Status: NeedsYou, Reason: ReasonQuestion}},
		// Sent once you've answered; the MCP tool runs on.
		{"Notification", `{"notification_type":"elicitation_response"}`, Action{Kind: KindSet, Status: Working}},
		{"Notification", `{"notification_type":"elicitation_complete"}`, Action{Kind: KindSet, Status: Working}},
		// A tool you approved that failed: PostToolUse fires only on success.
		{"PostToolUseFailure", `{"tool_name":"Bash","error":"exit 1"}`, Action{Kind: KindSet, Status: Working}},
		// Your Esc aborted it: the turn is over, not working.
		{"PostToolUseFailure", `{"tool_name":"Bash","is_interrupt":true}`, Action{Kind: KindIgnore}},
		{"Notification", `{"notification_type":"idle_prompt"}`, Action{Kind: KindIgnore}},
		{"Notification", `{"notification_type":"auth_success"}`, Action{Kind: KindIgnore}},
		{"Stop", `{}`, Action{Kind: KindStop, Status: Done}},
		{"StopFailure", `{"error":"rate_limit"}`, Action{Kind: KindSet, Status: NeedsYou, Reason: "failed: rate_limit"}},
		{"StopFailure", `{}`, Action{Kind: KindSet, Status: NeedsYou, Reason: "failed"}},
		{"SessionStart", `{"source":"startup"}`, Action{Kind: KindSet, Status: Idle}},
		{"SessionStart", `{"source":"resume"}`, Action{Kind: KindSet, Status: Idle}},
		{"SessionStart", `{"source":"compact"}`, Action{Kind: KindIgnore}},
		{"SessionEnd", `{}`, Action{Kind: KindClear}},
		{"SubagentStop", `{}`, Action{Kind: KindIgnore}},
	}
	for _, c := range cases {
		in, err := claude.ParseInput(strings.NewReader(c.input))
		if err != nil {
			t.Fatal(err)
		}
		if got := Map(c.event, in); got != c.want {
			t.Errorf("Map(%s, %s) = %+v, want %+v", c.event, c.input, got, c.want)
		}
	}
}

// Map reads each signal claude.SignalOf gives as it read the events
// themselves, and an object error's type is the failed reason.
func TestMapIsUnchangedForEverySignal(t *testing.T) {
	for _, c := range []struct {
		event, input string
		signal       claude.Signal
		want         Action
	}{
		{"PreToolUse", `{"tool_name":"Bash"}`, claude.Nothing, Action{Kind: KindIgnore}},
		{"UserPromptSubmit", `{}`, claude.Prompted, Action{Kind: KindSet, Status: Working}},
		{"PostToolUse", `{}`, claude.ToolRan, Action{Kind: KindSet, Status: Working}},
		{"PreToolUse", `{"tool_name":"AskUserQuestion"}`, claude.Asked, Action{Kind: KindSet, Status: NeedsYou, Reason: ReasonQuestion}},
		{"PermissionRequest", `{}`, claude.NeedsApproval, Action{Kind: KindSet, Status: NeedsYou, Reason: ReasonApproval}},
		{"Notification", `{"notification_type":"elicitation_complete"}`, claude.Answered, Action{Kind: KindSet, Status: Working}},
		{"Stop", `{}`, claude.Stopped, Action{Kind: KindStop, Status: Done}},
		{"StopFailure", `{"error":{"type":"rate_limit"}}`, claude.StopFailed, Action{Kind: KindSet, Status: NeedsYou, Reason: "failed: rate_limit"}},
		{"SessionStart", `{"source":"startup"}`, claude.Started, Action{Kind: KindSet, Status: Idle}},
		{"SessionEnd", `{}`, claude.Ended, Action{Kind: KindClear}},
	} {
		in, err := claude.ParseInput(strings.NewReader(c.input))
		if err != nil {
			t.Fatal(err)
		}
		if s := claude.SignalOf(c.event, in); s != c.signal {
			t.Errorf("SignalOf(%s, %s) = %d, want %d", c.event, c.input, s, c.signal)
		}
		if got := Map(c.event, in); got != c.want {
			t.Errorf("Map(%s, %s) = %+v, want %+v", c.event, c.input, got, c.want)
		}
	}
}

func TestCorrect(t *testing.T) {
	cases := []struct {
		name       string
		cur        Status
		curReason  string
		agent      claude.Agent
		want       Status
		wantReason string
		change     bool
	}{
		{"esc interrupt: working but idle", Working, "", claude.Agent{Status: "idle"}, Done, "", true},
		{"busy but idle missed a prompt", Idle, "", claude.Agent{Status: "busy"}, Working, "", true},
		{"busy agrees with working", Working, "", claude.Agent{Status: "busy"}, Working, "", false},
		{"waiting on a permission prompt", Working, "", claude.Agent{Status: "busy", WaitingFor: "permission prompt"}, NeedsYou, ReasonApproval, true},
		{"waiting for input", Working, "", claude.Agent{Status: "idle", WaitingFor: "input needed"}, NeedsYou, ReasonQuestion, true},
		{"needs you while busy stays", NeedsYou, ReasonApproval, claude.Agent{Status: "busy"}, NeedsYou, ReasonApproval, false},
		{"approval dismissed with esc", NeedsYou, ReasonApproval, claude.Agent{Status: "idle"}, Idle, "", true},
		{"failed turn stays until answered", NeedsYou, "failed: rate_limit", claude.Agent{Status: "idle"}, NeedsYou, "failed: rate_limit", false},
		{"done stays done", Done, "", claude.Agent{Status: "idle"}, Done, "", false},
		{"no status yet, idle claude", None, "", claude.Agent{Status: "idle"}, Idle, "", true},
	}
	for _, c := range cases {
		got, reason, change := Correct(c.cur, c.curReason, c.agent)
		if got != c.want || reason != c.wantReason || change != c.change {
			t.Errorf("%s: Correct = %q %q %v, want %q %q %v", c.name, got, reason, change, c.want, c.wantReason, c.change)
		}
	}
}
