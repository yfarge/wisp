# domain-setup

What a task needs before its code runs.

Owns the task's port block, and each worktree's setup and teardown runs, their state and staleness.
A run in a setup window records the window's pane (`setup_run.pane_id`), which `domain-status` reads to find a setup window's run.
It stores the task's id without interpreting it.
Until the schema split, the port block is the task table's number column, assigned by runs.Begin.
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
