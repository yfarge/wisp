# domain-worktree

A git checkout of a repo.

Owns the `worktree` table: a worktree's path, branch, archived and adopted flags, missing state, last activity and last commit, and the trash of removed worktrees waiting to be purged.
It knows nothing of tasks: which task a worktree is in is recorded in `task_member`, by `domain-task/members`.

## Dependency diagram

```mermaid
%%dep
graph TD
  subgraph " "
  config
  trash --> worktree
  worktree
  end
```
