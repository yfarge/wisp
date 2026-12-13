// Package agent owns the agent table: a line of work run by a harness in a pane. It holds the agent's harness, task and pane, its resume command and restore state, when it started and ended, and the decision to resume it or start it fresh on restore. It also owns the agent's token hash: SetTokenHash stores it, and ByID reads an agent with it.
//
// Callers still name an agent by its pane: Current is the pane's open agent, and Start applies the design's rules for when a start in a pane keeps its agent and when it begins a new one. records.go reads and writes the table; agent.go holds the restore rules. service.go holds MoveResumeDirsIn, the service migrate and rename call to move the agents' resume folders, checking task/migrate or task/rename by the why it takes.
package agent
