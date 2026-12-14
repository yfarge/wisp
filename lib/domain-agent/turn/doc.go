// Package turn records an agent's turns as events: turn.started when you
// send it a message and turn.ended when it stops or fails, as of its
// hook's time.
// It owns the hook_inbox table, the ids of the hook envelopes wispd has
// applied, whose statements are in queries.sql: Claim puts an envelope's
// id in with what it changed, so each envelope applies once. It keeps an
// id for InboxKeep, a week; wispd drops an older envelope unapplied, and
// its events chore deletes older ids (Forget), and the tool calls that
// ended or timed out more than CallsKeep, a day, before (ForgetCalls).
//
// It owns tool_call too: each agent's calls in flight, of every tool
// (calls.go), which tell a command you typed with ! in Claude from the
// agent's own (Decision 37). A call begins at its PreToolUse (Begin) and
// is in flight for HookAllowance and its timeout (DefaultTimeout when it
// gives none); it ends at its PostToolUse or PostToolUseFailure (End), and
// Stop ends the turn's (Stopped). A background call keeps its mark until
// the agent ends (Quit); a subagent's call outlives Stop. A permission
// prompt approves the one unapproved call in flight whose fingerprint it
// matches (Approve). wispd marks an agent unsure when it may have missed a
// call (Unsure, UnsureAll): a call no prompt approves, until its Stop. A
// Claude that starts, or resumes a conversation, forgets what was seen
// (Restarted). CallsInFlight is what caller.Decide reads; ForgetCalls
// keeps each agent's latest end, which dates its calls (InFlight.Since),
// and forgets an ended agent's.
package turn
