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
// or an agent with the task it acted from, its pane and its agent id.
// NULL, the zero AddedBy, means not known.
//
// service.go holds the services wisp's add, remove and migrate call, each checking
// the policy first as the caller ctx carries: Record, Checkout (which says
// what it made, Made), its probe CheckedOut, and Uncheckout, which refuses
// a worktree with changes or commits, moves it out of the way with the
// discard its caller gives (the trash, for add's undo), and deletes only a
// branch Checkout made; and Forget, DeleteBranch and DeleteRecord, which check
// worktree/remove, Gone, the probe that a worktree's folder went, and
// Forgotten, the probe that git forgot it. Repair, for migrate and
// rename (task/migrate or task/rename, by the why it takes), tells git a
// worktree's folder moved; LinkedAt is its probe. link.go reads a
// worktree's link with git's record of it: SameWorktree tells whether a
// checkout at a new place is the worktree git registered at the old one.
// Insert keeps an id a worktree already has.
//
// unsaved.go counts a worktree's unsaved work (UnsavedIn) and holds
// remove's guard over it, RefuseUnsaved.
//
// The SQL is in queries.sql. sqlc turns it into internal/db; after editing
// queries.sql, run sqlc generate. codec.go reads a row into a Worktree,
// and writes added_by as JSON.
package worktree
