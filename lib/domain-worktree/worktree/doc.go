// Package worktree owns one checkout of a repo: path, branch, archived, adopted, missing, last activity, last commit and who added it.
//
// It owns the worktree table, and only this package writes it. Which task
// a worktree is in is recorded in task_member, by domain-task/members.
//
// Branch reads a worktree's branch from its files, without git, and
// LastCommit asks git for when its HEAD was committed. LastCommit runs git
// each time; callers that ask often cache it.
//
// Each worktree records who added it (added_by, read as AddedBy): the user,
// or an agent with the task it acted from and its pane. NULL, the zero
// AddedBy, means not known.
//
// The SQL is in queries.sql. sqlc turns it into internal/db; after editing
// queries.sql, run sqlc generate. codec.go reads a row into a Worktree,
// and writes added_by as JSON.
package worktree
