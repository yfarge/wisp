// Package migrate is the workflow behind wisp migrate (Decision 20): it
// moves one task of the old layout, a lone worktree or a task folder,
// into the tasks folder. It stops the task's session, moves its folder,
// tells git where each worktree is now, links Claude's folders for its
// conversations, moves its records with the migrated event, writes its
// settings, and starts its session again.
//
// Every run plans the same seven steps (Plan), with no args: each reads
// the run's Input and works out where the task goes from its records
// (Place), which move only at records, the pivot. Until then a failure or
// a cancel undoes it: the folder goes back, git is told, and the session
// starts again where it was. A failure after it parks the run, for a
// resume to finish. Workflow is the registered workflow, with the Config
// every run reads and the Steps that stay in wisp's command until the
// daemon (Decision 16).
package migrate
