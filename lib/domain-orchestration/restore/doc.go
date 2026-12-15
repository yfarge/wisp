// Package restore plans wisp resume --all, which brings back the
// sessions tmux lost (PlanOf): the tasks whose session ran when the last
// tmux server died and doesn't run now (Restorable), most recently active
// first, and why each other one is skipped (errs.Line): its worktree is
// gone, a parked or live run holds it, or it is in the old layout. It has
// no workflow of its own: the command starts one resume run for each task
// in the plan, so a Ctrl-C finishes the task in hand and stops.
package restore
