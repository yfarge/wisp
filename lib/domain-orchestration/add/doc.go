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
// into the trash. Once a repo's setup has started, the undo tears it down
// first, as wisp remove would (Decision 34); a teardown that fails parks
// the run.
//
// wispd runs it. Prepare is wisp add's checks and plan, as the request's
// caller in the caller's folder: it gives the run to start, the lines to
// say first and the session to attach to. A request that names no repos
// takes the repo of the caller's folder, found before the name is
// checked. Check is those two checks alone, which need no config: wispd
// makes them before it reads config.toml. Plan lays out a run's steps
// from its Input; Workflow is the registered workflow, working with Deps,
// and its Completed links the task's skills again and says what an
// agent's add made. ResultOf reads a completed run's Result: each repo's
// setup run, and whether an agent's add kept its stopped task stopped,
// with the new worktrees archived.
package add
