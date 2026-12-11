// Package subtasks owns parent and sub tasks: who is under whom, read from the parent links task keeps. It computes an agent's scope, the task, its sub tasks and their worktrees; the policy checks an action against it. It writes nothing.
//
// A parent link can't form a cycle, but the walks here still stop on one: each task is listed once.
package subtasks
