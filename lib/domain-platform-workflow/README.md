# domain-platform-workflow

The workflow engine, Temporal's names without replay.

Owns runs, activities, the pivot, resuming, and one run per task (`lock`).
It knows nothing of what the workflows do; orchestration defines them.

## Dependency diagram

```mermaid
%%dep
graph TD
  subgraph " "
  activity
  lock
  run --> activity
  end
```
