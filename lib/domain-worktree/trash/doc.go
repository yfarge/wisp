// Package trash owns removed worktrees waiting to be purged.
//
// Trash moves a folder into a trash, which is instant on the same disk,
// and makes git forget the worktree; Purge deletes what's in a trash.
//
// service.go holds what wisp remove calls. Worktree checks the policy as
// the caller ctx carries (worktree/remove, and worktree/force-remove when
// forced or letting unpushed commits through), checks the worktree's unsaved work again unless forced, then
// trashes it, or removes it with git where the trash refuses. EntriesOf
// finds the entries Worktree names for a worktree, for wisp remove's
// listeners. StartPurge starts a purge when a trash holds anything.
package trash
