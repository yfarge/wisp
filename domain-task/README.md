# domain-task

The unit of work.

Owns a task's name, folder, outcome line and brief, which worktrees belong to it, its parent and sub tasks, and whether it is ready to remove (`wisp done`).
`members` holds which worktrees belong to which task. `subtasks` holds parent and sub tasks, and whether a task is in an agent's scope.
Whether a task is archived is derived from its worktrees. It does not run setup and does not own worktrees' contents.

Today `Rename` and `Migrate` also move the snapshot's pane folders (session's) and each pane's resume folder (agent's) in their transaction. With the schema split these become calls to session and agent mutate functions that take the caller's transaction, made from the rename and migrate workflows. The worktree rows in `Worktree` move to `domain-worktree/worktree`, and the task link to `domain-task/members`. Today's `tasks` row also carries the tmux session (domain-session) and the port number (domain-setup/ports); they split out with the schema.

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
