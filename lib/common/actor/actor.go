// Package actor is who is running a command: the user or an agent.
package actor

// Actor is who did something: Kind "user" or "agent". When the command ran
// in a pane of a wisp session, TaskID is that session's task (its qid) and
// Task its name (the session's tmux_name), and Pane is the pane's id
// (@ws_pane), when wisp tagged it.
type Actor struct{ Kind, Task, TaskID, Pane string }

// Actor kinds.
const (
	User  = "user"
	Agent = "agent"
)

// Scope is the tasks and worktrees an agent may act on: its own task, the
// sub tasks under it, and their worktrees. Both hold ids.
type Scope struct{ Tasks, Worktrees []string }
