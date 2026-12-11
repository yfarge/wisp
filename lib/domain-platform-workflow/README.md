# domain-platform-workflow

The workflow engine, Temporal's names without replay.

Owns runs, activities, the pivot, resuming, and one run per task (`lock`).
It knows nothing of what the workflows do; orchestration defines them.

Migration 19 adds its three tables. Each has one owner folder, with its own `queries.sql`, `internal/db` (sqlc's, never edited) and `codec.go`:

- `run/` owns `workflow_run`: a run's workflow and version, its task (`task_id`, a plain qid with no foreign key, so the run outlives its task, and the task's name when it started), its input, its caller (the actor's JSON, without its scope), its environment (without secret-named variables; the engine sets it NULL when the run ends), its state (`running`, `undoing`, `parked`, `completed`, `cancelled`, `failed`), its pivot, why it parked, its owner (pid and start time) and its epoch. `run.Insert` writes a run and its activities; `Get`, `Find` (a qid or a display id), `Unfinished` (by task id) and `List` read them with their activities; `Sweep` deletes runs that ended more than 30 days ago; `Checkpoint` moves `updated_at` only while the run's epoch is the one given, and says whether it did.
- `activity/` owns `workflow_activity`: a run's whole plan, one row per activity by seq, each with its kind (`local`, `checked`, `unchecked`), args, state (`pending`, `started`, `done`, `failed`, `undone`, `skipped`), attempts, output, error and times. Its queries touch only this table: `Set` writes one row without checking the epoch, so it takes only a transaction, and the engine calls it only through one helper that runs `run.Checkpoint` first in the same transaction. `def.go` holds `Def`, what a registered activity is (its kind, `Do`, `Probe`, `Undo`, best effort, limit), and `Call`, what it gets.
- `lock/` owns `workflow_lock`: a task's qid, held by one run at most, and a run holds one key at most. `Take` says which run holds a key it couldn't take; `Release` frees a run's key.

Deleting a run deletes its activities and its lock.

## The engine

`run.Engine` executes runs (`run/engine.go`); `run.Registry` holds the workflows this build has, by name and version.

- `Start` writes the run, its whole plan (every step `pending`) and its lock in one transaction, as the caller in the context, unowned. It refuses a context with no caller (`check.ErrNoCaller`). A held lock is a `*BusyError` (`conflict`), saying whether the holder is interrupted, or a `*ParkedError` when the holder is parked.
- The environment is stored without secret-named variables: names holding TOKEN, KEY, SECRET, PASSWORD, PASSPHRASE, CREDENTIAL or AUTH, in any case (`Storable`), and without the test failpoint. A process that resumes the run takes those from its own environment (`ResumeEnv`). A run with no stored environment resumes with the resuming process's own, less `CLAUDECODE`.
- `Execute` claims the run by compare-and-set on its epoch. It may claim an unowned run, or one whose owner has stopped (`process.Alive`: the same pid with the same start time). When `ps` can't tell, the owner counts as live and the claim is a `conflict` to try again. Every later write carries the epoch; one that changes no row stops the engine with `ErrLostClaim`.
- Each activity runs as the run's caller, with its scope worked out again (`Options.Scope`), and with the run's id in the context for `log.RecordIn`. A run that makes its task has that task in scope from the start.
- A local activity runs in the transaction its checkpoint commits in. A checked or unchecked one is committed `started` first. On resume a started checked activity is probed: happened marks it done, not happened runs it, unknown parks the run. A started unchecked one runs again, and says so.
- A local or checked activity whose error has no code is tried 3 times in all, after 500 ms and 2 s, with a line each. A coded failure, and any unchecked activity's, fails at once. A best-effort failure is a warning, and the activity counts as done.
- A run whose version this build hasn't parks. A parked run keeps its lock and has no owner.
- At an end state the engine, in one transaction, sets `ended_at`, clears `env` and the owner, releases the lock and deletes runs that ended more than 30 days ago.
- `Options.Fail` is a failpoint tests set; a build with `-tags wisptest` maps `WISP_FAIL_ACTIVITY=<workflow>/<activity>=<fail|conflict|pause>` onto it.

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
