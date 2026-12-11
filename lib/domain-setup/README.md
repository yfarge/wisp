# domain-setup

What a task needs before its code runs.

Owns the task's port block, and each worktree's setup and teardown runs, their state and staleness.
A run in a setup window records the window's pane (`setup_run.pane_id`), which `domain-status` reads to find a setup window's run (`runs.LatestInPane` is the same read: status's "highest id" rule).
Removing a worktree deletes its runs through `runs.DeleteFor`, before the worktree row goes.
It stores the task's id without interpreting it.
A run names its worktree by `worktree.ID` and its setup window's pane by `pane.ID`; `setup_run.id` stays an integer.
Both tables run their statements through sqlc. Each folder holds `queries.sql` (read by sqlc), `internal/db` (generated, never edited) and `codec.go` (rows to values and back).
The port block is the `port_block` table, taken by runs.Begin at a task's first setup and freed when the task goes.
`ports.Number` and `ports.Numbers` read it; `ports.Block` is the one place a number becomes its ports (20000 + 10 × number, and the 9 after it).
Where setup stands is `runs.StateFrom` (not run, succeeded, failed, running or died), and staleness is `runs.StaleFrom`; both are pure, over what was read (`runs.Probe`).
`runs.StateOf` and `runs.Stale` read one worktree and call them; `runs.LatestFor` and `runs.LatestSuccessFor` read many worktrees' runs at once.
`runs.Locked` reports whether a process holds a worktree's setup lock; `State.Failed` is failed or died.
`runs.WantsRerun` is whether you'd rerun a worktree's setup: it failed, died or went stale, and isn't running. `runs.NeedsRerun`, for resume and restore, ignores staleness.
`runs.WindowName` names the setup window: `<repo>:setup` in a task, `setup` in the old layout.
It does not own the scripts themselves (repo does) and does not decide when to run them (orchestration does).

## Dependency diagram

```mermaid
%%dep
graph TD
  subgraph " "
  config
  ports
  runs --> ports
  end
```
