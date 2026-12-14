package turn

import (
	"fmt"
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

// inFlight is callAgent's calls in flight at now, Since left out (since
// reads it).
func inFlight(t *testing.T, st *sqlite.Store, now time.Time) InFlight {
	t.Helper()
	f := inFlightOf(t, st, callAgent, now)
	f.Since = time.Time{}
	return f
}

func since(t *testing.T, st *sqlite.Store, now time.Time) time.Time {
	t.Helper()
	return inFlightOf(t, st, callAgent, now).Since
}

func inFlightOf(t *testing.T, st *sqlite.Store, id agent.ID, now time.Time) InFlight {
	t.Helper()
	f, err := CallsInFlight(st.DB, string(id), now)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// openAgent stores an agent, open unless ended, in a task of its own.
func openAgent(t *testing.T, st *sqlite.Store, n int, ended bool) agent.ID {
	t.Helper()
	task, id := qidtest.ID[qid.Task](uint64(n)), qidtest.ID[qid.Agent](uint64(n))
	var endedAt any
	if ended {
		endedAt = sqlite.Stamp(t0)
	}
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO task (id, display_id, name, folder, created_at) VALUES (?, ?, ?, ?, ?)`,
			[]any{string(task), task.DisplayID(), fmt.Sprintf("t%d", n), fmt.Sprintf("/t/%d", n), sqlite.Stamp(t0)}},
		{`INSERT INTO agent (id, display_id, task_id, harness, started_at, ended_at) VALUES (?, ?, ?, 'claude', ?, ?)`,
			[]any{string(id), id.DisplayID(), string(task), sqlite.Stamp(t0), endedAt}},
	} {
		if _, err := st.DB.Exec(q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	return agent.ID(id)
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
	begin(t, st, "toolu_sub", t0, Call{Subagent: "sub1"})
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

// A permission prompt approves only the call in flight it is for: the
// one, of the conversation and the same subagent (Claude's agent_id, ""
// for the conversation's own), whose tool and input hash to the prompt's
// (its fingerprint). With two such calls, or none, it approves nothing
// (7b.40 ruling (e)): an unrecorded call's prompt never approves another.
func TestAPromptApprovesOnlyTheCallItMatches(t *testing.T) {
	st := openStore(t)
	approve := func(subagent, fingerprint string, at time.Time) bool {
		t.Helper()
		ok, err := Approve(st.DB, callAgent, "S", subagent, fingerprint, at)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if approve("", "fa", t0) {
		t.Error("a prompt with no call in flight approved one")
	}
	begin(t, st, "toolu_a", t0, Call{Fingerprint: "fa"})
	begin(t, st, "toolu_b", t0, Call{Fingerprint: "fb"})
	begin(t, st, "toolu_other", t0, Call{SessionID: "T", Fingerprint: "fo"})
	if approve("", "fc", t0.Add(time.Second)) {
		t.Error("a prompt that matches no call approved one")
	}
	if approve("", "fo", t0.Add(time.Second)) {
		t.Error("a prompt approved another conversation's call")
	}
	if !approve("", "fb", t0.Add(time.Second)) {
		t.Fatal("a prompt didn't approve the call it matches")
	}
	if got := inFlight(t, st, t0.Add(2*time.Second)); got.Approved {
		t.Errorf("with one of two calls approved, InFlight = %+v, want not all approved", got)
	}
	if err := End(st.DB, callAgent, "toolu_a", t0.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := End(st.DB, callAgent, "toolu_other", t0.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	if got := inFlight(t, st, t0.Add(3*time.Second)); got != (InFlight{Seen: true, Calls: 1, Approved: true}) {
		t.Errorf("InFlight = %+v, want the approved call alone in flight", got)
	}
	begin(t, st, "toolu_c", t0.Add(3*time.Second), Call{Fingerprint: "same"})
	begin(t, st, "toolu_d", t0.Add(3*time.Second), Call{Fingerprint: "same"})
	if approve("", "same", t0.Add(4*time.Second)) {
		t.Error("a prompt approved one of two calls with the same command")
	}
	begin(t, st, "toolu_e", t0.Add(3*time.Second), Call{Subagent: "sub1", Fingerprint: "fe"})
	if approve("", "fe", t0.Add(4*time.Second)) {
		t.Error("the conversation's own prompt approved a subagent's call")
	}
	if !approve("sub1", "fe", t0.Add(4*time.Second)) {
		t.Error("the subagent's prompt didn't approve its call")
	}
	begin(t, st, "toolu_none", t0.Add(3*time.Second), Call{})
	if approve("", "", t0.Add(4*time.Second)) {
		t.Error("a prompt with no fingerprint approved a call with none")
	}
}

// Since is when the latest of the agent's calls began or ended, a call
// that timed out ending at its timeout: a ! command's shell must start
// after it. A call still in flight counts from its start.
func TestSinceIsWhenTheLatestCallBeganOrEnded(t *testing.T) {
	st := openStore(t)
	if got := since(t, st, t0); !got.IsZero() {
		t.Errorf("with no call, Since = %v, want none", got)
	}
	begin(t, st, "toolu_1", t0, Call{})
	begin(t, st, "toolu_2", t0.Add(3*time.Second), Call{})
	if got := since(t, st, t0.Add(4*time.Second)); !got.Equal(t0.Add(3 * time.Second)) {
		t.Errorf("with two calls in flight, Since = %v, want the later start", got)
	}
	if err := End(st.DB, callAgent, "toolu_1", t0.Add(5*time.Second)); err != nil {
		t.Fatal(err)
	}
	if got := since(t, st, t0.Add(6*time.Second)); !got.Equal(t0.Add(5 * time.Second)) {
		t.Errorf("after a call ended, Since = %v, want its end", got)
	}
	timeout := t0.Add(3*time.Second + HookAllowance + DefaultTimeout)
	if got := since(t, st, timeout.Add(time.Second)); !got.Equal(timeout) {
		t.Errorf("after a call timed out, Since = %v, want its timeout %v", got, timeout)
	}
}

// When wispd can't be sure it heard every call (it starts, so it may have
// missed some while down, or a router call it can't read), each open
// agent gets a call in flight that no prompt approves, which its next
// Stop ends: until then a caller in its tree is the agent. It isn't a
// call heard, so it never makes the agent seen.
func TestAnUnsureAgentIsTheAgentsUntilItsTurnEnds(t *testing.T) {
	st := openStore(t)
	a, b := openAgent(t, st, 1, false), openAgent(t, st, 2, true)
	if err := UnsureAll(st.DB, t0); err != nil {
		t.Fatal(err)
	}
	if got := inFlight(t, st, t0.Add(time.Second)); got != (InFlight{Calls: 1}) {
		t.Errorf("after wispd started, InFlight = %+v, want one unapproved call and nothing seen", got)
	}
	if got := inFlightOf(t, st, b, t0.Add(time.Second)); got.Calls != 0 {
		t.Errorf("an agent that ended: InFlight = %+v, want nothing", got)
	}
	if ok, err := Approve(st.DB, a, "", "", "", t0.Add(time.Second)); err != nil || ok {
		t.Errorf("Approve = %v, %v; want the unsure call never approved", ok, err)
	}
	if err := Unsure(st.DB, a, t0.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := Stopped(st.DB, a, "S", t0.Add(3*time.Second)); err != nil {
		t.Fatal(err)
	}
	if got := inFlight(t, st, t0.Add(4*time.Second)); got != (InFlight{Approved: true}) {
		t.Errorf("after its Stop, InFlight = %+v, want none in flight and nothing seen", got)
	}
	if got := since(t, st, t0.Add(4*time.Second)); !got.Equal(t0.Add(3 * time.Second)) {
		t.Errorf("after its Stop, Since = %v, want the Stop", got)
	}
}

// The events chore's ForgetCalls deletes calls that ended more than a day
// before, but keeps each agent's latest end, which Since reads, and
// deletes every call of an agent that ended (or has no row), which
// nothing reads.
func TestForgetCallsKeepsEachAgentsLatestEnd(t *testing.T) {
	st := openStore(t)
	a, b := openAgent(t, st, 1, false), openAgent(t, st, 2, true)
	day := 24 * time.Hour
	for _, c := range []struct {
		agent agent.ID
		id    string
		end   time.Duration
	}{{a, "old", 3 * day}, {a, "latest", 2 * day}, {b, "of-the-ended", time.Hour}, {"qid::agent:gone", "of-none", time.Hour}} {
		begin(t, st, c.id, t0.Add(-4*day), Call{})
		if _, err := st.DB.Exec(`UPDATE tool_call SET agent_id = ?, until = ? WHERE tool_use_id = ?`,
			string(c.agent), sqlite.Stamp(t0.Add(-c.end)), c.id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := ForgetCalls(st.DB, t0.Add(-day)); err != nil {
		t.Fatal(err)
	}
	var left []string
	rows, err := st.DB.Query(`SELECT tool_use_id FROM tool_call ORDER BY tool_use_id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		left = append(left, id)
	}
	if fmt.Sprint(left) != "[latest]" {
		t.Errorf("calls left = %q, want only the open agent's latest", left)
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
