# domain-task

The unit of work.

Its id is a qid (`task.id`), with the 8-character display id beside it (`task.display_id`); `task_member` and every table that names a task hold the qid.
Owns a task's name, folder, outcome line and brief, which worktrees belong to it, its parent (`parent_id`, the task an agent started it from; NULL for none, and set to NULL when the parent is removed) and sub tasks, and whether it is ready to remove (`wisp done`).
`members` holds which worktrees belong to which task, in the `task_member` table (a worktree is in one task). `subtasks` reads the `parent_id` links: a task's sub tasks and descendants, and whether a task is in an agent's scope.
Whether a worktree is in a task is derived too: its task's folder isn't its path, and a worktree with no `task_member` row is in no task. Whether a task is archived is derived from its worktrees (`task.Archived`: it has worktrees and every one is), and whether a worktree is in the old layout from its path (`task.InOldLayout`: outside the tasks folder, both judged by `paths.Real`). It does not run setup and does not own worktrees' contents.

`Create`, `CreateInTask`, `Delete`, `Rename` and `Migrate` write only the `task` row, in the caller's transaction. The commands that call them write the worktree rows (`domain-worktree/worktree`), the task link (`members`), and the task's session (`session.Create`, `Delete`, `Rename`), its snapshot's pane folders (`snapshot.MoveDirs`) and each agent's resume folder (`agent.MoveResumeDirs`) in that same transaction. `task.Worktree` is a worktree's row together with its task's, read through `members` or made by `task.Join` from rows a caller already read; it carries who added the worktree (`AddedBy`) both ways.
A task is named by `task.ID`, a task qid; `members` takes the task's qid and `worktree.ID`, and `task.Worktree`'s `ID` and `TaskID` are typed.
Both tables run their statements through sqlc. Each folder holds `queries.sql` (read by sqlc), `internal/db` (generated, never edited) and `codec.go` (rows to values and back). `task` reads only the `task` table: a task's number is ports' (`ports.Number`), not part of `task.Task`. The `task` row holds only the task's own columns. Its tmux session and snapshot are in domain-session, and its port block in domain-setup/ports, each keyed by the task's id.
What it offers the composer (`domain-orchestration/view`): `task.All` and `members.All`, read in the composer's transaction, give every task and which worktrees are in it; `task.InOldLayout` is read per worktree; and `view.Assemble` calls `task.Archived`, `task.Dormant` (over every worktree's activity and last commit, archived ones included) and `task.Join` for a worktree's address. Nothing else calls `Archived` or `Dormant` for display.

## Dependency diagram

```mermaid
%%dep
graph TD
  subgraph " "
  config
  members
  subtasks --> members
  subtasks --> task
  task --> members
  end
```
