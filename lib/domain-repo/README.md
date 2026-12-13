# domain-repo

The repos you work on.

Owns a repo's identity (remote URL), short name, main checkout and windows, each repo's `setup` and `teardown` scripts, and its Claude settings as the router reads them (`permissions`): which repos a tool call is about, the hooks that take it and what the permission rules decide (`permissions.Route`), which wispd answers the router with.
Repos are found on disk as today. `repo.Find` finds the repo a name means for wisp add: the repo of the folder you are in, one of the task's, or one under your repos folder, in that order, and says which repos there are when none matches.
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
