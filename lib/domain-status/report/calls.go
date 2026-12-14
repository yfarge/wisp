package report

import (
	"database/sql"
	"time"

	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-agent/turn"
	"wisp/lib/gateway/claude"
	"wisp/lib/gateway/tmux"
)

// ToolCall is a tool call's PreToolUse or PostToolUse, as the hook
// router reports it, posted or spooled: what names it for the calls in
// flight (turn.Call).
type ToolCall struct {
	Event       string // PreToolUse | PostToolUse
	SessionID   string
	ToolUseID   string
	At          time.Time // when the router ran
	Timeout     time.Duration
	Background  bool   // its job runs on after it (claude.Background)
	Subagent    string // Claude's agent_id; "" for the conversation's own
	Fingerprint string // claude.Fingerprint
}

// ApplyToolCall records a router's call, of any tool, for the agent open
// in tmux pane p, whose tags are as tmux holds them: the router runs as
// the agent whose call it routes. A PreToolUse begins the call
// (turn.Begin), a PostToolUse ends it (turn.End), and one whose job runs
// on marks it a background call, its PreToolUse heard or not. A pane
// outside a wisp task's session, or with no open agent, records nothing:
// no agent there is ever told from you by its calls.
func ApplyToolCall(tx *sql.Tx, p tmux.Pane, c ToolCall) error {
	by, err := routerAgent(tx, p)
	if err != nil || by.AgentID == "" {
		return err
	}
	call := turn.Call{AgentID: agent.ID(by.AgentID), SessionID: c.SessionID, ToolUseID: c.ToolUseID, At: c.At,
		Timeout: c.Timeout, Background: c.Background, Subagent: c.Subagent, Fingerprint: c.Fingerprint}
	switch c.Event {
	case "PreToolUse":
		return turn.Begin(tx, call)
	case "PostToolUse":
		return ended(tx, call)
	}
	return nil
}

// ended ends a call at its PostToolUse or PostToolUseFailure, or, when its
// job runs on, marks it a background call.
func ended(tx *sql.Tx, c turn.Call) error {
	if c.Background {
		return turn.Begin(tx, c)
	}
	return turn.End(tx, c.AgentID, c.ToolUseID, c.At)
}

// callsOf keeps the agent's calls in flight as a Claude hook says, as of
// at: a call's PostToolUse or PostToolUseFailure ends it, or marks it a
// background call when its job runs on; Claude's PermissionRequest
// approves the one call in flight it matches (turn.Approve); Stop ends
// the turn's calls, and SessionEnd the conversation's, or all of them
// when Claude quit (quit).
func callsOf(tx *sql.Tx, id agent.ID, event string, in claude.Input, at time.Time, quit bool) error {
	switch event {
	case "PostToolUse", "PostToolUseFailure":
		if in.ToolUseID != "" {
			return ended(tx, turn.Call{AgentID: id, SessionID: in.SessionID, ToolUseID: in.ToolUseID, At: at,
				Background: in.Background, Subagent: in.AgentID, Fingerprint: in.Fingerprint})
		}
	case "PermissionRequest":
		_, err := turn.Approve(tx, id, in.SessionID, in.AgentID, in.Fingerprint, at)
		return err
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
// /clear and compaction go on in the same Claude. A subagent's hook has
// an agent_id; a main session started with --agent has an agent_type
// too, and restarts all the same.
func restarts(in claude.Input) bool {
	return in.AgentID == "" && in.Source != "clear" && in.Source != "compact"
}
