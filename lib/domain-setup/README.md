# domain-setup

What a task needs before its code runs.

Owns the task's port block, and each worktree's setup and teardown runs, their state and staleness.
A run in a setup window records the window's pane (`setup_run.pane_id`), which `domain-status` reads to find a setup window's run (`runs.LatestInPane` is the same read: status's "highest id" rule).
Removing a worktree deletes its runs through `runs.DeleteFor`, before the worktree row goes.
It stores the task's id without interpreting it.
A run names its worktree by `worktree.ID` and its setup window's pane by `pane.ID`; `setup_run.id` stays an integer.
Both tables run their statements through sqlc. Each folder holds `queries.sql` (read by sqlc), `internal/db` (generated, never edited) and `codec.go` (rows to values and back).
The port block is the `port_block` table, taken by runs.Begin at a task's first setup and freed when the task goes.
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
