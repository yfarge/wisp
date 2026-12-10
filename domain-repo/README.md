# domain-repo

The repos you work on.

Owns a repo's identity (remote URL), short name, main checkout and windows, each repo's `setup` and `teardown` scripts, and its Claude permission rules (for the router).
Repos are found on disk as today.
It does not own worktrees of a repo.

## Dependency diagram

```mermaid
%%dep
graph TD
  subgraph " "
  config
  permissions --> repo
  repo
  scripts --> repo
  end
```
