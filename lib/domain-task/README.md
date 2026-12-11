# domain-task

The unit of work.

Its id is a qid (`task.id`), with the 8-character display id beside it (`task.display_id`); `task_member` and every table that names a task hold the qid.
Owns a task's name, folder, outcome line and brief, which worktrees belong to it, its parent (`parent_id`, the task an agent started it from; NULL for none, and set to NULL when the parent is removed) and sub tasks, and whether it is ready to remove (`wisp done`).
`members` holds which worktrees belong to which task, in the `task_member` table (a worktree is in one task). `subtasks` reads the `parent_id` links: a task's sub tasks and descendants, and whether a task is in an agent's scope.
Whether a worktree is in a task is derived too: its task's folder isn't its path, and a worktree with no `task_member` row is in no task. Whether a task is archived is derived from its worktrees (`task.Archived`: it has worktrees and every one is), and whether a worktree is in the old layout from its path (`task.InOldLayout`: outside the tasks folder, both judged by `paths.Real`). It does not run setup and does not own worktrees' contents.
`skills` keeps the task folder's `.claude/skills`: a relative link `<task>/.claude/skills/<name>` → `../../<repo>/.claude/skills/<name>` for each skill in the task's worktrees, since Claude Code finds skills only in the folder its session starts in (the task's) and that folder's parents. `skills.Reconcile` makes the missing links, points a wrong one at the right skill and removes those whose repo or skill is gone, and touches nothing else there: its links are exactly the ones it writes, named as their skill, into one of the task's worktrees or a folder that's gone. It writes nothing when `.claude` or `.claude/skills` is a link. What it skips (a clash, or something else at a name) is apart from what failed, so the caller says it only when something changed. Of two repos with a skill of one name, the one already linked stays, else the one that joined the task first. It reads only the filesystem; `wisp add`, `resume`, `migrate`, `remove` (of one repo) and `install-hooks` (for every task) call it. `skills.Unlink` removes only wisp's links, and `.claude/skills` when that leaves it empty, so the undo of a new task's add can remove the task's folder; it too writes nothing through a linked folder.

The services wisp's add and remove call are in `task/service.go`. Each checks the policy first, as the caller the context carries (`actor.With`), and refuses with no caller (`check.ErrNoCaller`):
- `CreateRecords` writes an add's records in the caller's transaction: the task when new (with the id the plan gave it, and its parent), the worktrees (with their planned ids, added by the caller) and their members. It checks `task/create`, which the policy file doesn't list, for a new task, and `task/add-repo` on `NewRecords.Checked` to join one. The add's run locks the task it planned, so a task of that name made or replaced since, or a taken worktree name, is a conflict for any caller. The new task's session is `session.CreateRecord`'s, in the same transaction.
- `DeleteRecords` undoes it, and removes a worktree's records for `wisp remove`: the worktrees' members and rows (`worktree.DeleteRecord`), checking `worktree/remove` on each as its record says who added it (so an agent may undo its own add to its own task), and the task too when asked, checking `task/remove`. A task that has other worktrees is a conflict.
- `MakeFolder` (`task/create`) makes a task's folder and says whether it was there; `RemoveFolderIfEmpty` (`task/remove`) removes it when it holds nothing. `RemoveFolder` (`task/remove`) deletes a task's folder once its last worktree went, but when it holds a git checkout, or another record's worktree, only its `.claude` and empty folders go; a folder outside the root it is given (the tasks folder or the old root) is left where it is.
- `SetAboutIn` (`task/set-about`) sets the outcome line in the caller's transaction and gives the old one; `RestoreAboutIn` (`task/set-about`) sets it back only while it is still the line that replaced it; `SetArchivedIn` (`task/archive`) archives every worktree of a task, or brings them back. `SetAddedArchivedIn` (`task/add-repo`) archives only the worktrees an add has just added, or brings them back: an agent's add to its own stopped, archived task keeps the task archived, though the agent may not archive a task. Each must be the task's, added by the caller's task.

`CreateRecords` writes what `wisp add` records, in the caller's transaction: the task when it is new, and the worktrees and their `members` rows; the add writes the new task's session in that same transaction. `Create`, `Delete`, `Rename` and `Migrate` write only the `task` row, in the caller's transaction. The commands that call them write the worktree rows (`domain-worktree/worktree`), the task link (`members`), and the task's session (`session.Create`, `Delete`, `Rename`), its snapshot's pane folders (`snapshot.MoveDirs`) and each agent's resume folder (`agent.MoveResumeDirs`) in that same transaction. `task.Worktree` is a worktree's row together with its task's, read through `members` or made by `task.Join` from rows a caller already read; it carries who added the worktree (`AddedBy`) both ways.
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
  skills
  subtasks --> members
  subtasks --> task
  task --> members
  end
```
