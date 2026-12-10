# domain-orchestration

Only coordination: the workflows behind each command, and the read composer.

Owns the workflows behind add, archive, remove, rename, restore, resume, migrate and prune, each with a pivot, and `view`, the read composer.
It is the only code that changes several domains at once. `prune` reuses archive and remove.
It owns no data of its own and no tables.

## Dependency diagram

```mermaid
%%dep
graph TD
  subgraph " "
  add
  archive
  migrate
  prune --> archive
  prune --> remove
  remove
  rename
  restore
  resume
  view
  end
```
