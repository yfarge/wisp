// Package worktree owns one checkout of a repo: path, branch, archived, adopted, missing, last activity and last commit.
//
// It owns the worktree table, and only this package writes it. Which task
// a worktree is in is recorded in task_member, by domain-task/members.
//
// The SQL is in queries.sql. sqlc turns it into internal/db; after editing
// queries.sql, run sqlc generate. codec.go reads a row into a Worktree.
package worktree
