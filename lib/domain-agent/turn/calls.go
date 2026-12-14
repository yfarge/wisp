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
// agent's own (Decision 37, 7b-5 F16, the 7b.40 ruling): a hook fires for
// every tool call the agent makes, and none for a ! command. wispd keeps
// an agent's calls of every tool in tool_call, from each one's PreToolUse
// (Begin) to its end.

// DefaultTimeout is how long a call that gives no timeout may run: Bash's
// longest default. A longer guess only keeps a call in flight longer,
// which only restricts. A Bash default raised past it
// (BASH_DEFAULT_TIMEOUT_MS) isn't read: such a call stops counting before
// it ends, unless Stop ends it first.
const DefaultTimeout = 10 * time.Minute

// HookAllowance is how long a call may wait on its PreToolUse hooks
// before it starts: the time Claude Code gives the router, the longest of
// them. The call's timeout counts from then.
const HookAllowance = time.Duration(claudeh.RouterTimeout) * time.Second

// Call is a tool call whose PreToolUse wispd heard.
type Call struct {
	AgentID   agent.ID
	SessionID string // the conversation's; "" is no call heard (Unsure)
	ToolUseID string
	At        time.Time     // when its PreToolUse ran
	Timeout   time.Duration // its own (tool_input.timeout); 0 for none
	// Background is a call whose job runs on after the call
	// (run_in_background, Monitor, or one moved to the background), so its
	// conversation stays the agent's until its agent ends.
	Background bool
	// Subagent is the subagent that made the call (Claude's agent_id), ""
	// for the conversation's own: a subagent's may run on past its turn's
	// Stop.
	Subagent string
	// Fingerprint hashes the call's tool and input (claude.Fingerprint): a
	// permission prompt approves only the call whose fingerprint it has.
	Fingerprint string
}

// InFlight is what wispd knows of an agent's calls now.
type InFlight struct {
	// Seen is whether wispd has heard a PreToolUse from the agent's
	// conversations since its Claude last started or resumed one: without
	// the router loaded, no call in flight says nothing.
	Seen bool
	// Calls counts the calls in flight: PreToolUse heard, no end yet, and
	// within the call's timeout; wispd's marks that it may have missed one
	// (Unsure) among them.
	Calls int
	// Approved is whether a permission prompt matched every call in flight;
	// true when none is in flight.
	Approved bool
	// Background is whether a call whose job runs on ran in the agent's
	// conversations since its Claude last started.
	Background bool
	// Since is when the latest of the agent's calls began or ended: a !
	// command's shell starts after it.
	Since time.Time
}

// Begin records a call's PreToolUse: in flight from c.At for the hooks'
// allowance and its timeout, or, for a background call, until its agent
// ends. A copy replayed from the spool changes nothing, except that a
// background call keeps its mark even when its end came first. A
// PostToolUse that says its call went to the background begins it as one
// too, so the mark holds when its PreToolUse was lost.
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
		Until: until, Background: flag(c.Background), Subagent: c.Subagent, Fingerprint: c.Fingerprint,
	})
}

// End ends a call at its PostToolUse or PostToolUseFailure, by its
// tool_use_id, as of at: never later than it ended already. A background
// call keeps its mark.
func End(tx sqlite.Execer, agentID agent.ID, toolUseID string, at time.Time) error {
	return db.New(tx).EndCall(background, db.EndCallParams{At: sqlite.Stamp(at), AgentID: string(agentID), ToolUseID: toolUseID})
}

// Approve marks as approved the call a permission prompt was shown for:
// the one call of the conversation and subagent in flight at at whose
// fingerprint is the prompt's. Claude's PermissionRequest names no
// tool_use_id, so with two such calls, or none, or no fingerprint, it
// approves nothing. It reports whether it approved one.
func Approve(tx sqlite.Tx, agentID agent.ID, sessionID, subagent, fingerprint string, at time.Time) (bool, error) {
	q := db.New(tx)
	ids, err := q.MatchingInFlight(background, db.MatchingInFlightParams{AgentID: string(agentID), SessionID: sessionID,
		Subagent: subagent, Fingerprint: fingerprint, At: sqlite.Stamp(at)})
	if err != nil || len(ids) != 1 {
		return false, err
	}
	return true, q.ApproveCall(background, db.ApproveCallParams{AgentID: string(agentID), ToolUseID: ids[0]})
}

// Unsure marks, as of at, that wispd may have missed one of the agent's
// calls: its router call couldn't be read. The mark is a call in flight,
// unapproved and never approved, that the agent's next Stop ends, or its
// timeout as a call that gave none; it never makes the agent seen.
func Unsure(tx sqlite.Execer, agentID agent.ID, at time.Time) error {
	return db.New(tx).Unsure(background, db.UnsureParams{AgentID: string(agentID), ToolUseID: unsureID(at),
		StartedAt: sqlite.Stamp(at), Until: sqlite.Stamp(at.Add(HookAllowance + DefaultTimeout))})
}

// UnsureAll marks every open agent as Unsure does: wispd starts, and may
// have missed calls while it was down whose PreToolUse it can't apply.
func UnsureAll(tx sqlite.Execer, at time.Time) error {
	return db.New(tx).UnsureAll(background, db.UnsureAllParams{ToolUseID: unsureID(at),
		StartedAt: sqlite.Stamp(at), Until: sqlite.Stamp(at.Add(HookAllowance + DefaultTimeout))})
}

// unsureID names a mark: no tool_use_id Claude gives starts so.
func unsureID(at time.Time) string { return "wisp-unsure-" + sqlite.Stamp(at) }

// Stopped ends, as of at, the conversation's own calls that began by at,
// and wispd's marks (Unsure): its turn is over (Stop), or the conversation
// is (SessionEnd for /clear or /resume, where the agent goes on). A
// background call's mark and a subagent's call stay.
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

// CallsInFlight is what wispd knows of the agent's calls at now.
func CallsInFlight(q sqlite.Tx, agentID string, now time.Time) (InFlight, error) {
	r, err := db.New(q).CallsInFlight(background, db.CallsInFlightParams{Now: sqlite.Stamp(now), AgentID: agentID})
	if err != nil {
		return InFlight{}, fmt.Errorf("reading the agent's calls in flight: %w", err)
	}
	f := InFlight{Seen: r.Seen > 0, Calls: int(r.Calls), Approved: r.Unapproved == 0, Background: r.Background > 0}
	for _, at := range []string{r.LastStart, r.LastEnd} {
		if at == "" {
			continue
		}
		t, err := sqlite.ParseTime(at)
		if err != nil {
			return InFlight{}, fmt.Errorf("reading the agent's calls in flight: %w", err)
		}
		if t.After(f.Since) {
			f.Since = t
		}
	}
	return f, nil
}

func flag(b bool) int64 {
	if b {
		return 1
	}
	return 0
}
