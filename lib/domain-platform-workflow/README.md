# domain-platform-workflow

The workflow engine, Temporal's names without replay.

Owns runs, activities, the pivot, resuming, and one run per task (`lock`).
It knows nothing of what the workflows do; orchestration defines them.

Migration 19 adds its three tables. Each has one owner folder, with its own `queries.sql`, `internal/db` (sqlc's, never edited) and `codec.go`:

- `run/` owns `workflow_run`: a run's workflow and version, its task (`task_id`, a plain qid with no foreign key, so the run outlives its task, and the task's name when it started), its input, its caller (the actor's JSON, without its scope), its environment (NULL once ended), its state (`running`, `undoing`, `parked`, `completed`, `cancelled`, `failed`), its pivot, why it parked, its owner (pid and start time) and its epoch. `run.Insert` writes a run and its activities; `Get`, `Find` (a qid or a display id), `Unfinished` (by task id) and `List` read them with their activities; `Sweep` deletes runs that ended more than 30 days ago; `Checkpoint` moves `updated_at` only while the run's epoch is the one given, and says whether it did.
- `activity/` owns `workflow_activity`: a run's whole plan, one row per activity by seq, each with its kind (`local`, `checked`, `unchecked`), args, state (`pending`, `started`, `done`, `failed`, `undone`, `skipped`), attempts, output, error and times. Its queries touch only this table: `Set` writes one row without checking the epoch, so the engine calls it only after `run.Checkpoint` in the same transaction.
- `lock/` owns `workflow_lock`: a task's qid, held by one run at most, and a run holds one key at most. `Take` says which run holds a key it couldn't take; `Release` frees a run's key.

Deleting a run deletes its activities and its lock. The engine that executes runs comes next.

## Dependency diagram

```mermaid
%%dep
graph TD
  subgraph " "
  activity
  lock
  run --> activity
  run --> lock
  end
```
