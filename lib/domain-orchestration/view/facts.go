package view

import (
	"time"

	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-setup/runs"
	"wisp/lib/domain-status/status"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
)

// Facts is everything a UI's rows are made from, read by Gather. It holds
// what the database, tmux, git and the files said, in each domain's own
// types and keyed by its ids (Decision 1). A fact keyed by a task or
// worktree with no row in Tasks or Worktrees is ignored.
//
// Runs are the unfinished workflow runs by task, read in readDB, and
// RunOwners whether each owned run's owner still runs, which Gather asks
// once per owner (Decision 8). A run with no owner has no entry.
type Facts struct {
	Tasks         map[task.ID]task.Task
	Members       map[task.ID][]worktree.ID
	Worktrees     map[worktree.ID]worktree.Worktree
	OnDisk        map[worktree.ID]bool      // worktree.IsWorktree
	OldLayout     map[worktree.ID]bool      // task.InOldLayout
	Branches      map[worktree.ID]string    // worktree.Branch
	LastCommit    map[worktree.ID]time.Time // only for tasks whose session isn't running
	Sessions      map[task.ID]session.Session
	Running       map[string][]session.RunningWindow // session.Running: by tmux name
	Ports         map[task.ID]int                    // ports.Numbers
	Setup         map[worktree.ID]runs.Probe
	Panes         map[task.ID][]*status.Pane // status.Reporting, by the pane's session id
	Conversations map[agent.ID]agent.Info
	Runs          map[task.ID]run.Run // run.Unfinished: running, undoing or parked
	RunOwners     map[run.ID]bool     // process.Alive of each run's owner; true when it can't tell
}
