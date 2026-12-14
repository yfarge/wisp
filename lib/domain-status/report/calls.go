package report

import (
	"database/sql"
	"time"

	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-agent/turn"
	"wisp/lib/gateway/claude"
	"wisp/lib/gateway/tmux"
)

// ToolCall is a Bash call's PreToolUse or PostToolUse, as the hook router
// reports it, posted or spooled: what names it for the calls in flight
// (turn.Call).
type ToolCall struct {
	Event      string // PreToolUse | PostToolUse
	SessionID  string
	ToolUseID  string
	At         time.Time // when the router ran
	Timeout    time.Duration
	Background bool
	Subagent   bool
}

// ApplyToolCall records a router's Bash call for the agent open in tmux
// pane p, whose tags are as tmux holds them: the router runs as the agent
// whose call it routes. A PreToolUse begins the call (turn.Begin), a
// PostToolUse ends it (turn.End). A pane outside a wisp task's session,
// or with no open agent, records nothing: no agent there is ever told
// from you by its calls.
func ApplyToolCall(tx *sql.Tx, p tmux.Pane, c ToolCall) error {
	by, err := routerAgent(tx, p)
	if err != nil || by.AgentID == "" {
		return err
	}
	id := agent.ID(by.AgentID)
	switch c.Event {
	case "PreToolUse":
		return turn.Begin(tx, turn.Call{AgentID: id, SessionID: c.SessionID, ToolUseID: c.ToolUseID, At: c.At,
			Timeout: c.Timeout, Background: c.Background, Subagent: c.Subagent})
	case "PostToolUse":
		return turn.End(tx, id, c.ToolUseID, c.At)
	}
	return nil
}

// callsOf keeps the agent's calls in flight as a Claude hook says, as of
// at: a Bash call's PostToolUse or PostToolUseFailure ends it, Claude's
// PermissionRequest for a Bash call approves the conversation's one
// unapproved call, Stop ends the turn's calls, and SessionEnd the
// conversation's, or all of them when Claude quit (quit).
func callsOf(tx *sql.Tx, id agent.ID, event string, in claude.Input, at time.Time, quit bool) error {
	switch event {
	case "PostToolUse", "PostToolUseFailure":
		if in.ToolName == "Bash" && in.ToolUseID != "" {
			return turn.End(tx, id, in.ToolUseID, at)
		}
	case "PermissionRequest":
		if in.ToolName == "Bash" {
			_, err := turn.Approve(tx, id, in.SessionID, at)
			return err
		}
	case "Stop":
		return turn.Stopped(tx, id, in.SessionID, at)
	case "SessionEnd":
		if quit {
			return turn.Quit(tx, id)
		}
		return turn.Stopped(tx, id, in.SessionID, at)
	}
	return nil
}

// keepsCalls reports whether a Claude hook event changes the calls in
// flight (callsOf).
func keepsCalls(event string) bool {
	switch event {
	case "PostToolUse", "PostToolUseFailure", "PermissionRequest", "Stop", "SessionEnd":
		return true
	}
	return false
}

// restarts reports whether a SessionStart is a Claude that started, or
// resumed a conversation: one that may load another folder's settings,
// so what wispd heard of the agent's calls tells nothing of it. Only
// /clear and compaction go on in the same Claude.
func restarts(in claude.Input) bool {
	return in.AgentType == "" && in.Source != "clear" && in.Source != "compact"
}
