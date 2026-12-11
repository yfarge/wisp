// Package view is the read composer: it brings several domains' data together into one view of each task, which every UI shows.
//
// Facts holds what the database, tmux, git and the files said, in each domain's own types and keyed by its ids. Assemble turns Facts into an Item per task, sorted as the picker sorts them, with no I/O. Item and its rows (WindowRow, RepoRow, SetupRow, AgentRow) hold only Go's built-in types and time.Time, tagged for JSON, and every derived value is a field, so no UI computes a rule.
//
// Each rule an Item shows stays with the domain that owns it, and Assemble is its only caller for display: task.Archived, task.Dormant over every worktree's activity and commit, and task.Join for a worktree's address; worktree.IsWorktree, read into Facts.OnDisk, for a worktree that is gone; ports.Block; runs.StateFrom, StaleFrom, WantsRerun and WindowName for setup; and status.Before, MostUrgent and Rank for agents and attention. An agent shows only while its task's session runs, and its window is named from any running session's windows. A fact keyed by a task or worktree with no row is ignored, and so is a parent id that names no task.
package view
