# Journals for resumable flows: what others record, and a design for wisp

Date: 2026-12-10. Read two Go durable execution libraries that can store their journal in SQLite (go-workflows, DBOS), the Temporal and Restate wire formats, three Go job queues (River, goqite, backlite), git's rebase state, dpkg's status journal and apt's check of it, Terraform's state handling, controller-runtime's reconcile contract, and the authors' own write-ups on sagas, the transactional outbox and idempotency keys. The goal is a journal that lets `wisp add`, `remove`, `migrate`, `rename` and `restore` finish, or be undone, after a crash or Ctrl-C.

Companion notes: [A map of wisp as it is today](2026-12-09-wisp-domain-map.md) and [Composing one row from several domains](2026-12-10-read-composition-in-go.md).

## Question

wisp's flows mix SQLite writes with effects a transaction can't undo: `git worktree add`, tmux sessions, folder moves, user hooks and setup scripts. Today `add` deletes its own rows by hand when a later step fails (`command/task.go:303-323`), and `migrate` keeps three progress columns on the task row (`store/schema.go:124-134`). The decision is made: flows that touch git or tmux go through a journal, in the spirit of a transactional outbox plus a durable workflow engine (outbox rows written in the same transaction as the change, and workflow activities that are retried and must be safe to repeat, with compensation only at rare edges after checking what actually happened).

What should the journal record, how should a flow resume or abort, what goes wrong in practice, and should wisp use a library or write its own?

## Terms

Each term is defined once here and used with this meaning below.

