# domain-platform-workflow

The workflow engine, Temporal's names without replay.

Owns runs, activities, the pivot, resuming, and one run per task (`lock`).
It knows nothing of what the workflows do; orchestration defines them.

Migration 19 adds its three tables. Each has one owner folder, with its own `queries.sql`, `internal/db` (sqlc's, never edited) and `codec.go`:

- `run/` owns `workflow_run`: a run's workflow and version, its task (`task_id`, a plain qid with no foreign key, so the run outlives its task, and the task's name when it started), its input, its caller (the actor's JSON, without its scope), its environment (without secret-named variables; the engine sets it NULL when the run ends), its state (`running`, `undoing`, `parked`, `completed`, `cancelled`, `failed`), its pivot, why it parked and the activity it parked at (`parked_seq`), whether it has started undoing (`undo`, which a park keeps), its owner (pid and start time) and its epoch. `run.Insert` writes a run and its activities; `Get`, `Find` (a qid or a display id), `Unfinished` (by task id) and `List` read them with their activities; `Sweep` deletes runs that ended more than 30 days ago; `Checkpoint` moves `updated_at` only while the run's epoch is the one given, and says whether it did.
- `activity/` owns `workflow_activity`: a run's whole plan, one row per activity by seq, each with its kind (`local`, `checked`, `unchecked`), args, state (`pending`, `started`, `done`, `failed`, `undone`, `skipped`), attempts, output, error and times. Its queries touch only this table: `Set` writes one row without checking the epoch, so it takes only a transaction, and the engine calls it only through one helper that runs `run.Checkpoint` first in the same transaction. `def.go` holds `Def`, what a registered activity is (its kind, `Do`, `Probe`, `Undo`, best effort, limit), and `Call`, what it gets.
- `lock/` owns `workflow_lock`: a task's qid, held by one run at most, and a run holds one key at most. `Take` says which run holds a key it couldn't take; `Release` frees a run's key.

Deleting a run deletes its activities and its lock.

## The engine

`run.Engine` executes runs (`run/engine.go`); `run.Registry` holds the workflows this build has, by name and version.

- `Start` writes the run, its whole plan (every step `pending`) and its lock in one transaction, as the caller in the context, owned by the starting process (`Options.Self`), so a run that has just started never reads as interrupted. It refuses a context with no caller (`check.ErrNoCaller`), and an engine without its own pid and start time. A held lock is a `*BusyError` (`conflict`), saying whether the holder is interrupted, or a `*ParkedError` when the holder is parked.
- The environment is stored without secret-named variables: names holding TOKEN, KEY, SECRET, PASSWORD, PASSPHRASE, CREDENTIAL or AUTH, in any case (`Storable`), and without the test failpoint. A process that resumes the run takes those from its own environment (`ResumeEnv`). A run with no stored environment resumes with the resuming process's own, less `CLAUDECODE`.
- `Execute` claims the run by compare-and-set on its epoch. It may claim an unowned run, one this process owns (as `Start` leaves it), or one whose owner has stopped (`process.Alive`: the same pid with the same start time). When `ps` can't tell, the owner counts as live and the claim is a `conflict` to try again. Every later write carries the epoch; one that changes no row stops the engine with `ErrLostClaim`.
- Each activity runs as the run's caller, with its scope worked out again (`Options.Scope`), and with the run's id in the context for `log.RecordIn`. A run that makes its task has that task in scope from the start.
- A local activity runs in the transaction its checkpoint commits in. A checked or unchecked one is committed `started` first. On resume a started checked activity is probed: happened marks it done, not happened runs it, unknown parks the run. A started unchecked one runs again, and says so.
- A local or checked activity whose error has no code is tried 3 times in all, after 500 ms and 2 s, with a line each. A coded failure, and any unchecked activity's, fails at once. A best-effort failure is a warning, and the activity counts as done.
- **The pivot and undo.** Before the pivot, or at it, a failure undoes the run: each done activity, in reverse, as the run's caller, and a started checked one only if its probe says it happened. The run ends `failed` with the activity's error, after `wisp: undid the <workflow> of <task> (run <display id>)` when something was undone. An activity with no `Undo` has nothing to undo and stays done. Each `Undo` checks first: a conflict (changed or unexpected state) parks the run with `undoing <activity> would lose work: <err>`, so undo never deletes your work. After the pivot a failure is tried again as usual, then parks the run with its error as the reason. A run with no pivot is undone on any failure.
- **Time limit.** After the pivot an activity runs under a deadline, `Def.Limit` or `Options.Limit` (10 minutes); past it the run parks with `ran past its <limit> limit`, without trying again. Scripts get the deadline through `scripts.RunContext`.
- **Signals.** `Execute` takes the process's signals; it says at once what it will do, and does it after the current activity. `Cancel` (the first Ctrl-C) before the pivot prints `wisp: cancelling: finishing <activity>, then undoing`, then undoes the run, which ends `cancelled` with an error in `ErrCancelled`'s chain (`cancelled: <workflow> of <task> undone`); at or after the pivot it prints `wisp: past the point of no return; finishing`. `Park` (the second) prints `wisp: stopping after <activity>; wisp workflow resume <id> goes on`, adding `, wisp workflow cancel <id> undoes it` before the pivot, and parks the run with `stopped by Ctrl-C`; during an undo it prints `wisp: stopping after undoing <activity>; wisp workflow resume <id> finishes the undo`. `Release` (SIGHUP, SIGTERM) leaves the run in its state with no owner (`ErrReleased`), so the next command finishes it.
- **From another process.** `RequestCancel` marks a running run to be cancelled; its owner sees it before each activity, and ignores it once the pivot has started, even one stored before (a run cut short at its pivot and resumed goes forward). The request's own write refuses a run whose pivot has started, so it can't race the owner starting it. The engine never undoes a run that may have passed its pivot: such an undo parks the run instead. Any other run is a conflict: a parked one says to cancel it with `wisp workflow cancel`, so a cancel that races a park isn't lost; an undoing one is being undone already; one past its pivot says how to finish it. Resuming a run parked going forward forgets a cancel asked before it parked. `CancelParked` undoes a parked or interrupted run, and is a conflict once it may have passed its pivot. `Abandon` ends a parked or interrupted run past its pivot as failed (`abandoned`) without undoing, and frees its lock; it checks `workflow/abandon` as the caller in its context, which refuses every agent, and before the pivot it is a conflict. `Release` leaves a run this process owns with no owner, epoch-checked, so another process may claim it: a hand-off releases the run before it spawns `wisp _run`. `Claimable` says whether this process could claim a run now: a conflict when it has ended or a live process runs it. A run interrupted while undoing, or parked while undoing (by a conflict, an unknown probe or Ctrl-C), goes on undoing when executed again or cancelled, never forward, and ends as it would have: `cancelled`, or `failed` with the error that started the undo. Claiming it keeps its cancel and its error.
- A run whose version this build hasn't parks. A parked run keeps its lock and has no owner. A claim never takes an ended run, and an engine without its own start time claims nothing.
- At an end state the engine, in one transaction, sets `ended_at`, clears `env` and the owner, releases the lock and deletes runs that ended more than 30 days ago.
- `Options.Fail` is a failpoint tests set; a build with `-tags wisptest` maps `WISP_FAIL_ACTIVITY=<workflow>/<activity>=<fail|conflict|pause>` onto it. `pause` writes `paused-<display id>` beside `wisp.db` and waits until a test removes it, for 20 s at most. It refuses a local activity, whose open transaction would hold the database's write lock while it waited.
- `Run.At` is the activity a run is at: where it parked (stored when it parks, so a run an undo parked names the activity whose undo parked it); undoing (or parked while undoing, with no stored activity), the last done or started one; else the first that isn't done. `ParkedError.Activity` is the same, for a message of its own (`wisp _run`'s in tmux); `wisp workflow list` and `show` print it. `RunTask` is the task id of the agent that started a run, the policy's `RunTask` fact.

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
