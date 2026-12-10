# domain-task

The unit of work.

Owns a task's name, folder, outcome line and brief, which worktrees belong to it, its parent and sub tasks, and whether it is ready to remove (`wisp done`).
`members` holds which worktrees belong to which task. `subtasks` holds parent and sub tasks, and whether a task is in an agent's scope.
Whether a worktree is in a task is derived too: its task's folder isn't its path. Whether a task is archived is derived from its worktrees. It does not run setup and does not own worktrees' contents.

`Rename` and `Migrate` write only the task's own records, in the caller's transaction. The rename and migrate commands rename the task's session (`session.Rename`), move its snapshot's pane folders (`snapshot.MoveDirs`) and each agent's resume folder (`agent.MoveResumeDirs`) in that same transaction. The worktree rows in `Worktree` move to `domain-worktree/worktree`, and the task link to `domain-task/members`. The `task` row holds only the task's own columns. Its tmux session and snapshot are in domain-session, and its port block in domain-setup/ports, each keyed by the task's id.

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
