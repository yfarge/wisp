// Package actor is who is running a command: the user or an agent.
package actor

import "slices"

// Actor is who did something: Kind "user" or "agent". When the command ran
// in a pane of a wisp session, TaskID is that session's task (its qid) and
// Task its name (the session's tmux_name), and Pane is the pane's id
// (@ws_pane), when wisp tagged it. Scope is what an agent may act on; it
// is never stored.
type Actor struct {
	Kind, Task, TaskID, Pane string
	Scope                    Scope `json:"-"`
}

// Actor kinds.
const (
	User  = "user"
	Agent = "agent"
)

// Scope is the tasks and worktrees an agent may act on: its own task, the
// sub tasks under it, and their worktrees. Both hold ids. Every caller
// names a target's task, so only the outside_scope condition reads
// Worktrees, and only for a target that names a worktree and no task.
type Scope struct{ Tasks, Worktrees []string }

// HasTask reports whether the task id is in the scope.
func (s Scope) HasTask(id string) bool { return slices.Contains(s.Tasks, id) }

// HasWorktree reports whether the worktree id is in the scope.
func (s Scope) HasWorktree(id string) bool { return slices.Contains(s.Worktrees, id) }
