// Package runs runs a worktree's setup commands (pnpm install and the
// like), records each run in setup_run with a log and, for a run in a setup
// window, the window's pane, and answers whether setup needs rerunning or
// has gone stale.
//
// Where setup stands and whether it went stale are pure rules over what was
// read: StateFrom, StaleFrom and WantsRerun. StateOf reads one worktree
// and calls StateFrom; LatestFor and LatestSuccessFor read many worktrees'
// runs at once, and Probe holds what's read for one. Locked reports whether a
// process holds a worktree's setup lock; State.Failed is failed or died.
// WindowName names the setup window.
//
// Begin also gives the task its number (WISP_NUMBER) at its first setup,
// through ports. BeginIn is Begin in the caller's transaction, checking
// the policy as the caller ctx carries, and says whether it took the
// task's block; DeleteRun undoes it. As a worktree is removed, Teardown
// runs its teardown commands through scripts.RunContext, DeleteRunsFor
// deletes its runs in the caller's transaction, and RemoveLogFiles deletes
// the setup files LogFiles named while they were recorded; each checks
// worktree/remove on it (TeardownTarget). RunRenameHooks runs a renamed
// worktree's after-worktree-rename hooks the same way, with
// WISP_OLD_NAME, checking task/rename, and warns of one that fails.
// A run's id is a qid (ID); its seq orders runs by when they began, and
// the latest run is the one with the highest seq. Get reads one run, which
// wisp setup --run checks is its worktree's; ByDisplayID finds a run by
// its display id.
package runs
