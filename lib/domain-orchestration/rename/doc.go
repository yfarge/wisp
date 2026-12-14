// Package rename is the workflow behind wisp rename: it renames a
// stopped task. It moves the task's folder beside where it is, under the
// new name, tells git where each worktree is now, and renames its
// records with the task_renamed event: its worktrees, its name and
// folder, its session, its snapshot's pane folders and its agents'
// resume folders. Then it renames each branch wisp rename --branch asked
// for, links Claude's folders for the task's conversations, and runs the
// after-worktree-rename hooks.
//
// wispd runs it. Prepare is wisp rename's checks and plan, as the
// request's caller, in its folder and with its environment: what the ref
// names (a task is renamed whole), task/rename, a run that holds the
// task, that the session is stopped, and every collision at once, before
// it plans (Plan). A branch --branch keeps is a line Prepare says, with
// the collisions too when it refuses; a branch step's args name its repo, and every step
// reads the run's Input. The records are the pivot. Until they are
// renamed a failure or a cancel undoes the run: the folder goes back and
// git is told. The steps after it are best effort: a failure is a
// warning, as it always was. Workflow is the registered workflow, working
// with Deps; its Completed says how to bring the task back.
package rename
