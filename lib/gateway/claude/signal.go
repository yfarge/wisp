package claude

import (
	"fmt"
	"strings"
)

// Signal is what a hook event says that wisp acts on, in Claude Code's
// terms: a domain turns it into a status (status.Map), and the hook posts
// only an event with one.
type Signal int

const (
	Nothing       Signal = iota // wisp acts on nothing in it
	Prompted                    // UserPromptSubmit
	ToolRan                     // PostToolUse; PostToolUseFailure that isn't an interrupt
	Asked                       // PreToolUse of AskUserQuestion; Notification elicitation_dialog, elicitation_url_dialog
	NeedsApproval               // PermissionRequest; Notification permission_prompt
	Answered                    // Notification elicitation_response, elicitation_complete
	Stopped                     // Stop
	StopFailed                  // StopFailure
	Started                     // SessionStart not from compaction
	Ended                       // SessionEnd
)

// SignalOf is the signal of a hook event and its input.
func SignalOf(event string, in Input) Signal {
	switch event {
	case "UserPromptSubmit":
		return Prompted
	case "PostToolUse":
		return ToolRan
	case "PostToolUseFailure": // PostToolUse fires only for a tool that succeeded
		// A failed tool ran; one your Esc interrupted ends the turn, which
		// is no signal here.
		if !in.IsInterrupt {
			return ToolRan
		}
	case "PreToolUse":
		if in.ToolName == "AskUserQuestion" {
			return Asked
		}
	case "PermissionRequest":
		return NeedsApproval
	case "Notification":
		switch in.NotificationType {
		case "permission_prompt":
			return NeedsApproval
		case "elicitation_dialog", "elicitation_url_dialog":
			return Asked
		case "elicitation_response", "elicitation_complete":
			return Answered // you answered; the tool runs on
		}
	case "Stop":
		return Stopped
	case "StopFailure":
		return StopFailed
	case "SessionStart":
		if in.Source != "compact" { // compaction happens mid-turn
			return Started
		}
	case "SessionEnd":
		return Ended
	}
	return Nothing
}

// ErrorText is the text of a StopFailure's error: a string as it is; an
// object's type, code or message, the first one set; anything else as Go
// prints it, without its brackets.
func ErrorText(v any) string {
	switch e := v.(type) {
	case nil:
		return ""
	case string:
		return e
	case map[string]any:
		for _, k := range []string{"type", "code", "message"} {
			if s, ok := e[k].(string); ok && s != "" {
				return s
			}
		}
	}
	return strings.Trim(fmt.Sprint(v), "{}[]")
}
