# domain-task

The unit of work.

Owns a task's name, folder, outcome line and brief, which worktrees belong to it, its parent and sub tasks, and whether it is ready to remove (`wisp done`).
`members` holds which worktrees belong to which task. `subtasks` holds parent and sub tasks, and whether a task is in an agent's scope.
Whether a task is archived is derived from its worktrees. It does not run setup and does not own worktrees' contents.

## Dependency diagram

```mermaid
%%dep
graph TD
  subgraph " "
  config
  members --> task
  subtasks --> task
  task
  end
```
