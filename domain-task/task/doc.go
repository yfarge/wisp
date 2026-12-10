// Package task owns a task's name and folder, and holds its worktrees. It is the model of work in wisp.db. Today's tasks row also carries the tmux session (domain-session) and the port number (domain-setup/ports); they split out with the schema.
//
// A worktree is identified by repo plus name (backend/ENG-3794), with a stable id behind it, and points at the task it belongs to.
// The worktree rows in Worktree move to domain-worktree/worktree with sqlc, and the task link to domain-task/members.
//
// Rename and Migrate write only the task's own records, in the caller's transaction. The rename and migrate commands move the snapshot's pane folders (session.MoveSnapshotDirs) and each agent's resume folder (agent.MoveResumeDirs) in that same transaction.
package task
