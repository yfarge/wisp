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
// resume to finish. Workflow is the registered workflow, working with
// Deps: the store, the Config every run reads, and what its steps call
// (steps.go). wispd's runner executes one of its runs at a time
// (OneAtATime), and a resume by hand meets stop's first check (Ready).
//
// wisp migrate plans from runs: a task's migrate cut short is its
// unfinished migrate run, and ProgressOf reads what that run has done
// (Progress): the name it moves the task under, whether its records
// moved, and whether it stopped the session. Migration 20 made such runs
// from the progress columns older builds kept (Decision 21).
//
// wispd plans wisp migrate (PlanMoves) and checks each task again just
// before its run (Prepare); wisp migrate is its client, and moves one
// task per request. A task's migrate run under way (Deps.Going: wispd
// has it, or a live process runs it) is never one cut short: Prepare
// follows it. Undoing lists the runs whose undo wispd finishes first,
// and MoveOldTrash moves the old trash into the trash.
//
// SaveOldLayout records a worktree of the old layout as a task of its own,
// with its session: task.Import and task.Adopt save through it, as wispd
// imports the old JSON records as it starts and as wisp import asks.
package migrate
