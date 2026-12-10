// Package worktree owns one checkout of a repo: path, branch, archived, adopted, missing, last activity and last commit.
//
// It owns the worktree table, and only this package writes it. Which task
// a worktree is in is recorded in task_member, by domain-task/members.
// Until migration 15 drops worktree.task_id, Insert still writes that
// column from its legacyTaskID.
package worktree
