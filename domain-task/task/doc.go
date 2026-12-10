// Package task owns a task's name, folder, one tmux session and port number (the tasks table), and holds its worktrees. It is the model of work in wisp.db.
//
// A worktree is identified by repo plus name (backend/ENG-3794), with a stable id behind it, and points at the task it belongs to.
// The worktree rows in Worktree move to domain-worktree with sqlc.
package task
