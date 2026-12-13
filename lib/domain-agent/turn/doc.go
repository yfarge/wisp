// Package turn records an agent's turns as events: turn.started when you
// send it a message and turn.ended when it stops or fails, as of its
// hook's time.
// It owns the hook_inbox table, the ids of the hook envelopes wispd has
// applied, whose statements are in queries.sql: Claim puts an envelope's
// id in with what it changed, so each envelope applies once.
package turn
