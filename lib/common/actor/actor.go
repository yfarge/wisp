// Package actor is who is running a command: the user or an agent.
package actor

// Actor is who did something: Kind "user" or "agent", with the task and
// pane (@ws_pane) the command ran from, when it ran in a wisp pane. Task is
// the acting task's name (tmux_name), not its id.
type Actor struct{ Kind, Task, Pane string }

// Actor kinds.
const (
	User  = "user"
	Agent = "agent"
)

// Scope is the tasks and worktrees an agent may act on: its own task, the
// sub tasks under it, and their worktrees. Both hold ids.
type Scope struct{ Tasks, Worktrees []string }
