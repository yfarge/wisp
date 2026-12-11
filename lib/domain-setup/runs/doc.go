// Package runs runs a worktree's setup commands (pnpm install and the
// like), records each run in setup_run with a log and, for a run in a setup
// window, the window's pane, and answers whether setup needs rerunning or
// has gone stale.
//
// Begin also gives the task its number (WISP_NUMBER) at its first setup,
// through ports. DeleteFor removes a worktree's runs when it is removed.
// Get reads one run, which wisp setup --run checks is its worktree's.
package runs
