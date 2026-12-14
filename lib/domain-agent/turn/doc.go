// Package turn records an agent's turns as events: turn.started when you
// send it a message and turn.ended when it stops or fails, as of its
// hook's time.
// It owns the hook_inbox table, the ids of the hook envelopes wispd has
// applied, whose statements are in queries.sql: Claim puts an envelope's
// id in with what it changed, so each envelope applies once. It keeps an
// id for InboxKeep, a week; wispd drops an older envelope unapplied, and
// its events chore deletes older ids (Forget), and the tool calls that
// ended or timed out more than CallsKeep, a day, before (ForgetCalls).
package turn
