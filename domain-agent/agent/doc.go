// Package agent owns an agent's record in a pane: what wisp knows of its conversation (id, transcript, title, recap, last exchange), its resume command and restore state, and the decision to resume it or start it fresh on restore. It will also own the agent's pane id and token hash.
//
// The record is still columns of the pane table. records.go reads and writes them; agent.go holds the restore rules.
package agent
