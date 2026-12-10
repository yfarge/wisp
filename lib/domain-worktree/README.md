# domain-worktree

A git checkout of a repo.

Owns a worktree's path, branch, archived and adopted flags, missing state, last activity and last commit, and the trash of removed worktrees waiting to be purged.
It knows nothing of tasks.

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