- **Flow**: one wisp command's multi-step work, such as adding a task. A **run** is one execution of a flow, with its inputs.
- **Step**: one unit of a flow that the journal records. A step is either *local* (SQLite writes only) or has an *outside effect* (git, tmux, the file system, a user hook).
- **Journal**: the durable record of runs and their steps. Other names for it: operation log, saga log, event history, checkpoint table.
- **Idempotent**: running it twice has the same effect as running it once.
- **Probe**: a read-only check of the world that says whether a step's effect is there ("a worktree exists at this path, on this branch"). Kubernetes calls the same idea observing actual state.
- **Ambiguous failure**: the step started, then the process died or timed out, so nobody knows if the effect happened. Stripe's write-up calls this the third failure case.
- **Forward recovery**: finish the run from where it stopped. **Backward recovery**: undo the done steps with **compensations** (steps that cancel an earlier step's effect, not a database rollback).
- **Replay**: rerun the flow's code from the start, feeding it recorded step results instead of running the steps again. Temporal, go-workflows, DBOS and Restate resume this way.
- **Fencing**: a number or token stored with the run that changes each time a new process takes the run over, so writes from an older owner are refused.
- **Reconcile**: compare what should exist with what does, and fix the difference, without any record of past steps.

## Method

Shallow clones, read as data and never built or run. Links are pinned to the commit read.

| Project | Why it's here | Commit |
|---|---|---|
| [cschleiden/go-workflows](https://github.com/cschleiden/go-workflows/tree/48e811947bece0a2a9993d85edcf9a0f3a7e486b) | Go durable workflows with a SQLite backend | `48e8119` |
| [dbos-inc/dbos-transact-golang](https://github.com/dbos-inc/dbos-transact-golang/tree/178119dcc4be7937df9b3cd6f99a88f47e866b92) | Go step checkpointing; Postgres or SQLite | `178119d` |
| [dbos-inc/dbos-docs](https://github.com/dbos-inc/dbos-docs/tree/612f4dbbfa951c51307800bf50fd49a721f31584) | DBOS's own description of recovery and upgrades | `612f4db` |
| [temporalio/api](https://github.com/temporalio/api/tree/4b175202ebc5fd7882357cabc3c078bd1ddf08a4) | Temporal's history event definitions | `4b17520` (v1.64.5) |
| [temporalio/sdk-go](https://github.com/temporalio/sdk-go/tree/13fa2b50c4d2bd98090add008a919a17e7ca952c) | `GetVersion`, replay checks | `13fa2b5` |
| [restatedev/service-protocol](https://github.com/restatedev/service-protocol/tree/eaebc104834cf3405267ec180912b0e295340501) | Restate's journal protocol | `eaebc10` |
| [restatedev/sdk-go](https://github.com/restatedev/sdk-go/tree/9f9c355bb2f644ac9ad7dd6fb3d49a60e37c4b4c) | `restate.Run` | `9f9c355` |
| [riverqueue/river](https://github.com/riverqueue/river/tree/1f19003d1b65e32206f18bd73b222d61b1773972) | Job queue, Postgres and SQLite drivers | `1f19003` |
| [maragudk/goqite](https://github.com/maragudk/goqite/tree/e44408da66e9935ddedad1dec03411055709c0b3) | SQLite queue | `e44408d` |
| [mikestefanello/backlite](https://github.com/mikestefanello/backlite/tree/ce7da9d35d56f217ec9c9b6fa9aa232811d28b76) | SQLite task queue | `ce7da9d` (v0.8.0) |
| [git/git](https://github.com/git/git/tree/effcdde351a5f37d13f21ce6d2af9c61f156cfe6) | rebase and cherry-pick state | `effcdde` |
| [dpkg](https://git.dpkg.org/cgit/dpkg/dpkg.git/tree/?id=1382fbbefb5d522ed585892d778d20e90461e592) | Package states and the updates journal | `1382fbb` |
| [Debian/apt](https://github.com/Debian/apt/tree/6b128124271e94bdb0f4e7850d9286170d712b04) | apt's refusal when dpkg's journal is dirty | `6b12812` |
| [hashicorp/terraform](https://github.com/hashicorp/terraform/tree/ff79b3b490ca06ec4acc0003212f46a0e89c9008) | Partial applies, tainted objects, state locks | `ff79b3b` |
| [kubernetes-sigs/controller-runtime](https://github.com/kubernetes-sigs/controller-runtime/tree/1e19b8e06116d06d05dc518c6632817cef14e083) | The reconcile contract | `1e19b8e` |
| wisp (private, `yfarge/wisp`) | Today's add, remove and migrate | `1e4fc40` |

Write-ups read: Garcia-Molina and Salem, [*Sagas*](https://www.cs.princeton.edu/techreports/1987/070.pdf) (Princeton CS-TR-070-87, January 1987, the report behind the SIGMOD paper); Chris Richardson's [Saga](https://microservices.io/patterns/data/saga.html) and [Transactional outbox](https://microservices.io/patterns/data/transactional-outbox.html); Brandur Leach's [Designing robust and predictable APIs with idempotency](https://stripe.com/blog/idempotency) (Stripe, 2017-02-22) and [Implementing Stripe-like Idempotency Keys in Postgres](https://brandur.org/idempotency-keys) (2017-10-27); Temporal's [Activity definition](https://docs.temporal.io/activity-definition) and [limits](https://docs.temporal.io/workflow-execution/limits) pages. GitHub issues are cited where they report a pitfall.

## Summary

**What a journal records.** Every system read keeps the same core per step: a stable identity (a name or a sequence number), its status, the attempt count, the output, and the error. The run keeps its inputs, its status, and an owner. Temporal adds the step's inputs and retry policy to the history ([`ActivityTaskScheduledEventAttributes`](https://github.com/temporalio/api/blob/4b175202ebc5fd7882357cabc3c078bd1ddf08a4/temporal/api/history/v1/message.proto#L438-L486)). DBOS stores only the output or error per step, keyed by `(workflow_uuid, function_id)`, plus the name to catch code changes ([schema](https://github.com/dbos-inc/dbos-transact-golang/blob/178119dcc4be7937df9b3cd6f99a88f47e866b92/dbos/internal/sysdb/migrations/sqlite/1_initial_dbos_schema.sql#L45-L55)). git stores the list of steps still to do and the list already handled, as two files.

**How they resume.** Two families:

1. **Replay** (Temporal, go-workflows, DBOS, Restate). After a crash the flow's code runs again from the top. Each step call looks itself up in the journal, returns the recorded result if there is one, and runs for real at the first step without one. The flow code must be deterministic, and any code change that alters the sequence of steps breaks runs that were in flight.
2. **Saved position** (git rebase, dpkg, Terraform, Brandur's recovery points, the Saga paper's "persistent SCRIPT"). The journal holds an explicit list or state name, and the program continues from it. Garcia-Molina and Salem describe this as the simplest form: "The state of a running saga is simply the number of the transaction that is executing" (p. 9).

**How they make repeats safe.** Nobody gets exactly-once outside effects. They all get at-least-once, then make repeats harmless. Temporal: "Because Activities may be retried, these functions may be executed more than once." DBOS: "If a workflow fails while executing a step, it retries the step during recovery." Local database work is the exception: DBOS and River commit the step's database writes and its checkpoint in one transaction, which is exactly-once. Brandur's rule is the one to copy: commit local state before any outside call, and give the outside system a key so a retry is recognised.

**Main pitfalls.** Repeated non-idempotent steps; ambiguous failures treated as clean failures; two processes resuming the same run; compensations run without checking that undoing is still safe (git checks HEAD first and refuses); journals that grow forever; and code upgrades that break runs in flight.

**Library or build.** **Build a small journal in wisp, in the saved-position style.** go-workflows and DBOS both work on SQLite, but both assume a long-lived worker process that owns recovery. In a CLI where each command is a short process, their recovery would run one command's leftover flow inside some other command, or (DBOS with its default settings) take over a run that is still alive in another process. Replay also clashes with how wisp ships: one binary, replaced in place, with no way to keep the old code around for runs in flight. go-workflows says plainly that it doesn't support versioning and recommends side-by-side deployments. wisp's flows are short, linear, and nearly every effect can be probed, so a step list stored with the run, a probe per step, and a fenced owner cover what wisp needs in about 500 lines.

**The design in one paragraph.** Three tables in wisp's database: `flow_runs` (flow name and version, inputs as JSON, state, owner pid and start time, a fencing number), `flow_steps` (the planned steps, written at start, each with state, attempts, output and error), and `flow_locks` (one unfinished run per task). A generic `flow` package at the bottom layer (next to config and the event log) runs steps. Each step declares a probe, an optional compensation, and whether a repeat is safe. Local steps run inside the same transaction that marks them done, and write their `events` rows there too: the journal is wisp's outbox. The flows themselves (add, remove, migrate) live in orchestration. A command runs its flow inline. If it dies, the next command on that task, the picker and `wisp doctor` all see the unfinished run, and rerunning the same command (or `--continue`, `--abort`) resumes it, the way git and dpkg do. Reconciling with the world stays as a separate repair pass that uses the same probes.

## 1. Durable execution libraries

### go-workflows

**What it records.** The SQLite backend has five tables ([schema.sql](https://github.com/cschleiden/go-workflows/blob/48e811947bece0a2a9993d85edcf9a0f3a7e486b/backend/sqlite/db/schema.sql#L3-L65)). `instances` holds each run, with `state`, `locked_until`, `sticky_until` and `worker` for ownership. `history` is an append-only list of events with a `sequence_id` per instance. `pending_events` holds events not yet seen by the workflow, and `activities` is the queue of steps waiting for a worker. An event ([`Event`](https://github.com/cschleiden/go-workflows/blob/48e811947bece0a2a9993d85edcf9a0f3a7e486b/backend/history/history.go#L116-L137)) has a type, a timestamp, a `ScheduleEventID` that ties a step's "scheduled" event to its "completed" or "failed" event, and type-specific attributes. For a step, the scheduled event records the name, the attempt number and the inputs ([`ActivityScheduledAttributes`](https://github.com/cschleiden/go-workflows/blob/48e811947bece0a2a9993d85edcf9a0f3a7e486b/backend/history/activity_scheduled.go#L9-L19)). The completed event records the result and the failed event the error.

**How it resumes.** The executor replays the whole history through the workflow function ([`replayHistory`](https://github.com/cschleiden/go-workflows/blob/48e811947bece0a2a9993d85edcf9a0f3a7e486b/workflow/executor/executor.go#L266-L285)). When the code schedules a step during replay, [`handleActivityScheduled`](https://github.com/cschleiden/go-workflows/blob/48e811947bece0a2a9993d85edcf9a0f3a7e486b/workflow/executor/executor.go#L457-L476) checks that the history scheduled a step with the same name at the same place, and fails with "previous workflow execution scheduled an activity which could not be found" otherwise.

**Repeats.** Steps are retried: `DefaultRetryOptions` is three attempts ([retries.go](https://github.com/cschleiden/go-workflows/blob/48e811947bece0a2a9993d85edcf9a0f3a7e486b/workflow/retries.go#L28-L31)), and the guide says "Activities are automatically retried by default, so it's good practice to make them idempotent" ([docs](https://github.com/cschleiden/go-workflows/blob/48e811947bece0a2a9993d85edcf9a0f3a7e486b/docs/source/index.html.md#L79)). A crashed worker's step is picked up by another worker once its lock times out: one minute for workflow tasks, two for steps ([backends doc](https://github.com/cschleiden/go-workflows/blob/48e811947bece0a2a9993d85edcf9a0f3a7e486b/docs/source/includes/_backends.md#L6-L7)). [`GetWorkflowTask`](https://github.com/cschleiden/go-workflows/blob/48e811947bece0a2a9993d85edcf9a0f3a7e486b/backend/sqlite/sqlite.go#L485-L530) takes any instance whose lock has expired, in any queue the worker serves.

**Versioning.** Not supported, on purpose. The FAQ walks through why adding a step breaks a run in flight, then says versioning checks are "hard and a source of bugs for more complicated workflows. Therefore for now versioning is not supported and the guidance is to rely on **side-by-side** deployments" ([_faq.md L7-78](https://github.com/cschleiden/go-workflows/blob/48e811947bece0a2a9993d85edcf9a0f3a7e486b/docs/source/includes/_faq.md#L7-L78)).

**SQLite setup.** The backend opens with `_txlock=immediate`, WAL and `busy_timeout = 5000` ([sqlite.go L54-80](https://github.com/cschleiden/go-workflows/blob/48e811947bece0a2a9993d85edcf9a0f3a7e486b/backend/sqlite/sqlite.go#L54-L80)), the same settings wisp uses. They came from [issue #380](https://github.com/cschleiden/go-workflows/issues/380), which reports that deferred transactions caused "database locked" errors under concurrency. An idle SQLite worker once used about 170% CPU from busy polling ([#237](https://github.com/cschleiden/go-workflows/issues/237), closed).

### DBOS (Go)

**What it records.** `workflow_status` holds one row per run: status, name, inputs, output, error, `executor_id`, `application_version`, `recovery_attempts`, and later an `owner_xid` ([SQLite schema](https://github.com/dbos-inc/dbos-transact-golang/blob/178119dcc4be7937df9b3cd6f99a88f47e866b92/dbos/internal/sysdb/migrations/sqlite/1_initial_dbos_schema.sql#L11-L36); [migration 7](https://github.com/dbos-inc/dbos-transact-golang/blob/178119dcc4be7937df9b3cd6f99a88f47e866b92/dbos/internal/sysdb/migrations/7_add_owner_xid.sql)). `operation_outputs` holds one row per finished step: `function_id` (a counter that goes up with each step call), `function_name`, `output`, `error`, and since migration 5 the start and end times. A step that hasn't finished has no row. There is no "started" record.

**How it resumes.** Replay, as the architecture page describes: DBOS "restarts each interrupted workflow by calling it with its checkpointed inputs. As the workflow re-executes, it checks before each step if that step's output is checkpointed" ([architecture.md L66-93](https://github.com/dbos-inc/dbos-docs/blob/612f4dbbfa951c51307800bf50fd49a721f31584/docs/architecture.md#L66-L93)). In code, [`RunAsStep`](https://github.com/dbos-inc/dbos-transact-golang/blob/178119dcc4be7937df9b3cd6f99a88f47e866b92/dbos/workflow.go#L3353-L3459) calls `CheckOperationExecution`, returns the recorded output if there is one, and otherwise runs the function and records the result. A recorded name that differs from the step being called is an `UnexpectedStep` error. The page states the two rules: the workflow function "must be **deterministic**", and "Steps should be **idempotent** … once a step completes and is checkpointed, it is never re-executed."

**Exactly-once for database steps.** `runAsTxn` runs the step's body and its checkpoint in one transaction: "The step body and checkpoint share one transaction, so system DB writes and recordOperationResult commit together" ([workflow.go L3462-L3465](https://github.com/dbos-inc/dbos-transact-golang/blob/178119dcc4be7937df9b3cd6f99a88f47e866b92/dbos/workflow.go#L3462-L3464)).

**Fencing.** Each execution carries an `owner_xid`. [`RecordOperationResult`](https://github.com/dbos-inc/dbos-transact-golang/blob/178119dcc4be7937df9b3cd6f99a88f47e866b92/dbos/internal/sysdb/system_database.go#L4159-L4173) writes a checkpoint only "provided OwnerXID still owns the workflow", and treats an identical existing row as "our own earlier write whose commit ack was lost". If an execution loses ownership mid-step, the result is dropped with "step outcome discarded: the workflow is no longer owned by this execution" ([workflow.go L3454](https://github.com/dbos-inc/dbos-transact-golang/blob/178119dcc4be7937df9b3cd6f99a88f47e866b92/dbos/workflow.go#L3454)).

**Who recovers.** On `Launch`, a process re-enqueues every `PENDING` run with its own executor ID ([dbos.go L1049-L1056](https://github.com/dbos-inc/dbos-transact-golang/blob/178119dcc4be7937df9b3cd6f99a88f47e866b92/dbos/dbos.go#L1052-L1056)). The default executor ID is `"local"` ([L206](https://github.com/dbos-inc/dbos-transact-golang/blob/178119dcc4be7937df9b3cd6f99a88f47e866b92/dbos/dbos.go#L206)). Re-enqueueing sets `owner_xid = NULL` ([`ReenqueueForRecovery`](https://github.com/dbos-inc/dbos-transact-golang/blob/178119dcc4be7937df9b3cd6f99a88f47e866b92/dbos/internal/sysdb/system_database.go#L6850-L6890)). The model is "a PENDING run of my executor ID belongs to a dead process", which holds for one server per ID. For wisp it would not hold: two wisp commands with the same ID would each treat the other's live run as crashed, and the newer one would fence the older one out mid-flow. Giving each process its own ID avoids that, but then nothing recovers a dead process's runs unless wisp tells DBOS which IDs are dead.

**Versioning.** Two options ([upgrading-workflows.md](https://github.com/dbos-inc/dbos-docs/blob/612f4dbbfa951c51307800bf50fd49a721f31584/docs/golang/tutorials/upgrading-workflows.md)): `dbos.Patch(ctx, "name")` branches like Temporal's `GetVersion`, or versioning, where "application version is automatically computed from a hash of workflow source code" and recovery "only recovers workflows whose version matches the current application version" (L217-242). With an in-place binary upgrade and the default hash, old runs would never be recovered. A run that crashes repeatedly is stopped after `WithMaxRecoveryAttempts(n)` and marked `MAX_RECOVERY_ATTEMPTS_EXCEEDED`, which the reference calls a dead letter queue ([workflows-steps.md L30-39](https://github.com/dbos-inc/dbos-docs/blob/612f4dbbfa951c51307800bf50fd49a721f31584/docs/golang/reference/workflows-steps.md#L30-L39)).

**SQLite in multi-process CLIs.** DBOS supports SQLite through a blank import of `modernc.org/sqlite`, the driver wisp already uses ([configuration.md](https://github.com/dbos-inc/dbos-docs/blob/612f4dbbfa951c51307800bf50fd49a721f31584/docs/golang/reference/configuration.md#L67-L77)). [Issue #508](https://github.com/dbos-inc/dbos-transact-golang/issues/508) (closed) came from someone building "a CLI that opens its DBOS system database from more than one process": migrations raced, and 125 of 150 processes failed on a new file. [#513](https://github.com/dbos-inc/dbos-transact-golang/issues/513) (closed) is a `Patch` that gave the wrong answer for a run recovered after SIGKILL, ending in `UnexpectedStep`. Both are fixed. They show where the edges are for this use.

### Temporal

**What it records.** The history is a list of typed events. For a step: `ActivityTaskScheduled` holds the step's ID, type, inputs, timeouts and retry policy ([message.proto L438-486](https://github.com/temporalio/api/blob/4b175202ebc5fd7882357cabc3c078bd1ddf08a4/temporal/api/history/v1/message.proto#L438-L486)). `ActivityTaskStarted` holds the worker identity, the attempt number ("Starting at 1, the number of times this task has been attempted") and `last_failure` (L488-512). Then `Completed` with the result, or `Failed`. Retry policy fields are initial interval, backoff coefficient, maximum interval and maximum attempts, where "0 means unlimited (up to the timeouts)" ([common message.proto L91-107](https://github.com/temporalio/api/blob/4b175202ebc5fd7882357cabc3c078bd1ddf08a4/temporal/api/common/v1/message.proto#L91-L107)).

**Replay check.** The SDK compares each command the code issues with the next history event and fails with "[TMPRL1100] nondeterministic workflow" when they differ ([internal_task_handlers.go L1693-1701](https://github.com/temporalio/sdk-go/blob/13fa2b50c4d2bd98090add008a919a17e7ca952c/internal/internal_task_handlers.go#L1693-L1701)).

**Repeats.** The [Activity page](https://docs.temporal.io/activity-definition) describes the ambiguous failure exactly: "The Activity function completes successfully, but the Worker crashes just before it notifies the Temporal Service", so "the Activity will be retried". It suggests "a combination of the Workflow Run ID and the Activity ID as an idempotency key", enforced by the system the step calls.

**Versioning.** [`GetVersion`](https://github.com/temporalio/sdk-go/blob/13fa2b50c4d2bd98090add008a919a17e7ca952c/workflow/workflow.go#L576-L645) records a marker event the first time it runs, and returns the recorded value on replay. Old runs take the old branch. Its comment says to keep the call even when one branch is left, because "if there is older version execution still running, it will fail here and not proceed."

**Growth.** A history is "limited to 51,200 Events or 50 MB and will warn you after 10,240 Events or 10 MB" ([limits](https://docs.temporal.io/workflow-execution/limits)).

### Restate

Restate's protocol spells out the replay contract ([service-invocation-protocol.md L57-76](https://github.com/restatedev/service-protocol/blob/eaebc104834cf3405267ec180912b0e295340501/service-invocation-protocol.md#L57-L76)): while *replaying*, "the service deployment cannot create new journal entries"; while *processing*, only the service creates them. `RunEntryMessage` is the step entry: "Run non-deterministic user provided code and persist the result" (L333-352). On failure "the previous stored journal will be reused", and "the SDK MUST NOT assume that every journal entry previously sent on the same message stream has been correctly stored" (L381-400). The Go SDK's [`restate.Run`](https://github.com/restatedev/sdk-go/blob/9f9c355bb2f644ac9ad7dd6fb3d49a60e37c4b4c/run.go#L12-L30) stores "final results (including terminal errors) durably in the journal", while a transient error stops the run "so Restate can retry". That split between terminal and retryable errors appears in every system read.

## 2. Job tables on SQLite and Postgres

These don't resume multi-step flows. They show how a table row is claimed, retried and rescued when its worker dies.

**River.** One `river_job` row per job ([SQLite schema, migration 008](https://github.com/riverqueue/river/blob/1f19003d1b65e32206f18bd73b222d61b1773972/riverdriver/riversqlite/migration/main/008_job_id_autoincrement.up.sql#L35-L62)): `state` (`available`, `running`, `retryable`, `scheduled`, `completed`, `discarded`, `cancelled`, `pending`), `attempt`, `max_attempts` (default 25), `attempted_at`, `attempted_by`, `errors` (a JSON list, one entry per failed attempt), `finalized_at`, and `unique_key`. A check constraint ties `finalized_at` to the final states. Backoff is `attempt^4` seconds ([retry_policy.go L30-35](https://github.com/riverqueue/river/blob/1f19003d1b65e32206f18bd73b222d61b1773972/retry_policy.go#L30-L35)). A dead worker's job is found by the rescuer after `RescueStuckJobsAfter`, one hour by default, and the doc warns that "this can result in repeat or duplicate execution of a job that is not actually stuck but is still working" ([client.go L379-397](https://github.com/riverqueue/river/blob/1f19003d1b65e32206f18bd73b222d61b1773972/client.go#L379-L397)). River's main selling point is the same as the outbox: insert the job in the same transaction as the data change.

**goqite.** One table, `goqite`, with `timeout` and `received` columns ([schema_sqlite.sql](https://github.com/maragudk/goqite/blob/e44408da66e9935ddedad1dec03411055709c0b3/schema_sqlite.sql)). Receiving is one `UPDATE … SET timeout = ?, received = received + 1 WHERE id = (SELECT … WHERE ? >= timeout AND received < ?) RETURNING id, body` ([goqite.go L184-199](https://github.com/maragudk/goqite/blob/e44408da66e9935ddedad1dec03411055709c0b3/goqite.go#L184-L199)). The timeout is the lease. The job runner extends it every few seconds while a job runs ([jobs/runner.go L166-177](https://github.com/maragudk/goqite/blob/e44408da66e9935ddedad1dec03411055709c0b3/jobs/runner.go#L166-L177)). `MaxReceive` caps redelivery.

**backlite.** `backlite_tasks` has `claimed_at`, `last_executed_at` and `attempts`. Finished tasks move to `backlite_tasks_completed`, which keeps the error, duration and an `expires_at` ([schema.sql](https://github.com/mikestefanello/backlite/blob/ce7da9d35d56f217ec9c9b6fa9aa232811d28b76/internal/query/schema.sql)). A claimed task returns to the queue after `ReleaseAfter`, and retention is set per queue ([README L177-235](https://github.com/mikestefanello/backlite/blob/ce7da9d35d56f217ec9c9b6fa9aa232811d28b76/README.md#L177-L235)).

**What carries over.** Claims with a single conditional `UPDATE`, an attempt counter, an error list, and a finished table or timestamp with retention. What doesn't: time-based leases. All three must guess how long work can take, and River's own docs say a guess that's too short runs work twice. On one machine wisp can ask the operating system whether the owner is still alive, which needs no guess.

## 3. Tools that journal their own work on one machine

### git rebase and cherry-pick

**What it records.** A state directory per operation: `.git/rebase-merge/` for rebase, `.git/sequencer/` for cherry-pick and revert ([sequencer.c L69-213](https://github.com/git/git/blob/effcdde351a5f37d13f21ce6d2af9c61f156cfe6/sequencer.c#L69-L213)). Inside it: `git-rebase-todo` (the steps still to do), `done` (the steps handled), `msgnum` and `end` (for "3/7" in the prompt), `orig-head`, `onto`, `head-name`, and one file per option. The comments state the order: a line moves to `done` "when it is first handled, before any associated user actions" (L88-93). [`save_todo`](https://github.com/git/git/blob/effcdde351a5f37d13f21ce6d2af9c61f156cfe6/sequencer.c#L3730-L3769) writes the todo through a lock file and rename, then appends the current step to `done`. So a step is marked handled before it runs, and git never runs a pick twice by itself.

**How the user resumes or aborts.** `--continue`, `--skip`, `--abort`. Starting a second rebase while one is in progress fails with "It seems that there is already a rebase-merge directory, and I wonder if you are in the middle of another rebase… I am stopping in case you still have something valuable there" ([builtin/rebase.c L1463-1480](https://github.com/git/git/blob/effcdde351a5f37d13f21ce6d2af9c61f156cfe6/builtin/rebase.c#L1463-L1480)). `git status` shows "interactive rebase in progress".

**Probing before compensating.** Cherry-pick's abort stores the expected HEAD in `sequencer/abort-safety`. [`rollback_is_safe`](https://github.com/git/git/blob/effcdde351a5f37d13f21ce6d2af9c61f156cfe6/sequencer.c#L3556-L3578) compares it with the real HEAD, and if they differ git prints "You seem to have moved HEAD. Not rewinding, check your HEAD!" and does not roll back (L3651-3654). This is the pattern for wisp's `--abort`: undo only what is still exactly as the flow left it.

### dpkg and apt

**What it records.** Each package has a state in `/var/lib/dpkg/status`. Two of them exist only to mark interrupted work: `half-installed` ("The installation of the package has been started, but not completed for some reason") and `half-configured` ([dpkg.pod L91-104](https://git.dpkg.org/cgit/dpkg/dpkg.git/tree/man/dpkg.pod?id=1382fbbefb5d522ed585892d778d20e90461e592#n91)). dpkg sets the half state before it starts the work and the full state after.

**How it writes.** Each state change goes to a new numbered file in the `updates/` directory: write a temp file, `fsync`, `rename`, `fsync` the directory ([`modstatdb_note_core`, dbmodify.c](https://git.dpkg.org/cgit/dpkg/dpkg.git/tree/lib/dpkg/dbmodify.c?id=1382fbbefb5d522ed585892d778d20e90461e592#n459)). Every so often, and at shutdown, `modstatdb_checkpoint` folds them into `status` and deletes them. On startup, `cleanupdates` applies any files a crash left behind before doing anything else.

**How the user resumes.** `dpkg --configure -a` finishes every package left unpacked or half-configured ([dpkg.pod L229-232](https://git.dpkg.org/cgit/dpkg/dpkg.git/tree/man/dpkg.pod?id=1382fbbefb5d522ed585892d778d20e90461e592#n229)). apt refuses to start new work while dpkg's journal is not empty. The comment says "See if we need to abort with a dirty journal", and the message is "dpkg was interrupted, you must manually run 'dpkg --configure -a' to correct the problem" ([debsystem.cc L150-166](https://github.com/Debian/apt/blob/6b128124271e94bdb0f4e7850d9286170d712b04/apt-pkg/deb/debsystem.cc#L150-L166)). Recovery is forward only, and the unfinished state blocks unrelated new work until it's resolved.

### Terraform

**What it records.** The state file maps each resource to the real object. During apply, a state hook writes the state after each resource change, and pushes it to the remote backend at most every `PersistInterval` ([hook_state.go L17-37](https://github.com/hashicorp/terraform/blob/ff79b3b490ca06ec4acc0003212f46a0e89c9008/internal/backend/local/hook_state.go#L17-L37)). An object whose create or update half-failed is stored as `ObjectTainted`: "in an unrecoverable bad state due to a partial failure… a tainted object must be replaced" ([instance_object.go L86-92](https://github.com/hashicorp/terraform/blob/ff79b3b490ca06ec4acc0003212f46a0e89c9008/internal/states/instance_object.go#L86-L92)). If the final state can't be written, Terraform saves it to `errored.tfstate` and prints how to push it ([backend_apply.go L540-592](https://github.com/hashicorp/terraform/blob/ff79b3b490ca06ec4acc0003212f46a0e89c9008/internal/backend/local/backend_apply.go#L540-L592)).

**How the user resumes.** There is no resume. The next `plan` refreshes state against reality and computes a new plan, so recovery is reconciliation. The state lock records who holds it (operation, `user@host`, version, time; [`LockInfo`](https://github.com/hashicorp/terraform/blob/ff79b3b490ca06ec4acc0003212f46a0e89c9008/internal/states/statemgr/locker.go#L118-L141)), and a stale lock is cleared by hand with `force-unlock`.

### Homebrew and nix

Not read for this note. Neither is known for a step journal. Both rely on building into a temporary location and making the result visible with one rename or one database registration, which makes each install a single atomic step rather than a resumable flow.

## 4. The alternative: reconciliation

**The contract.** controller-runtime's `Reconciler` doc: implementations "compare the state specified in an object by a user against the actual cluster state, and then perform operations to make the actual cluster state reflect the state specified by the user." It is "level-based, meaning action isn't driven off changes in individual Events, but instead is driven by actual cluster state" ([reconcile.go L70-105](https://github.com/kubernetes-sigs/controller-runtime/blob/1e19b8e06116d06d05dc518c6632817cef14e083/pkg/reconcile/reconcile.go#L70-L105)). The FAQ answers "different logic … for create, update, delete?" with "You should not. Reconcile functions should be idempotent" ([FAQ.md L11-20](https://github.com/kubernetes-sigs/controller-runtime/blob/1e19b8e06116d06d05dc518c6632817cef14e083/FAQ.md#L11-L20)).

**The detail that matters most for wisp.** The same FAQ says to "use deterministic names for objects you create, so that the Kubernetes API server will warn you if the object already exists", and only when that's impossible, to "track which actions you took" (L24-35). wisp already names everything deterministically: the task folder, `<folder>/<repo>`, the branch, the tmux session name, the `@ws_session` option. So almost every wisp step can be probed.

**When reconcile is the better tool.**

- The desired state is fully written down and every part of it can be observed.
- The order of fixes doesn't matter.
- Drift comes from outside the tool: the user deletes a worktree by hand, or tmux's server dies.
- A failed fix can just be tried again next time.

wisp already reconciles in places. `_purge` empties whatever is in the trash (`command/purge.go:68-89`), `worktree.ForgetMissing` prunes worktrees git has lost, and the `missing` column marks worktrees whose folder is gone.

**When a journal is the better tool.**

- Order matters. The row comes before the worktree, the session stops before the folder moves, and the folder moves before the records do.
- The middle states have no declarative form. "Folder moved, records not yet" isn't a state any row can describe, which is why migrate grew its three columns.
- Some effects can't be observed (user hooks), or can be observed but not told apart from the user's own work.
- The user must be told "this command didn't finish", and offered continue or abort.

**Combining them.** The journal holds intent and order: what this command set out to do, in which order, and how far it got. Each step's probe is the reconcile check for that one effect. A resumed run doesn't trust its records blindly. It probes any step that was in progress, as Terraform refreshes before acting. A separate `wisp doctor` pass reconciles drift that no run caused, using the same probes. This matches the usual outbox: the request path publishes right after commit, and a poller only catches stragglers.

## 5. Theory and patterns from primary sources

**Sagas (Garcia-Molina and Salem, 1987).** A saga is a long transaction "written as a sequence of transactions that can be interleaved with other transactions", and the system "guarantees that either all the transactions in a saga are successfully completed or compensating transactions are run to amend a partial execution" (abstract). A compensating transaction "undoes, from a semantic point of view, any of the actions performed by Ti, but does not necessarily return the database to the state" it was in (p. 2). On a failure there are "two choices: compensate for the executed transactions, *backward recovery*, or execute the missing transactions, *forward recovery*", and forward recovery needs save-points (p. 7). "Each saga command (e.g., begin-saga) is recorded in the log before any action is taken" (p. 7), and on recovery a saga with a begin entry but no end entry is still in progress (p. 8). If save-points are taken after every step and aborts are not allowed, "it becomes unnecessary to ever perform backward recovery", which assumes "every sub-transaction in the saga will eventually succeed if it is retried enough times" (p. 9, footnote). The authors call this a persistent SCRIPT and give an operating-system example close to wisp's: a multi-step job a user can "start … and go home, confident that the system would complete it" (p. 9). When a step or compensation keeps failing, "the system is stuck", and the practical answer is "manual intervention" (p. 10). Section 7 builds sagas on an ordinary database with a table of active sagas and a "saga daemon" that scans it after a crash, and warns: "Care must be taken not to interfere with sagas that started right after the crash" (p. 11). That warning is the concurrent-resumer problem, named in 1987.

**Saga pattern (Richardson).** "A saga is a reliably coordinated sequence of local transactions". *Orchestration* means one coordinator tells each participant what to do. *Choreography* means each participant reacts to the others' events. wisp's flows are orchestrations. The listed drawback that applies to wisp is the lack of isolation: other work can see a half-done saga, which needs "countermeasures". For wisp, the picker and `wisp list` can see a task mid-add.

**Transactional outbox (Richardson).** "Store the message in the database as part of the transaction that updates the business entities", and a relay publishes it later. Messages "are guaranteed to be sent if and only if the database transaction commits". The relay "might publish a message more than once", so "a message consumer must be idempotent". A partitioned outbox table with an in-process fast path and a poller is the usual shape. For wisp the useful half is the first: domain rows, the `events` row and the journal's "step done" mark should commit in one transaction.

**Idempotency keys (Brandur Leach, Stripe 2017).** The blog post names three failures: the connection fails before the server gets the request, "midway while the server is fulfilling the operation, leaving the work in limbo", or after it finished but before the client heard. The client retries with the same key and exponential backoff with jitter. The Postgres article is the closest thing to wisp's design:

- An **atomic phase** is "a set of local state mutations that occur in transactions" between foreign calls, and "atomic phases should be safely committed before initiating any foreign state mutation".
- A **recovery point** is "a name of a check point that we get to after having successfully executed any atomic phase". A retry with the same key resumes from it. The key row holds the request's parameters, `recovery_point`, `locked_at`, and the final response.
- A second request on a locked key gets "409 Conflict".
- A **completer** process finds requests "that look like they never finished" and finishes them. A **reaper** deletes keys after about 72 hours.
- Non-idempotent foreign calls: an indeterminate result, such as "a connection reset or timeout", has to be "marked as failed", and the operation may have to be persisted "as permanently errored".

## Comparison

| | go-workflows | DBOS | Temporal | git rebase | dpkg | Terraform | River / goqite | Brandur's keys | Kubernetes reconcile |
|---|---|---|---|---|---|---|---|---|---|
| Unit recorded | event per step state | row per finished step | event per step state | line per step (todo, done) | state per package | object per resource | row per job | row per request, with a recovery point | none (desired state only) |
| Per step | name, inputs, attempt, result or error | name, output or error, times | inputs, retry policy, attempt, last failure, result | the command line | half-state before, full state after | object, status (ready or tainted) | attempt, errors list, state | phase name | n/a |
| How it resumes | replay the code | replay the code | replay the code | continue the todo list | `--configure -a`, forward only | none: next plan refreshes | job reclaimed, run again from the start | same key resumes at the recovery point | next reconcile |
| Repeat safety | retries; steps should be idempotent | at least once; DB steps exactly once | at least once; idempotency key advised | step marked handled before it runs, so at most once; the user resolves | half-state tells the next run what to redo | tainted object is replaced | at least once | keys passed to outside calls; ambiguous result marked failed | idempotent by contract |
| Concurrent resumers | lock with timeout (1-2 min) | executor ID plus `owner_xid` fence | server-side | state dir exists, so refuse | lock file | state lock and `force-unlock` | lease (timeout or rescuer) | `locked_at`, 409 | one worker per key |
| Code changes in flight | unsupported; deploy side by side | `Patch`, or version hash | `GetVersion` markers | todo is plain text | n/a | n/a | job args are data | phases are named | n/a |
| Growth | per run | retention setting | 51,200 events or 50 MB per run | removed when done | checkpoint folds updates | one state | finalized jobs cleaned | reaper, about 72 h | n/a |
| Fit for wisp | needs a worker; can't version | assumes one process per executor ID | needs a server | **model for UX and ordering** | **model for "unfinished blocks new work"** | **model for probing first** | claim SQL only | **model for local-then-outside phases** | **model for probes and repair** |

## Pitfalls reported by these projects

1. **Steps that aren't idempotent get repeated.** Every at-least-once system says so: Temporal's activity page, DBOS's architecture page, go-workflows' guide, River's rescuer note. In wisp, the unsafe ones are user hooks and anything that appends. `git worktree add` fails when run twice, which is safe but noisy, so its probe must run first.
2. **An ambiguous failure treated as a clean one.** A timeout after the effect happened, or a crash between the effect and the "done" mark. Temporal's example is exactly this. Brandur marks indeterminate foreign calls failed rather than guessing. DBOS records nothing until a step finishes, so it always reruns an interrupted step. The fix is to record "started" before the effect and probe on resume. Some steps can't be probed (a user hook). Those need a declared policy: run again, or stop and ask.
3. **Two processes resume the same run.** River: duplicate execution if a job is slower than the rescue timeout. The Saga paper: "not to interfere with sagas that started right after the crash". DBOS's default single executor ID would make a second CLI process fence out a live one. The fix is to claim with a compare-and-set, fence every write with the claim's number, and decide liveness by process, not by a timeout, when everything runs on one machine.
4. **Compensations that make things worse.** git won't roll back if HEAD moved. For wisp: `add --abort` must not delete a worktree the user has already committed to, and `migrate --abort` must not move a folder back over something new. Every undo gets its own probe, and the safe default is to stop.
5. **Code upgrades break runs in flight.** go-workflows declines to support versioning at all. DBOS and Temporal need explicit patch markers, and DBOS's own patch logic had a recovery bug (#513). wisp is upgraded in place, so old runs will meet new code. Steps must be identified by stable names, not positions. The plan is stored with the run, and a run whose plan the binary doesn't understand stops and asks rather than guessing.
6. **Journals that grow forever.** Temporal caps history. DBOS, backlite and Brandur's reaper all delete old records. wisp already prunes `status_events` and `setup_runs`. Finished runs should be pruned. The `events` table, not the journal, is the permanent record.
7. **Unfinished work hidden from the user.** apt refuses to continue with a dirty journal, and git refuses a second rebase. A run that died silently is worse than one that failed loudly. Every wisp entry point that could touch the same task should see the unfinished run.
8. **SQLite specifics.** Deferred transactions under concurrency give "database is locked" (go-workflows #380). Migrations raced across processes opening a new file (DBOS #508). Polling loops burn CPU (go-workflows #237). wisp's store already uses immediate transactions and one migration path. The journal must not add a polling loop or hold a transaction open across a git or tmux call.

## Design for wisp

### Library or build

**Build it.** The library would be better if wisp became a long-running daemon with many concurrent flows, timers, waits for signals, or child flows. Then go-workflows on SQLite is the closest fit. None of that is true today, and the costs are concrete:

| | go-workflows (SQLite) | DBOS (SQLite) | Own journal |
|---|---|---|---|
| Dependencies | 18 direct requirements in one module (MySQL, pgx, Redis, golang-migrate, OpenTelemetry, ttlcache, backoff), about 22,700 lines of non-test Go. Go only compiles imported packages, but `go.sum` and upgrades carry all of them | 9 direct requirements; the core package imports pgx even for SQLite; about 29,400 lines of non-test Go | none new |
| Who resumes | any process running a worker, after a 1-2 minute lock timeout; a `wisp rename` could finish someone's `wisp add` | the process whose executor ID matches; the default `"local"` fences live runs | the command the user runs on that task, or `wisp doctor` |
| In-place upgrade | unsupported (side-by-side only) | needs a pinned version plus `Patch` calls | stored plan plus stable step names; unknown plans stop and ask |
| Local step plus event in one transaction | no (its tables, its transactions) | yes for steps on its own database (`runAsTxn`) | yes |
| Probing an ambiguous step | not modelled; write it inside each activity | not modelled | built in |
| Showing "add of X interrupted" in the picker | query its tables (`instances`, `history`) | query `workflow_status` | query `flow_runs` |
| Size | — | — | roughly 400-600 lines plus tests |

Replay also costs wisp more than it gives. wisp's flows read the world between steps (`tmux.SessionExists` decides whether a session is fresh). Under replay, each such read must become a recorded step, or resumes take a different path. A plan computed once at start and stored with the run gives the same determinism with less ceremony. That is git's todo file.

### Where it lives

- **domain-platform** (bottom, beside config, the store and the event log): package `flow`. It holds the generic engine (types, runner, claim and fencing, pruning) and the three tables. It imports `store` and `event`, and nothing from the domains.
- **Probes** live in the domain that owns the thing probed: `worktree.Probe` with the repo and worktree code, `session.Probe` with tmux, `task` for rows. They're plain functions that `doctor` can call too.
- **domain-orchestration**: the flow definitions (`flows/add.go`, `remove.go`, `migrate.go`, later `rename.go` and `restore.go`). Each builds its step list from typed input and wires the domains' operations and probes into steps.
- **Apps** (`cli`, picker, hooks): the CLI starts, resumes and aborts runs. The picker only reads `flow_runs` to show a badge. Claude Code hook processes never run flows.

### Schema

```sql
-- One per run of a flow: wisp add, remove, migrate, rename, restore.
CREATE TABLE flow_runs (
  id            TEXT PRIMARY KEY,           -- uuid
  flow          TEXT NOT NULL,              -- add | remove | migrate | ...
  version       INTEGER NOT NULL,           -- the flow's plan version when it started
  task          TEXT NOT NULL,              -- the task's name, for messages
  task_id       TEXT,                       -- once a row exists
  input         TEXT NOT NULL,              -- JSON: the command's input after defaults and
                                            -- every decision made at start (fresh session, trash names)
  state         TEXT NOT NULL,              -- running | stopped | done | aborting | aborted
  stop_reason   TEXT,                       -- why it stopped, shown to the user
  stop_hint     TEXT,                       -- what to run: wisp add X --continue, ...
  epoch         INTEGER NOT NULL DEFAULT 1, -- bumped by every claim; fences an older owner
  owner_pid     INTEGER,                    -- NULL when nobody runs it
  owner_started TEXT,                       -- the owner's start time, so a reused pid isn't it
  actor         TEXT NOT NULL,              -- user | agent, as in events
  actor_task    TEXT,
  actor_pane    TEXT,
  created_at    TEXT NOT NULL,
  updated_at    TEXT NOT NULL,
  finished_at   TEXT,                       -- set with done or aborted
  CHECK ((finished_at IS NULL) = (state IN ('running','stopped','aborting')))
);
CREATE INDEX flow_runs_open ON flow_runs(state) WHERE finished_at IS NULL;
CREATE INDEX flow_runs_finished ON flow_runs(finished_at);

-- The plan, written in full when the run starts; one row per step.
CREATE TABLE flow_steps (
  run_id      TEXT NOT NULL REFERENCES flow_runs(id) ON DELETE CASCADE,
  seq         INTEGER NOT NULL,             -- order in the plan
  name        TEXT NOT NULL,                -- stable key: worktree:api, stop-session
  state       TEXT NOT NULL DEFAULT 'pending',
              -- pending | started | done | skipped | failed | undoing | undone
  attempts    INTEGER NOT NULL DEFAULT 0,
  output      TEXT,                         -- small JSON a later step or the undo needs
  error       TEXT,                         -- the last attempt's error
  started_at  TEXT,
  finished_at TEXT,
  PRIMARY KEY (run_id, name),
  UNIQUE (run_id, seq)
);

-- One unfinished run per task. A rename holds both names.
CREATE TABLE flow_locks (
  subject TEXT PRIMARY KEY,                 -- task:split-billing
  run_id  TEXT NOT NULL REFERENCES flow_runs(id) ON DELETE CASCADE
);
```

Notes on the schema:

- The plan is written at start, as git writes its todo. A resume compares the stored step names with the binary's plan for that flow and version, and `wisp` can show "step 4 of 11".
- `started` is written, in its own committed transaction, before an outside effect begins. A step found `started` on resume is ambiguous, and its probe decides. This is dpkg's half-state.
- `flow_locks` rows are deleted in the transaction that finishes the run, so a finished run never blocks anything.
- Runs are pruned when `finished_at` is older than 30 days, from the same place that prunes `status_events`. Stopped runs are never pruned automatically.

### Types and signatures

```go
// package flow (domain-platform): runs flows as ordered steps, records them
// in SQLite, and resumes or aborts them after a crash.
package flow

// Owner is a process: pid plus its start time, so a reused pid isn't
// mistaken for the original.
type Owner struct {
	PID     int
	Started string
}

// Alive reports whether an owner is still running. wisp's existing
// pid-and-start-time check (command/restore.go startTimes).
type Alive func(Owner) bool

// Outcome is a probe's answer about one step's effect.
type Outcome int

const (
	Unknown Outcome = iota // can't tell, or the world is in a state the step didn't make
	Absent                 // the effect isn't there
	Present                // the effect is there, as the step makes it
)

// Kind says how a step is made safe to repeat.
type Kind int

const (
	// Local steps only write SQLite. They run inside the transaction that
	// marks them done, with their events, so they happen exactly once.
	Local Kind = iota
	// Effect steps change the world and have a Probe. Before running, and
	// on resume of a started step, the probe decides: Present marks it done
	// without running, Absent runs it, Unknown stops the run.
	Effect
	// Blind steps change the world and can't be probed (user hooks).
	// OnResume says what to do when one was started but not finished.
	Blind
)

// Resume is a Blind step's policy when it was interrupted.
type Resume int

const (
	Rerun Resume = iota // documented as safe to repeat (hooks: at least once)
	Ask                 // stop the run; the user chooses --continue or --skip
)

// Step is one recorded unit of a flow. In is the flow's typed input.
type Step[In any] struct {
	Name string // stable across releases; includes the repo: worktree:api
	Kind Kind

	// Local steps.
	Tx func(ctx context.Context, tx *sql.Tx, r *Run[In]) (out any, err error)

	// Effect and Blind steps. Do must not hold a SQLite transaction.
	Do    func(ctx context.Context, r *Run[In]) (out any, err error)
	Probe func(ctx context.Context, r *Run[In]) (Outcome, error) // Effect only
	OnResume Resume                                              // Blind only

	// Done runs in the transaction that marks the step done: events, and the
	// row changes that depend on the effect (the outbox half).
	Done func(ctx context.Context, tx *sql.Tx, r *Run[In], out any) error

	// Undo cancels the step for --abort. SafeToUndo probes first and returns
	// why not (the worktree has new commits); nil Undo means the step can't
	// be undone, and abort stops there.
	Undo       func(ctx context.Context, r *Run[In]) error
	SafeToUndo func(ctx context.Context, r *Run[In]) error
}

// Flow is a named, versioned plan. Plan must depend only on In, so the same
// input gives the same steps on resume; decisions that read the world are
// made before Start and stored in In.
type Flow[In any] struct {
	Name    string
	Version int
	Plan    func(in In) []Step[In]
	// Compatible lists older versions whose stored plans this binary can
	// still run (same step names, or known renames). Anything else stops.
	Compatible map[int]func(stored []string) ([]string, error)
}

// Run is one execution, as a step sees it.
type Run[In any] struct {
	ID    string
	In    In
	Actor event.Actor
	// Output decodes an earlier step's recorded output.
	Output func(step string, v any) error
}

// Journal is the store of runs, opened on wisp's database.
type Journal struct{ /* *store.Store, self Owner, alive Alive, now func() time.Time */ }

func New(st *store.Store, self Owner, alive Alive, now func() time.Time) *Journal

// Start records the run, its plan and its subject locks, owned by this
// process, and runs it forward. It returns *Busy if a subject is held by an
// unfinished run, and *Stopped if a step stopped the run.
func Start[In any](ctx context.Context, j *Journal, f *Flow[In], in In, actor event.Actor, subjects ...string) (string, error)

// Continue claims a stopped or orphaned run and runs it forward from its
// first step that isn't done, probing any step left started.
func Continue[In any](ctx context.Context, j *Journal, f *Flow[In], id string) error

// Abort claims the run and undoes its done steps in reverse order, each
// only after its SafeToUndo passes. A step that can't be undone stops the
// abort with *Stopped.
func Abort[In any](ctx context.Context, j *Journal, f *Flow[In], id string) error

// Skip marks one stopped step skipped (the user did it by hand), then the
// run can continue. It's git's --skip.
func (j *Journal) Skip(ctx context.Context, id, step string) error

// Handoff gives a run to another process, such as the detached _cleanup.
// The child calls Continue; the parent stops touching the run.
func (j *Journal) Handoff(ctx context.Context, id string) error

// Reads, for the CLI, the picker and doctor.
func (j *Journal) Open(ctx context.Context) ([]Info, error)             // every unfinished run
func (j *Journal) ForSubject(ctx context.Context, subject string) (*Info, error)
func (j *Journal) Get(ctx context.Context, id string) (Info, []StepInfo, error)
func (j *Journal) Prune(ctx context.Context, finishedBefore time.Time) (int, error)

type Info struct {
	ID, Flow, Task string
	State          string // running | stopped | aborting
	Orphaned       bool   // running, but its owner is gone
	StopReason     string
	Hint           string // the command that resumes it
	Done, Total    int
}

// Errors.
type Busy struct{ Subject string; Run Info }          // another unfinished run holds the task
type Stopped struct{ Run Info; Step, Reason string }  // stopped; Run.Hint says what to run
// Retryable wraps an error a step may retry in place, a few times with
// backoff (git's index.lock, a tmux server starting). Any other error stops.
func Retryable(err error) error
```

### How a run proceeds

1. **Validate before Start.** Name checks, "repo not found", "path already exists" and the `refuse*` guards stay ahead of the journal. They have no effects, so they don't need recording, as with Brandur's initial bookkeeping.
2. **Start**, in one immediate transaction: insert `flow_runs` with this process as owner, insert every `flow_steps` row as `pending`, insert `flow_locks`. A primary-key conflict on `flow_locks` returns `*Busy`, carrying the run that holds the task.
3. **For each step not done:**
   - *Local:* one transaction runs `Tx` and `Done` and marks the step `done`.
   - *Effect:* call `Probe`. If `Present`, mark it done with `Done` and don't run `Do`. Otherwise mark it `started` (attempts + 1) and commit, run `Do`, then mark it `done` with `Done` in one transaction.
   - *Blind:* mark `started` and commit, run `Do`, then mark `done`.
4. **Errors.** A `Retryable` error is retried in place up to 3 times with short backoff and jitter. Any other error marks the step `failed`, sets the run `stopped` with a reason and a hint, clears the owner, and returns `*Stopped`. No background retry: the person at the terminal decides, as with git.
5. **Every write is fenced.** Step updates are written as `UPDATE flow_steps … WHERE run_id = ? AND EXISTS (SELECT 1 FROM flow_runs WHERE id = ? AND epoch = ?)`. A zero row count means another process claimed the run: stop at once, without running further effects.
6. **Finish**, in one transaction: run `done`, `finished_at` set, locks deleted.

**Claiming** (used by Continue, Abort and Handoff). Read `owner_pid`, `owner_started` and `epoch`. If an owner is set and `Alive(owner)`, return `*Busy`. Otherwise run `UPDATE flow_runs SET owner_pid = ?, owner_started = ?, epoch = epoch + 1 WHERE id = ? AND epoch = ?`. If no row changed, someone else claimed first, and the claim fails. Liveness comes from the operating system, not a lease, so no timeout needs tuning (River's one hour, go-workflows' one or two minutes). A process killed with `kill -9` is seen as dead at once.

**Who notices an unfinished run.**

- **The same command again.** `wisp add cache-tab` while an add of cache-tab is unfinished continues it if the input matches, like reusing an idempotency key. If the input differs, wisp refuses and shows the hint.
- **Any other command on that task** gets `*Busy` with the git-style message: "wisp add of cache-tab stopped at worktree:web (git: …). Run `wisp add cache-tab --continue`, or `--abort`."
- **The picker and `wisp list`** show a badge from `Journal.Open`. They never resume a run themselves: resuming runs effects, and those belong to a command the user asked for.
- **`wisp doctor`** lists every unfinished run and also reconciles drift with the same probes.

**Concurrency in practice.** Two `wisp` processes on different tasks don't interact: each run has its own row and its own subject. Two on the same task: the second gets `*Busy`. The picker only reads, and WAL lets it read while a run writes. No transaction ever spans a git or tmux call, so the 5-second busy timeout is enough. The existing `migrate.lock` flock can go: the subject lock covers per-task exclusion. If migrate needs "one migrate at a time" overall, it takes a `migrate` subject as well.

### How a step proves its effect

Probes check the result the next step depends on, not "the command returned 0".

| Step | Probe returns Present when | Unknown when |
|---|---|---|
| `worktree:<repo>` | `<path>` exists, `git -C <path> rev-parse --show-toplevel` is `<path>`, `HEAD` is on branch `<name>`, and the repo's `git worktree list --porcelain` lists `<path>` | the path exists but isn't that worktree (a half-made checkout, or the user's folder) |
| `session` | `tmux has-session -t =<name>` and its `@ws_session` is the task's ID | a session of that name exists with another `@ws_session` |
| `windows:<repo>` | every window the spec names exists in the session | never; missing windows are made, which is idempotent |
| `setup-window:<repo>` | a `setup_runs` row exists for this run's recorded ID and its window exists, or the row has finished | never |
| `stop-session` | no session `=<name>` | never |
| `move-folder` | `from` is gone and `to` is the same worktree (`movedHere`, `sameWorktree` today) | both exist, or neither |
| `repair:<repo>` | the repo's `git worktree list` shows the new path | — |
| `trash:<repo>` | the original path is gone, and the recorded trash entry exists or was purged | the path still exists but the trash entry exists too |
| `delete-branch:<repo>` | `git rev-parse --verify refs/heads/<branch>` fails | — |
| `brief`, `settings` | file contents match (hash in output) | — |
| user hooks | can't be probed: Blind, `OnResume: Rerun`, and wisp's docs say hooks may run again after a crash, as Temporal and DBOS say of activities | — |

Inputs that would make a retry differ are fixed at plan time and stored in `input`: trash entry names (they include a time), the base commit the worktree starts from, and whether the session counts as fresh. Outputs that later steps need are stored per step. One example: the terminals migrate switched away from. Today those live only in memory (`clients` in `migrateMove`) and are lost if migrate dies.

### `wisp add` as steps

Input: `{name, task_id?, repos: [{name, dir, path}], base_ref, base_commit, about, brief_text, fresh, resume_stopped, agent}`. Everything read from the world (whether the session runs, which repos are already in the task) is decided before `Start`. Subject: `task:<name>`.

| # | Step | Kind | Undo for `--abort` |
|---|---|---|---|
| 1 | `record:<repo>`: task and worktree rows (`CreateInTask`), per repo | Local | delete the rows |
| 2 | `hook-before-worktree-create:<repo>` | Blind | none |
| 3 | `worktree:<repo>`: make the folder, `git worktree add -b <name> <path> <base_commit>`. Done writes `worktree_added` (and `task_created` on the first) | Effect | `SafeToUndo`: clean, HEAD still `base_commit`, no other branch checked out. Undo: remove the worktree and branch |
| 4 | `hook-after-worktree-create:<repo>` | Blind | none |
| 5 | `brief`: write `BRIEF.md` | Effect | delete if unchanged |
| 6 | `about`: set the outcome line | Local | none needed |
| 7 | `settings`: `writeTaskSettings` | Effect | leave it |
| 8 | `unarchive`, when resuming a stopped task: clear archived, `task_resumed` event | Local | — |
| 9 | `hook-before-session-create:<repo>`, when fresh | Blind | none |
| 10 | `setup-begin:<repo>`: insert the `setup_runs` row; output is its ID | Local | mark it cancelled |
| 11 | `session`, when fresh: `openWindows`, `@ws_session`; or `windows:<repo>` when joining a live session | Effect | kill the session if it's ours and no agent pane is busy |
| 12 | `tag-panes` | Effect (idempotent) | — |
| 13 | `setup-window:<repo>` | Effect | close the window |
| 14 | `hook-after-session-create:<repo>`, `hook-after-worktree-ready:<repo>` | Blind | none |

Attaching the terminal and telling an agent what happened are not steps. They happen after the run finishes, only in the command the user ran, so a resumed run never steals the screen. The hand-written undo in `command/task.go:303-323` goes away: a failure at step 3 stops the run with the row in place, and `--abort` deletes it.

### `wisp remove` as steps

Input: `{task_id, name, worktrees: [{id, repo, path, repo_dir, branch, number}], whole_task, delete_branch, trash: {<repo>: entry name}}`. The guards (unsaved work, main checkout, agent permissions) run before `Start`. Subject: `task:<name>`. The command starts the run, then hands it to the detached `_cleanup <run-id>`, which calls `Continue`. If `_cleanup` dies, the run is orphaned, and the next `wisp remove <name>` or `wisp doctor` continues it. Remove goes forward only. Once the folder is in the trash, `--abort` isn't offered.

| # | Step | Kind |
|---|---|---|
| 1 | `hook-before-worktree-remove:<repo>` | Blind |
| 2 | `hook-before-session-remove`, when the whole task goes | Blind |
| 3 | `close-windows:<repo>`, or `stop-session` for the whole task | Effect |
| 4 | `stop-listeners`, when the task's last worktree goes | Effect (probe: nothing listens in the port block) |
| 5 | `trash:<repo>`: rename into the trash under the recorded name | Effect |
| 6 | `forget:<repo>`: `git worktree prune` for that path | Effect |
| 7 | `delete-branch:<repo>`, with `--delete-branch` | Effect. "Not merged" marks it skipped with the message, and doesn't stop the run |
| 8 | `forget-records:<repo>`: setup logs, the worktree row, `worktree_removed` and `task_removed` events, one transaction | Local |
| 9 | `task-folder`: remove the empty task folder | Effect |
| 10 | `hook-after-session-remove`, `hook-after-worktree-remove:<repo>` | Blind |

Emptying the trash stays outside the journal. `_purge` already reconciles the trash folder, so the flow only starts it.

### `wisp migrate` as steps

Input: `{task_id, name, from, to, folder, repo_dirs, agent_window, had_session}`. `name` replaces `migrate_name`. Subject: `task:<name>`, plus `task:<old name>` when it changes.

| # | Step | Kind | Replaces today | Undo for `--abort` |
|---|---|---|---|---|
| 1 | `snapshot`: `captureSnapshots` | Effect (idempotent) | — | — |
| 2 | `switch-clients-away`: output is the client list | Effect | in-memory `clients` | switch them back |
| 3 | `stop-session` | Effect | `migrate_rebuild = 1` once done | start the session where it was |
| 4 | `move-folder` | Effect | `moveFolder` | `SafeToUndo`: `to` is ours and `from` is free. Undo: `moveBack` |
| 5 | `repair:<repo>`: `git worktree repair <to>` | Effect | inline loop | repair the old path |
| 6 | `link-transcripts` | Effect (idempotent) | — | leave the links |
| 7 | `move-records`: `task.Migrate` and the `migrated` event, one transaction | Local | `migrate_finish = 1` once done | none: abort isn't offered after this step |
| 8 | `remove-old-dir` | Effect (idempotent) | — | — |
| 9 | `settings` | Effect | `migrateFinish` | — |
| 10 | `start-session`, when step 3 ran | Effect | `restartSession` | — |
| 11 | `switch-clients-back`: uses step 2's output; a failure is skipped with a message | Effect | `restartSession` | — |

The ad-hoc `fail` closure in `migrateMove` (`command/migrate.go:686-803`), which restarts the session where it was, becomes `Abort` running steps 4 and 3 in reverse, each probed first. Moving the three columns over is one schema migration. It creates the tables and turns each task row with `migrate_*` set into a stopped `migrate` run whose steps 1-3 are `done` when `migrate_rebuild` is set and 1-7 when `migrate_finish` is set. The columns are dropped in a later migration.

### Versioning a flow

- A step's name is its identity. Reordering steps that are all still pending is harmless. Renaming a step, or putting a new step before steps that old runs have done, bumps `Version`.
- On `Continue`, the engine loads the stored plan. If `version` equals the flow's, or appears in `Compatible` with a mapping, it runs. Otherwise the run stops with "this run was started by an older wisp; finish it by hand or `--abort`", and `wisp doctor` reconciles. That's DBOS's version check, with the stored plan in place of a code hash.
- Adding an optional step at the end needs no bump: old runs that never planned it just don't run it.
- Probes make most mismatches harmless anyway. A new binary that re-checks a done step only finds its effect present.

### What stays a reconcile

`wisp doctor`, which can also run at the end of `wisp list --check`:

- worktree rows whose folder is gone (today's `missing` flag);
- git worktrees registered but missing (`ForgetMissing`);
- task rows whose session died, which is already what dormant and resume rely on;
- orphaned runs, listed with their hints and never resumed automatically;
- trash left unpurged (`_purge`).

It uses the same probe functions as the flows. A drift fix that has side effects (recreating a session) goes through a flow of its own, so it is journaled too.

## Open questions

- **Should rerunning the same command continue automatically, or need `--continue`?** Automatic continue suits `remove` (the intent is clear) and is how idempotency keys behave. For `add` with changed flags it must refuse. Starting with "same input continues, different input refuses" seems right, but users might be surprised that a second `wisp add` runs hooks they thought had run.
- **Should Blind hooks default to `Rerun` or `Ask`?** Rerun matches Temporal and DBOS and keeps resumes unattended, but wisp has never told users that hooks may run twice. `Ask` is safer for a first release.
- **Does the subject lock belong on the task name or the task ID?** A new task has no ID before step 1, and rename changes the name. Locking on the name and having rename hold both names covers both. Would an ID-based lock added after step 1 be simpler?
- **Should the picker offer continue and abort keys?** It would make orphaned runs visible and fixable in one place. But the picker process would then run effects, and its output has nowhere to go but a log.
- **Restore** wasn't laid out here. It is many short per-pane steps with probes against tmux, which fits the same engine. Worth a separate pass once add, remove and migrate are moved over.
