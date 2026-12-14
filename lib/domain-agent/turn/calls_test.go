package turn

import (
	"testing"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-agent/agent"
	claudeh "wisp/lib/domain-agent/harness/claude"
	"wisp/lib/gateway/sqlite"
)

var (
	callAgent = agent.ID(qidtest.ID[qid.Agent](1))
	t0        = time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
)

// begin records a Bash call of callAgent in conversation S, as of at.
func begin(t *testing.T, st *sqlite.Store, id string, at time.Time, c Call) {
	t.Helper()
	c.AgentID, c.ToolUseID, c.At = callAgent, id, at
	if c.SessionID == "" {
		c.SessionID = "S"
	}
	if err := Begin(st.DB, c); err != nil {
		t.Fatal(err)
	}
}

func inFlight(t *testing.T, st *sqlite.Store, now time.Time) InFlight {
	t.Helper()
	f, err := CallsInFlight(st.DB, string(callAgent), now)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// An agent wispd never heard a Bash call of is not seen: wispd can't tell
// a ! command of its conversation from its own.
func TestAnAgentWithNoCallIsNotSeen(t *testing.T) {
	st := openStore(t)
	if got := inFlight(t, st, t0); got != (InFlight{Approved: true}) {
		t.Errorf("with no call, InFlight = %+v, want nothing seen", got)
	}
}

// A call is in flight from its PreToolUse for its timeout, plus the time
// Claude gives the PreToolUse hooks (the router's, at most), since the
// command starts only once they answer: past that it has ended, though
// wispd still saw it. until is stored as sqlite.Stamp writes times, which
// the events chore compares as text.
func TestACallInFlightPastItsTimeoutEnds(t *testing.T) {
	st := openStore(t)
	begin(t, st, "toolu_1", t0, Call{Timeout: 5 * time.Second})
	until := t0.Add(HookAllowance + 5*time.Second)
	if HookAllowance != time.Duration(claudeh.RouterTimeout)*time.Second {
		t.Errorf("HookAllowance = %v, want the router's timeout", HookAllowance)
	}
	if got := inFlight(t, st, until.Add(-time.Nanosecond)); got != (InFlight{Seen: true, Calls: 1}) {
		t.Errorf("before its timeout, InFlight = %+v, want one unapproved call", got)
	}
	if got := inFlight(t, st, until); got != (InFlight{Seen: true, Approved: true}) {
		t.Errorf("at its timeout, InFlight = %+v, want none in flight", got)
	}
	var stored string
	if err := st.DB.QueryRow(`SELECT until FROM tool_call WHERE tool_use_id = 'toolu_1'`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != sqlite.Stamp(until) {
		t.Errorf("until = %q, want %q (sqlite.Stamp)", stored, sqlite.Stamp(until))
	}
}

// A Bash call that gives no timeout is in flight for Bash's longest
// default, ten minutes, after its hooks: a longer guess only restricts.
func TestACallWithNoTimeoutHasBashsLongest(t *testing.T) {
	st := openStore(t)
	begin(t, st, "toolu_1", t0, Call{})
	until := t0.Add(HookAllowance + DefaultTimeout)
	if DefaultTimeout != 10*time.Minute {
		t.Errorf("DefaultTimeout = %v, want 10m", DefaultTimeout)
	}
	if got := inFlight(t, st, until.Add(-time.Nanosecond)); got.Calls != 1 {
		t.Errorf("before ten minutes past its hooks, InFlight = %+v, want the call in flight", got)
	}
	if got := inFlight(t, st, until); got.Calls != 0 {
		t.Errorf("ten minutes past its hooks, InFlight = %+v, want none", got)
	}
}

// A call ends at its PostToolUse or PostToolUseFailure (End, by its
// tool_use_id), and stays seen. Ending it again, or late, changes nothing,
// and a copy of its PreToolUse replayed after doesn't start it again.
func TestACallEndsByItsToolUseID(t *testing.T) {
	st := openStore(t)
	begin(t, st, "toolu_1", t0, Call{})
	begin(t, st, "toolu_2", t0, Call{})
	if err := End(st.DB, callAgent, "toolu_1", t0.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if got := inFlight(t, st, t0.Add(2*time.Second)); got != (InFlight{Seen: true, Calls: 1}) {
		t.Errorf("after one call ended, InFlight = %+v, want the other in flight", got)
	}
	if err := End(st.DB, callAgent, "toolu_1", t0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	begin(t, st, "toolu_1", t0, Call{})
	if err := End(st.DB, callAgent, "toolu_2", t0.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if got := inFlight(t, st, t0.Add(2*time.Second)); got != (InFlight{Seen: true, Approved: true}) {
		t.Errorf("after both ended, InFlight = %+v, want none in flight", got)
	}
}

// A background call keeps its conversation the agent's until the
// conversation ends: its PostToolUse, which comes as soon as the job
// starts, and Stop leave its mark, and so does a PostToolUse that came
// before its PreToolUse was replayed from the spool. The agent's end
// forgets it.
func TestABackgroundCallKeepsTheConversationTheAgents(t *testing.T) {
	st := openStore(t)
	begin(t, st, "toolu_bg", t0, Call{Background: true})
	if err := End(st.DB, callAgent, "toolu_bg", t0.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := Stopped(st.DB, callAgent, "S", t0.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	if got := inFlight(t, st, t0.Add(48*time.Hour)); !got.Seen || !got.Background {
		t.Errorf("after its PostToolUse and Stop, InFlight = %+v, want the background mark", got)
	}
	begin(t, st, "toolu_late", t0, Call{})
	if err := End(st.DB, callAgent, "toolu_late", t0.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	begin(t, st, "toolu_late", t0, Call{Background: true}) // the spool's copy, replayed after
	if err := Quit(st.DB, callAgent); err != nil {
		t.Fatal(err)
	}
	if got := inFlight(t, st, t0.Add(3*time.Second)); got != (InFlight{Approved: true}) {
		t.Errorf("after the agent ended, InFlight = %+v, want nothing", got)
	}
	begin(t, st, "toolu_bg2", t0, Call{Background: true})
	begin(t, st, "toolu_bg3", t0, Call{})
	if err := End(st.DB, callAgent, "toolu_bg3", t0.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	begin(t, st, "toolu_bg3", t0, Call{Background: true})
	if got := inFlight(t, st, t0.Add(time.Hour)); !got.Background {
		t.Errorf("a background PreToolUse replayed after its PostToolUse: InFlight = %+v, want the background mark", got)
	}
}

// Stop ends the calls the conversation had in flight when its turn ended:
// not a later one's, another conversation's, a background call's or a
// subagent's, which may run on after the turn.
func TestStopEndsTheTurnsCallsButASubagents(t *testing.T) {
	st := openStore(t)
	begin(t, st, "toolu_main", t0, Call{})
	begin(t, st, "toolu_sub", t0, Call{Subagent: true})
	begin(t, st, "toolu_other", t0, Call{SessionID: "T"})
	begin(t, st, "toolu_next", t0.Add(2*time.Second), Call{})
	if err := Stopped(st.DB, callAgent, "S", t0.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if got := inFlight(t, st, t0.Add(3*time.Second)); got.Calls != 3 {
		t.Errorf("after Stop, InFlight = %+v, want the subagent's, the other conversation's and the next turn's", got)
	}
	if err := End(st.DB, callAgent, "toolu_sub", t0.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if got := inFlight(t, st, t0.Add(3*time.Second)); got.Calls != 2 {
		t.Errorf("after the subagent's call ended, InFlight = %+v, want 2", got)
	}
}

// A permission prompt approves the conversation's one unapproved call in
// flight. With two, which one it was for can't be told (Claude's
// PermissionRequest names no tool_use_id), so neither is approved.
func TestAPromptApprovesTheOnlyUnapprovedCall(t *testing.T) {
	st := openStore(t)
	approve := func(at time.Time) bool {
		t.Helper()
		ok, err := Approve(st.DB, callAgent, "S", at)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if approve(t0) {
		t.Error("a prompt with no call in flight approved one")
	}
	begin(t, st, "toolu_1", t0, Call{})
	begin(t, st, "toolu_2", t0, Call{})
	begin(t, st, "toolu_other", t0, Call{SessionID: "T"})
	if approve(t0.Add(time.Second)) {
		t.Error("a prompt approved one of two calls in flight")
	}
	if err := End(st.DB, callAgent, "toolu_2", t0.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if !approve(t0.Add(2 * time.Second)) {
		t.Fatal("a prompt didn't approve the one call in flight")
	}
	if err := End(st.DB, callAgent, "toolu_other", t0.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if got := inFlight(t, st, t0.Add(3*time.Second)); got != (InFlight{Seen: true, Calls: 1, Approved: true}) {
		t.Errorf("InFlight = %+v, want one approved call", got)
	}
	begin(t, st, "toolu_3", t0.Add(3*time.Second), Call{})
	if got := inFlight(t, st, t0.Add(4*time.Second)); got.Approved {
		t.Errorf("beside an unapproved call, InFlight = %+v, want not all approved", got)
	}
}

// A Claude that starts, or resumes a conversation, may not load the
// router: what wispd saw before tells nothing of it. Its ended calls are
// forgotten, and a call still in flight from before is kept as a
// background one, never to end by its timeout into something seen.
func TestARestartForgetsWhatWasSeen(t *testing.T) {
	st := openStore(t)
	begin(t, st, "toolu_ended", t0, Call{})
	if err := End(st.DB, callAgent, "toolu_ended", t0.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := Restarted(st.DB, callAgent, t0.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	if got := inFlight(t, st, t0.Add(3*time.Second)); got.Seen {
		t.Errorf("after a restart, InFlight = %+v, want nothing seen", got)
	}
	begin(t, st, "toolu_left", t0.Add(4*time.Second), Call{})
	if err := Restarted(st.DB, callAgent, t0.Add(5*time.Second)); err != nil {
		t.Fatal(err)
	}
	if got := inFlight(t, st, t0.Add(48*time.Hour)); !got.Background {
		t.Errorf("a call in flight across a restart: InFlight = %+v, want it kept as background", got)
	}
}
