// Package members owns which worktrees belong to which task: the
// task_member table, and only this package writes it. A worktree is in one
// task. Neither key cascades: a task with members can't be deleted, nor a
// worktree with a member row, so a remove calls Remove first.
package members
