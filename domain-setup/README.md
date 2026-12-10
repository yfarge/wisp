# domain-setup

What a task needs before its code runs.

Owns the task's port block, and each worktree's setup and teardown runs, their state and staleness.
It stores the task's id without interpreting it.
Until the schema split, the port block is the tasks table's number column, assigned by runs.Begin.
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
