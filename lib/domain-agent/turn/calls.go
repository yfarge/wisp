package turn

import (
	"database/sql"
	"fmt"
	"time"

	"wisp/lib/domain-agent/agent"
	claudeh "wisp/lib/domain-agent/harness/claude"
	"wisp/lib/domain-agent/turn/internal/db"
	"wisp/lib/gateway/sqlite"
)

// The calls in flight tell a command you typed with ! in Claude from the
// agent's own (Decision 37, 7b-5 F16): a hook fires for every Bash call
// the agent makes, and none for a ! command. wispd keeps an agent's Bash
// calls in tool_call, from each one's PreToolUse (Begin) to its end.

// DefaultTimeout is how long a Bash call that gives no timeout may run:
// Bash's longest default. A longer guess only keeps a call in flight
// longer, which only restricts.
const DefaultTimeout = 10 * time.Minute

// HookAllowance is how long a Bash call's command may wait on its
// PreToolUse hooks before it starts: the time Claude Code gives the
// router, the longest of them. The call's timeout counts from then.
const HookAllowance = time.Duration(claudeh.RouterTimeout) * time.Second

// Call is a Bash call whose PreToolUse wispd heard.
type Call struct {
	AgentID   agent.ID
	SessionID string // the conversation's
	ToolUseID string
	At        time.Time     // when its PreToolUse ran
	Timeout   time.Duration // its own (tool_input.timeout); 0 for none
	// Background is a call with run_in_background: its job runs on after
	// the call, so its conversation stays the agent's until its agent ends.
	Background bool
	// Subagent is a call a subagent made, which may run on past its turn's
	// Stop.
	Subagent bool
}

// InFlight is what wispd knows of an agent's Bash calls now.
type InFlight struct {
	// Seen is whether wispd has heard a Bash PreToolUse from the agent's
	// conversations since its Claude last started or resumed one: without
	// the router loaded, no call in flight says nothing.
	Seen bool
	// Calls counts the calls in flight: PreToolUse heard, no end yet, and
	// within the call's timeout.
	Calls int
	// Approved is whether every call in flight had a permission prompt;
	// true when none is in flight.
	Approved bool
	// Background is whether a background Bash call ran in the agent's
	// conversations since its Claude last started.
	Background bool
}

// Begin records a Bash call's PreToolUse: in flight from c.At for the
// hooks' allowance and its timeout, or, for a background call, until its
// agent ends. A copy replayed from the spool changes nothing, except that
// a background call keeps its mark even when its end came first.
func Begin(tx sqlite.Execer, c Call) error {
	until := sql.NullString{}
	if !c.Background {
		timeout := c.Timeout
		if timeout <= 0 {
			timeout = DefaultTimeout
		}
		until = sqlite.NullText(sqlite.Stamp(c.At.Add(HookAllowance + timeout)))
	}
	return db.New(tx).BeginCall(background, db.BeginCallParams{
		AgentID: string(c.AgentID), SessionID: c.SessionID, ToolUseID: c.ToolUseID, StartedAt: sqlite.Stamp(c.At),
		Until: until, Background: flag(c.Background), Subagent: flag(c.Subagent),
	})
}

// End ends a call at its PostToolUse or PostToolUseFailure, by its
// tool_use_id, as of at: never later than it ended already. A background
// call keeps its mark.
func End(tx sqlite.Execer, agentID agent.ID, toolUseID string, at time.Time) error {
	return db.New(tx).EndCall(background, db.EndCallParams{At: sqlite.Stamp(at), AgentID: string(agentID), ToolUseID: toolUseID})
}

// Approve marks the conversation's one unapproved call in flight at at as
// approved: a permission prompt was shown for it. Claude's
// PermissionRequest names no tool_use_id, so with two or more unapproved
// calls in flight it can't tell which the prompt was for, and approves
// none. It reports whether it approved one.
func Approve(tx sqlite.Tx, agentID agent.ID, sessionID string, at time.Time) (bool, error) {
	q := db.New(tx)
	ids, err := q.UnapprovedInFlight(background, db.UnapprovedInFlightParams{AgentID: string(agentID), SessionID: sessionID, At: sqlite.Stamp(at)})
	if err != nil || len(ids) != 1 {
		return false, err
	}
	return true, q.ApproveCall(background, db.ApproveCallParams{AgentID: string(agentID), ToolUseID: ids[0]})
}

// Stopped ends, as of at, the conversation's own calls that began by at:
// its turn is over (Stop), or the conversation is (SessionEnd for /clear
// or /resume, where the agent goes on). A background call's mark and a
// subagent's call stay.
func Stopped(tx sqlite.Execer, agentID agent.ID, sessionID string, at time.Time) error {
	return db.New(tx).StopCalls(background, db.StopCallsParams{At: sqlite.Stamp(at), AgentID: string(agentID), SessionID: sessionID})
}

// Restarted is a Claude that started, or resumed a conversation, as the
// agent, at at: it may not load the router, so what wispd heard before
// tells nothing of it. The calls that ended are forgotten, and one still
// in flight is kept as a background one, so it never times out into a
// call seen.
func Restarted(tx sqlite.Execer, agentID agent.ID, at time.Time) error {
	q := db.New(tx)
	if err := q.ForgetEndedCalls(background, db.ForgetEndedCallsParams{AgentID: string(agentID), At: sqlite.Stamp(at)}); err != nil {
		return err
	}
	return q.KeepCallsInFlight(background, string(agentID))
}

// Quit forgets the agent's calls: its Claude quit, and with it every call
// and job it ran. An agent reopened later starts with none seen.
func Quit(tx sqlite.Execer, agentID agent.ID) error {
	return db.New(tx).ForgetAgentCalls(background, string(agentID))
}

// CallsInFlight is what wispd knows of the agent's Bash calls at now.
func CallsInFlight(q sqlite.Tx, agentID string, now time.Time) (InFlight, error) {
	r, err := db.New(q).CallsInFlight(background, db.CallsInFlightParams{Now: sqlite.Stamp(now), AgentID: agentID})
	if err != nil {
		return InFlight{}, fmt.Errorf("reading the agent's calls in flight: %w", err)
	}
	return InFlight{Seen: r.Seen > 0, Calls: int(r.Calls), Approved: r.Unapproved == 0, Background: r.Background > 0}, nil
}

func flag(b bool) int64 {
	if b {
		return 1
	}
	return 0
}
