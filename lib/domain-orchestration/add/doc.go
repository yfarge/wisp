// Package add is the workflow behind wisp add (Decision 18): it records a
// task's worktrees (and the task, when new, with its session row), makes
// its folder, checks out each repo's worktree, records the events, writes
// the brief, the outcome line and the task's Claude settings, brings your
// stopped task back or keeps an agent's add to one stopped, records each
// repo's setup run, and opens the windows and setup windows. A settings
// file it can't write is a warning, and the add goes on without it.
//
// It has no pivot: until it completes, a failure or a cancel undoes it, in
// reverse. Each undo checks before it removes anything, and parks the run
// when it finds your work, such as a worktree with changes or commits or a
// brief or settings file you edited, or when it can't tell what a failed
// activity left; the park names the ways out. A worktree it removes goes
// into the trash. Plan lays out a run's steps from its Input; Workflow is the
// registered workflow, with the Steps that stay in wisp's command until the
// daemon (Decision 16). ResultOf reads a completed run's Result: each
// repo's setup run, and whether an agent's add kept its stopped task
// stopped, with the new worktrees archived.
package add
