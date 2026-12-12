// Package remove is the workflow behind wisp remove (Decision 19): it runs
// each worktree's teardown, stops the task's session (or closes the repos'
// windows when the task stays), moves each worktree into the trash, makes
// git forget it, and deletes its branch when asked and its setup logs;
// when the task goes, it stops the task's servers and deletes its folder;
// it starts the purge; and last, it deletes the records with the events.
//
// Its pivot is the first trash. Until then a failure or a cancel undoes
// it, in reverse: the session, or the repos' windows, come back, and
// every worktree is where it was. Teardown can't be undone, and its undo
// says so. A failure after the pivot parks the run, for a resume to
// finish. Plan lays out a run's steps from its Input; Workflow is the
// registered workflow, with the Steps that stay in wisp's command until
// the daemon (Decision 16).
package remove
