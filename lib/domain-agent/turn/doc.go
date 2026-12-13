// Package turn will turn harness events into facts about an agent's turns: started, waiting on you, ended and compacted.
// It owns the hook_inbox table, the ids of the hook envelopes wispd has applied, whose statements are in queries.sql.
package turn
