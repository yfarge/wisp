package task

import (
	"strings"

	"wisp/lib/common/paths"
)

// Move is how wisp migrate moves a task from the old layout: the folder
// From goes to To, and the task, named Name, has Folder as its folder
// after. For a task, To is Folder. A lone worktree (Repo is its repo's
// name) becomes a task's one worktree: From is the worktree, To is
// Folder/<repo>, its agents go to the task folder, as a task's agents
// run there, and its other windows are named <repo>:<window>, as a task
// names them.
type Move struct {
	Name, From, To, Folder string
	Repo                   string
	// AgentWindow reports whether a window is an agent's, which keeps its
	// name and whose panes at the worktree go to the task folder.
	AgentWindow func(window string) bool
}

// Path is where a recorded path goes: agent is for an agent's folder,
// which goes to the task folder when it was the lone worktree itself.
func (m Move) Path(p string, agent bool) string {
	if agent && p == m.From && m.From != "" {
		return m.Folder
	}
	return paths.Moved(p, m.From, m.To)
}

// Window is a window's name after the move.
func (m Move) Window(name string) string {
	if m.Repo == "" || strings.Contains(name, ":") || (m.AgentWindow != nil && m.AgentWindow(name)) {
		return name
	}
	return m.Repo + ":" + name
}
