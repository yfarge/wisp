// Package remove is the workflow behind wisp remove (Decision 19), which
// wispd runs: it runs each worktree's teardown, stops the task's session
// (or closes the repos' windows when the task stays), moves each worktree
// into the trash, makes git forget it, and deletes its branch when asked
// and its setup logs; when the task goes, it stops the task's servers and
// deletes its folder; it asks wispd for a purge; and last, it deletes the
// records with the events.
//
// Its pivot is the first trash. Until then a failure or a cancel undoes
// it, in reverse: the session, or the repos' windows, come back, and
// every worktree is where it was. Teardown can't be undone, and its undo
// says so. A failure after the pivot parks the run, for a resume to
// finish. Prepare is wisp remove's checks and plan, as the request's
// caller; Plan lays out a run's steps from its Input; Workflow is the
// registered workflow, its steps working with Deps.
package remove
