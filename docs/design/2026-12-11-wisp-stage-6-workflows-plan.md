# wisp stage 6: workflows, in-process

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `add`, `remove`, `migrate`, `archive` and `rename` run as workflows. A run's plan, its caller and its environment are saved when it starts. Each activity is checkpointed as it goes, and an activity before the pivot is undone when the run is cancelled or fails. After the pivot the run is only finished. A run stops and waits for you (it is **parked**) rather than decide for you. The CLI process runs the workflow; stage 7b moves the same engine into the daemon. This replaces `add`'s delete-on-failure, the detached `_cleanup` and `_migrate`, and `migrate`'s three progress columns. What you see stays the same, except where Decisions 22–30 say otherwise.

**Architecture:** Five PRs. Each is merged and installed before the next starts, and each leaves wisp working.
- **6a, the engine and its surface** (Tasks 105–111):
  - the caller travels in the `context.Context`, and `check.Check` reads it from there and refuses when there is none;
  - migration 19 adds `workflow_run`, `workflow_activity`, `workflow_lock` and `event.run_id`;
  - `domain-platform-workflow` holds the engine: plans, checkpoints, retries, the pivot, undo, parking, versions and the 30-day cleanup;
  - `command` runs it in-process: Ctrl-C, the hand-off to a detached `wisp _run`, and interrupted runs;
  - `wisp workflow list|show|resume|cancel`;
  - `view` reads runs, and `list`, `info` and the picker show them.

  No command runs a workflow yet.
- **6b, `add`** (Tasks 112–114): the domain services `add` calls check the policy; `domain-orchestration/add` is the workflow; `wisp add` runs it, and delete-on-failure goes.
- **6c, `remove`** (Tasks 115–117): the same for `remove`, with the pivot at the trash; `_cleanup` goes.
- **6d, `migrate`** (Tasks 118–119): the workflow, and migration 20, which turns the three progress columns into parked runs and drops them; `_migrate` goes.
- **6e, `archive`, `rename`, docs and a rehearsal** (Tasks 120–123).

**Tech Stack:** Go 1.26, sqlc 1.31.1 through mise, `modernc.org/sqlite` (WAL), the existing sandbox (`command/sandbox_test.go`: a private `-L` tmux server and git in a temp folder per test), `tools/deplint`.

**Spec:** `docs/design/2026-12-09-wisp-layered-architecture-design.md`:
- "Writing: workflows": the engine, its tables, activity kinds, running, environment, resuming, the pivot, parked runs, end states, upgrades, and what workflows replace;
- "Events": a lower domain writes its event in the same transaction as its change; `workflow_run` and `workflow_activity` are kept 30 days after an end state, and their events for good;
- "Who is calling": `Actor` in the context, fail closed, and the scope table;
- "Getting there, in stages", item 6: "**Workflows**, running in-process at first: `add`, `remove`, `migrate`, then the rest. Migrate's columns converted.";
- "Calls made for the build" 4 (setup stays in its window; teardown in `remove` is unchecked and waited for) and 5 (scope is worked out at the edge; a resumed run works it out again);
- "Left to the builder": retry and backoff numbers, time limits after a pivot, the exact error codes, and "how each stage's temporary seams look (for example in-process workflows before the daemon)".

Research: `docs/research/2026-12-10-journals-for-resumable-flows.md`.

The previous plan is `2026-12-11-wisp-stage-5-composer-plan.md` (Tasks 94–104), whose shape this one follows. Stage 7a (`2026-12-11-wisp-stage-7a-daemon-foundation-plan.md`) landed beside it.

**Starts after:** 5c (`arch/5c-view-picker`), merged. On 2026-12-11 `origin/main` was `947c988` (`Merge pull request #39 from yfarge/arch/5b-view-composer`), and 5c was in review at `b7d185f`. Measurements below are from those trees. Branches, each from `origin/main` after the previous one merges: `arch/6a-workflow-engine`, `arch/6b-workflow-add`, `arch/6c-workflow-remove`, `arch/6d-workflow-migrate`, `arch/6e-workflow-archive-rename`. Paths are from the repo root. The repo has no `CLAUDE.md` or `AGENTS.md`.

## What was measured

### What exists

| Piece | On `947c988` |
|---|---|
| `lib/domain-platform-workflow` | `run`, `activity` and `lock` are each a `doc.go`. Folder rules: `run: [activity]`. |
| `lib/domain-orchestration` | `add`, `remove`, `migrate`, `archive`, `rename`, `restore`, `resume` and `prune` are each a `doc.go`; `view` is the composer. Folder rules: every folder `['-']`, except `prune: [archive, remove]`. |
| Schema | 18 migrations; the newest is `18 pending-notification`. `task` still has `migrate_rebuild`, `migrate_finish` and `migrate_name` (migration 5). `event` keeps its old shape: an integer `id`, `kind`, and the actor in columns. |
| `common/actor` | `Actor{Kind, Task, TaskID, Pane, Scope}`. Nothing puts it in a context. |
| `domain-platform-policy/check` | `Check(a actor.Actor, resource, action string, f Facts) error`, deny-only. Only `command` calls it, through `refuseAgent` (20 calls). No domain service checks the policy, and none takes a context. |
| `common/errs` | Five codes. Stage 4 said `parked` comes with stage 6. |
| `common/qid` | Entities `task`, `worktree`, `pane`, `agent`. |
| `wisp doctor` | Doesn't exist. |
| Detached work | `remove` spawns `_cleanup` (log `cleanup.log`) when it would close its own window or session. `migrate` spawns `_migrate` (log `migrate.log`) for the task it runs in. `archive` from inside its own session kills that session last and dies with it. |
| Event writes | `recordEvent` writes through `st.DB`, after the change's transaction, in 16 places. `eventlog.Find` has one caller (`migrate`'s `movedAs`). |

### Where each command's steps live

| Command | Code | Shared with commands that stay in `command/` |
|---|---|---|
| `add` | `command/task.go` `addTask` (≈280 lines) | `buildSession`, `startAgents` (restore), `openWindows`, `taskWindows` (restore), `beginSetup`, `openSetupWindow` (setup, resume, restore), `writeTaskSettings` (resume), `tagPanes`, `setSessionTag` |
| `remove` | `command/remove.go` `RunRemove`, `cleanup`, `deleteRecords` | `startPurge`, `setupEnv` |
| `migrate` | `command/migrate.go` `migrateOne`, `migrateMove`, `migrateFinish`, `restartSession` | `buildSession`, `captureSnapshots`, `linkClaudeProjects` (rename) |
| `archive` | `command/archive.go` | `captureSnapshots` |
| `rename` | `command/rename.go` | `linkClaudeProjects`, `runHooks` |
| `prune` | `command/prune.go` | runs `wisp archive` and `wisp remove` as child processes (`runWs`) |
| `resume`, `resume --all` | `command/resume.go`, `command/restore.go` (878 lines) | owns `buildSession`, `startAgents` |

The root `config` package, `taskhook` and `restore.go` sit above the domains, and `domain-orchestration` may not import them.

### What tests pin today

- `command/testdata/exits.golden`: 75 cases. Six of them name `_cleanup` or `_migrate`: `usage _cleanup`, `usage _migrate`, `refused: _cleanup`, `refused: _migrate`, `usage: _cleanup's id` and `usage: _migrate's id`.
- `command/testdata/reads.golden` (stage 5): `list`, `info` and picker frames. No fixture task has a run.
- `add_e2e_test.go`: `TestAnAddThatCantBeRecordedLeavesNoWorktree`, `TestAFailedWorktreeLeavesNoRecord`. `remove_e2e_test.go`: `TestAFailedRemoveFromInsideTheSessionIsLoggedAndShown` (the tmux message names `cleanup.log`), `TestAFailedTeardownKeepsTheWorktree`. `migrate_e2e_test.go`: `TestMigrateFinishesAMoveInterruptedAfterTheRename`, `TestMigrateRebuildsASessionItStoppedBeforeTheInterruption`, `TestMigrateFinishesATaskWhoseRecordsMovedBeforeTheInterruption`, `TestMigrateRunFromInsideATaskMovesItLast`.

## Decisions

### The engine

1. **Tables (migration 19).** Singular names. Every column the spec lists, plus what the CLI needs to show a run.
   - `workflow_run`:
     - `id` (`qid::run:…`, CHECK), `display_id`;
     - `workflow`, `version`;
     - `task_id` (a plain qid with no foreign key, so the run outlives its task) and `task` (its name when the run started);
     - `input` (JSON);
     - `caller` (the actor's JSON, without scope) and `env` (JSON, NULL once ended);
     - `state`: `running`, `undoing`, `parked`, `completed`, `cancelled` or `failed` (CHECK);
     - `pivot` (the pivot's seq, NULL for none), `reason` (why it parked), `error`;
     - `makes_task` (0 or 1: the run makes the task it locks, Decision 10);
     - `owner_pid`, `owner_started`, `epoch`, `cancel` (0 or 1);
     - `started_at`, `updated_at`, `ended_at`.
   - `workflow_activity`: `run_id` (foreign key, `ON DELETE CASCADE`), `seq`, `name`, `kind` (CHECK), `args` (JSON), `state` (`pending`, `started`, `done`, `failed`, `undone`, `skipped`), `attempts`, `output` (JSON), `error`, `started_at`, `finished_at`. Primary key `(run_id, seq)`.
   - `workflow_lock`: `key` (a task's qid) primary key, `run_id` unique, foreign key with cascade.
   - `event.run_id TEXT`, added with `ALTER TABLE` (Decision 31).
   - Each table has one owner folder: `run`, `activity` and `lock`. Each folder has its own `queries.sql`.
2. **A plan is saved whole when the run starts.**
   - A workflow's `Plan` returns its steps, each a registered activity name with JSON args, and the name of its pivot.
   - Resuming looks each activity up by `(workflow, version, name)` in the registry.
   - Workflows are ordinary Go and nothing is replayed, so an activity reads earlier activities' outputs from `Call.Outputs`, never from Go variables.
3. **Activity kinds.**
   - **Local**: `Do` gets the transaction its checkpoint commits in. Events it writes there (`log.RecordIn`) commit with it, so the `event` table is the outbox. A local activity is never `started`; it is done or it isn't.
   - **Checked**: the engine commits `started` before `Do`. On resume it calls `Probe`, which answers `Happened`, `NotHappened` or `Unknown` (`lib/common/probe`). `Happened` marks it done without running it, `NotHappened` runs it, and `Unknown` parks the run. Probes are functions of the domain that owns the thing they check, such as `worktree.CheckedOut(path, branch)`.
   - **Unchecked** (scripts: teardown, rename hooks): `started` is committed before `Do`. On resume it runs again, and the run's output says `wisp: ran <name> again: it may have run before`.
4. **Claiming and the epoch.**
   - A process claims a run by compare-and-set: `UPDATE … SET epoch = epoch + 1, owner_pid = ?, owner_started = ? WHERE id = ? AND epoch = ?`.
   - It may claim only an unowned run, or one whose owner has stopped. A process counts as stopped when no process has that pid with that start time (`process.Alive`), so a reused pid doesn't count as the owner.
   - Every later write carries `AND epoch = ?`. A write that changes no row means another process took the run, so the engine stops with `run.ErrLostClaim` and writes nothing more.
5. **Retries.**
   - Local and checked activities whose error has no code (`internal`) are tried 3 times in all, after waits of 500 ms and then 2 s, each saying `wisp: <activity> failed (<err>); trying again in <wait> (<n> of 3)` on stderr.
   - A coded error (`usage`, `not_found`, `refused_for_agent`, `conflict`) fails at once.
   - Unchecked activities are never retried by the engine: a script may not be safe to run twice in a row.
6. **The pivot and undo.**
   - **Before the pivot**, a failure or a cancel undoes the done activities in reverse. A `started` checked activity is probed first and undone only if it happened.
   - An activity that fails *at* the pivot hasn't passed it, so its run is undone.
   - Each `Undo` checks before it destroys anything. When it finds changed or unexpected state it returns a `conflict`, and the run parks.
   - **At and after the pivot**, an activity is retried, then the run parks.
   - **Time limit:** after the pivot, an activity runs with a 10-minute deadline (`Def.Limit` overrides it). Past it, the run parks with `ran past its 10m limit`. Scripts get the deadline through `scripts.RunContext`, which ends the process group the run started. Before the pivot there is no limit: you can press Ctrl-C.
   - An activity marked `BestEffort` (branch rename, Claude folder links, purge) turns a failure into a warning on stderr and counts as done, as today's code does.
7. **Parked runs.** A run parks, keeps its lock, and returns a `parked` error when:
   - an undo would destroy your work;
   - a probe finds neither outcome;
   - an activity after the pivot keeps failing after its retries, or runs past its limit;
   - the run's version isn't in this build;
   - you press Ctrl-C twice (Decision 13).

   You act on it with `wisp workflow show|resume|cancel <id>`.
8. **End states and cleanup.**
   - The end states are `completed`, `cancelled` (undone) and `failed` (an activity failed, and undo ran).
   - At an end state the engine, in one transaction, sets `ended_at`, wipes `env`, releases the lock, and deletes every run that ended more than 30 days before (`run.Sweep`). Their events stay.
9. **Versions.** Each workflow declares `Version`, which starts at 1. A change to a workflow's activities that a run already saved couldn't follow raises it, and the registry keeps the old version's activities while a build may meet its runs. A run whose version this build doesn't have parks with `this build has no <workflow> v<N>`.
10. **Caller and environment.**
    - `Start` refuses a context with no actor (`check.ErrNoCaller`). It stores the actor's JSON as `caller`, without its scope.
    - Before each activity the engine puts the run's caller back into the context, with its scope worked out again through `Options.Scope`. Orchestration supplies `subtasks.Scope` for an agent and an empty scope for the user. So an agent's run is checked as that agent, and a sub task an earlier activity made is in its scope.
    - A run that makes the task it locks (`makes_task`: `add` of a new task) has that task in its caller's scope from its first activity, before the row exists. Starting a task is in the scope table for every agent, an agent outside any wisp pane included, and acting on the task it is making is part of starting it. Without this, an agent with no task could create the records and then be refused its own checkout.
    - `env` is the starting process's environment. Any process that later executes the run is started with it, less `CLAUDECODE` (Decision 11). The engine wipes it at the end state. `wisp.db`'s folder is mode 0700. Backups taken while a run is unfinished hold its environment (Question 9).
    - The engine also puts the run's id in the context (`log.WithRun`), so `log.RecordIn` writes it to `event.run_id`.

### Running in-process

11. **Who executes a run.**
    - The CLI that starts a run executes it, in the foreground, in its own process.
    - **The hand-off:** the CLI first switches its terminal away, as today, when the run would stop the session or window the CLI runs in. That is `remove` (today's `_cleanup` condition), `archive` of its own session, and `migrate` of its own task. It then starts the run and spawns `wisp _run <run id>` detached, with the run's environment less `CLAUDECODE`, appending to `runs.log` in the state folder, and returns.
    - When a detached `_run` ends failed or parked, it shows `wisp: couldn't finish <workflow> of <task>: <err>; wisp workflow show <display id>` in tmux until a key, as `_cleanup` does today.
    - Any other process that resumes a run does so in a foreground child, `wisp _run <run id>`, started with the run's environment. The parent waits for it and passes its output through.
    - `_run` refuses agents (`workflow/run`), as `_cleanup` does today. Its caller comes from the run's row, never from its own process.
12. **Interrupted runs before the daemon.** A run is **interrupted** when it is `running` or `undoing` and its owner process has stopped: a terminal closed, the machine slept and was killed, or a third Ctrl-C. Recommended (Question 1):
    - **The next command that needs that task's lock resumes the interrupted run first**, in a foreground `_run` child, under the run's own caller and environment. It prints `wisp: finishing the <workflow> of <task> that was cut short (run <display id>)`, then does its own work.
    - It does so only when the new command's caller is the user or the run's own caller. Otherwise it fails with `conflict: <task> has an unfinished <workflow> started by <caller>; ask the user`.
    - Reads (`list`, `info`, the picker, `wisp workflow list`) never resume; they show the run as interrupted.
    - Before the pivot, resuming goes forward, as the daemon will do in 7b at start. A run that parks or fails while resumed stops the new command with that error.
    - Rejected:
      - **Park it, always.** It's safest, but a closed terminal during `wisp add` would leave you a run to resume by hand for something the next command can finish.
      - **Only the same command resumes it.** `wisp archive X` killed by its own session, followed by `wisp resume X`, would then be refused.
13. **Ctrl-C.**
    - **First Ctrl-C before the pivot:** `wisp: cancelling: finishing <activity>, then undoing`. The current activity finishes, the done ones are undone, and the CLI exits 1 with `wisp: cancelled: <workflow> of <task> undone`.
    - **First Ctrl-C at or after the pivot:** `wisp: past the point of no return; finishing`. The run goes on.
    - **Second Ctrl-C.** In-process there is no daemon to keep the run going, so it can't stop watching and leave the run running. Instead it stops the run after the current activity and parks it with reason `stopped by Ctrl-C`. It says `wisp: stopping after <activity>; wisp workflow resume <id> goes on`, adding `, wisp workflow cancel <id> undoes it` before the pivot, and exits 1 with the `parked` code.
    - **Third Ctrl-C:** Go's default. The process dies and the run is interrupted (Decision 12).
    - **SIGHUP and SIGTERM** (a terminal closed, a shutdown): stop after the current activity and release the run (no owner), so the next command finishes it (Decision 12).
    - A terminal's Ctrl-C reaches its whole foreground process group. So scripts a run starts (teardown, rename hooks) get their own process group and no terminal input, as `_cleanup`'s scripts have today, and finish the activity. git and tmux calls stay in the group, because git may ask for a password: Ctrl-C can end a git call, and its probe then judges what happened.
14. **One run per task.** `workflow_lock` holds one unfinished run per task id.
    - A new run on a task whose run is owned by a live process fails with `conflict: <task> is busy: <workflow> run <display id> (pid <n>)`.
    - On a parked run it fails with `parked: <task> has a parked <workflow> run: wisp workflow show <display id>`.
    - On an interrupted run, Decision 12 applies.
    - `add` of a new task locks the task id its plan gives the new task. Two `add`s of one new name are then told apart by today's unique name, in the `records` activity.

### Policy and the caller

15. **Every domain service an activity calls checks the policy, with the caller from the context.**
    - `actor.With(ctx, a)` and `actor.From(ctx)` carry the actor.
    - `check.Check(ctx, resource, action, facts)` reads the actor from the context and fails closed: with none it returns `check.ErrNoCaller` (code `internal`; it is a bug, never a user's error).
    - Today's `Check(a, …)` becomes `CheckActor`, which `refuseAgent` calls. The commands keep their early checks, so a refused agent leaves no run row.
    - The services check the keys the commands already check. The plan adds no rule that grants anything; it adds `session/stop` and four `workflow/` keys:

      | Service | Key | Facts it fills |
      |---|---|---|
      | `task.CreateRecords` for a new task, `task.MakeFolder` | `task/create` (not in the file: any caller with an actor) | — |
      | `task.CreateRecords` joining a task, `worktree.Record`, `worktree.Checkout` | `task/add-repo` | `Task` |
      | `runs.BeginIn` | `task/setup` | `Task` |
      | `task.SetAboutIn` | `task/set-about` | `Task` |
      | `runs.Teardown`, `session.CloseRepoWindows`, `worktree.Uncheckout`, `worktree.Trash`, `worktree.Forget`, `worktree.DeleteBranch`, `worktree.DeleteRecord`, `runs.DeleteFor`, `runs.DeleteRun` | `worktree/remove` | `Task`, `Worktree`, and `AddedByTask` read from the worktree's `added_by` |
      | `worktree.Trash` with `force` | also `worktree/force-remove` | — |
      | `task.DeleteRecords`, `task.RemoveFolder`, `task.RemoveFolderIfEmpty`, `ports.FreeIn`, `ports.StopListeners`, `session.DeleteRecord` | `task/remove` | `Task` |
      | `session.Stop` | `session/stop` (new: agents refused when `not_sub_task`, "it stops every agent in the task") | `Task` |
      | `task.SetArchivedIn` | `task/archive` | `Task` |
      | `task.MoveFolder`, `task.MoveRecords`, `worktree.Repair`, `session.RenameIn`, `snapshot.MoveDirsIn`, `agent.MoveResumeDirsIn` | `task/migrate` or `task/rename`, by the `why` argument¹ | `Task` |
      | `task.RenameRecords`, `worktree.RenameBranch` | `task/rename` | `Task` |
      | `wisp workflow resume`, `cancel` | `workflow/resume`, `workflow/cancel` (new: agents refused when `not_its_run`) | `RunTask` |
      | `wisp workflow cancel --abandon`, `wisp _run` | `workflow/abandon`, `workflow/run` (new: agents always refused) | — |

      ¹ `MoveFolder`, `MoveRecords` and `Repair` serve both `rename` and `migrate`. They take a `why` of `Rename` or `Migrate` and check that row's key. A workflow can't pass a weaker one: `task/migrate` refuses every agent, and `task/rename` refuses one outside its sub tasks.

      `session.RenameIn`, `snapshot.MoveDirsIn` and `agent.MoveResumeDirsIn` joined this row in Task 118 (finding 10). `task.MoveRecords` moves only the task's own records, since `domain-task` can't import `session` or `agent`; `migrate`'s `records` step calls the three beside it, in the run's transaction. The `why` type is `check.Why`, in `domain-platform-policy`, which every domain may import.

      And the `Steps` functions (Decision 16), each checking the row its workflow carries out:

      | `Steps` function | Key |
      |---|---|
      | `add`'s `Settings`, `OpenSession`, `OpenRepoWindows`; `remove`'s `OpenRepoWindows` (an undo) | `task/add-repo` |
      | `add`'s `OpenSetupWindow` | `task/setup` |
      | every `ResumeSession` (`add` of a stopped task; `remove`'s and `migrate`'s undo) | `task/resume` |
      | every `CaptureSnapshot` | `session/stop` |
      | `remove`'s `Purge` | `worktree/remove`, checked by the `purge` activity on each worktree before it calls `Purge` (`mayRemove`); `Purge` itself only refuses with no caller, since it takes no worktree to check |
      | `migrate`'s steps | `task/migrate` |
      | `rename`'s steps | `task/rename` |
    - `Facts` gains `RunTask` (the task id of the agent that started the run, `""` for the user). Condition `not_its_run`: `f.RunTask == "" || f.RunTask != a.TaskID`.
    - An activity refused mid-run isn't retried. Before the pivot its run is undone; after it, the run parks.
16. **The `Steps` seam, until 7b.**
    - Activities call domain services where the code already lives in a domain, or moves there in this stage: records, git, trash, teardown, session stop and windows close, ports.
    - Three groups of steps stay in `command`, because `restore`, `resume` and `setup` share them and stay there (Decision 17), and because they read the root `config` and `taskhook`, which `domain-orchestration` can't import:
      - opening a new session's layout (`taskWindows`, `withBrief`, `openWindows`, tags);
      - rebuilding a stopped session (`buildSession`, `startAgents`);
      - the task's Claude settings (`writeTaskSettings`), linking Claude's folders, the rename hooks, and snapshots.
    - Each workflow package declares a `Steps` struct of functions, and `command` fills it. Every `Steps` function starts with `check.Check(ctx, …)` (Decision 15's second table), so the rule holds for them too.
    - Stage 7b moves these bodies into the daemon's domains and deletes `Steps`.

### Which workflows

17. **Stage 6 converts `add`, `remove`, `migrate`, `archive` and `rename`. `prune` needs no workflow of its own. `resume`, `resume --all` and `wisp setup` wait for 7b.**
    - `add`, `remove` and `migrate` are the spec's three, and the three with today's half-done-work bugs and detached processes.
    - `archive` stops sessions from inside them, and dies with its own (as `remove` and `migrate` did). `rename` moves a folder, then git, then records, and undoes by hand on failure. Both fit the engine as it stands.
    - `prune` already runs `wisp archive` and `wisp remove` as child processes, one per answer, so each answer becomes its own run with no change to `prune`. The spec makes prune a daemon chore run as `system`; that comes in 7b.
    - `resume` and `resume --all` (restore) are forward-only. Running them again already picks up, which is the contract the spec gives them. They start agents, which 7b changes: `wisp agent <harness> --` and new token secrets on restore. `resume --all` becomes what the daemon does at login. Converting them now means converting them twice.
    - `wisp setup` starts a setup in its window. The spec's setup runs report through `wisp _setup` to the daemon (call 4), which is 7b.
    - The forward-only shape (pivot at the first activity; Ctrl-C stops after the current one) arrives with them in 7b. Nothing in stage 6 needs it.
18. **`add` has no pivot.**

    | Activity | Kind | Does | Probe | Undo |
    |---|---|---|---|---|
    | `records` | local | `task.CreateRecords`: the task row (new task) with its parent, the worktree rows, member rows, and the session row (new task); refuses a task "made or replaced meanwhile", as `addRecords` does | — | deletes the rows it made: worktrees (`worktree/remove`), and the task, its session and port block when it made the task (`task/remove`) |
    | `folder` | checked | `task.MakeFolder`; output `{made}` | the folder is a directory | removes it when `made` and empty |
    | `checkout:<repo>`, per repo | checked | `worktree.Checkout`; output `{head, branch_created}` | `worktree.CheckedOut(path, branch)`: a worktree on that branch → Happened; nothing at the path → NotHappened; anything else → Unknown | `worktree.Uncheckout`: `conflict` when it has changes or its HEAD isn't `head`; removes the worktree; deletes the branch only when `branch_created` and still at `head` |
    | `events` | local | `task_created` (new task), `worktree_added` per repo | — | `worktree_removed` per repo, and `task_removed` for a task it made |
    | `brief` | checked | writes `BRIEF.md` | the file holds the brief | removes it when unchanged |
    | `about` | local | `task.SetAboutIn`; output the old line | — | sets the old line back |
    | `settings` | checked | `Steps.Settings` | `.claude/settings.json` exists | removes it, and `.claude` when empty |
    | `resume` (the user's add to a stopped task) | checked | unarchives and records `task_resumed`, then `Steps.ResumeSession` | the session runs | `session.Stop` |
    | `keep_stopped` (an agent's add to a stopped task) | local | archives the new worktrees when the task is, as today | — | unarchives them |
    | `setup:<repo>` (a repo with setup) | local | `runs.BeginIn`; output the run id | — | deletes that run, and the port block when it took it |
    | `windows` | checked | `Steps.OpenSession` (new session) or `Steps.OpenRepoWindows` | the session runs with each added repo's windows | `session.Stop` for a session it made; else `session.CloseRepoWindows` |
    | `setup_window:<repo>` | checked | `Steps.OpenSetupWindow` | the `<repo>:setup` window exists | — (the windows' undo closes it) |

    Today's checks (name, repo found, folder free, old layout, `--brief` only for a new task) run in the CLI before `Start`, as now. Attaching and `tellAgent`'s lines run in the CLI after the run completes.
19. **`remove`'s pivot is the first `trash`.**

    | Activity | Kind | Does | Probe | Undo |
    |---|---|---|---|---|
    | `teardown:<repo>` | unchecked | `runs.Teardown` (today's teardown, with `setupEnv`) | — | none: the failure output says teardown ran (`wisp setup <task>` sets it up again) |
    | `stop` | checked | `Steps.CaptureSnapshot`, then `session.Stop` (the task goes) or `session.CloseRepoWindows` per repo | not running, or none of the repos' windows | `Steps.ResumeSession`, or `Steps.OpenRepoWindows` |
    | `trash:<repo>` (the first is the pivot) | checked | `worktree.Trash`: checks unsaved work again unless forced, then trash, or `git worktree remove` when the trash refuses; output `{entry}` | the path is gone → Happened; the path is there → NotHappened | — |
    | `forget:<repo>` | checked | `worktree.Forget` | git no longer lists the path | — |
    | `branch:<repo>` (`--delete-branch`) | checked, best effort | `worktree.DeleteBranch` (merged only, as today) | the branch is gone | — |
    | `logs:<repo>` | checked, best effort | `runs.RemoveLogs` | no log files | — |
    | `listeners` (the task goes) | unchecked, best effort | `ports.StopListeners(number)`; the number is read into the input when planned | — | — |
    | `folder` (the task goes) | checked | `task.RemoveFolder` (today's `removeTaskFolder`) | the folder is gone, or holds only other work | — |
    | `purge` | unchecked, best effort | `trash.StartPurge` | — | — |
    | `records:<repo>` (last) | local | today's `deleteRecords`, through each owner's service, with `worktree_removed`, and `task_removed` for the last | — | — |

    `records` runs last, after `purge` (ledger ruling 200, corrected by 204): the engine works out the caller's scope again before each step, from the records, so once an agent's sub task's records are gone, a step after them would be refused.

    `listeners` moves from before the trash to after the pivot: it can't be undone, so it waits until the remove can't be either. By then each worktree is in the trash, and a server started in one runs in its trash entry, so `listeners` matches the trash entries too: the one `trash:<repo>` gave, or, when a probe found the trash done, the entries `trash.EntriesOf` names for the worktree.
20. **`migrate` plans the same seven activities for every task, and its pivot is `records`.**

    | Activity | Kind | Does | Probe | Undo |
    |---|---|---|---|---|
    | `stop` | checked | when its session runs: snapshot, switch the clients away (output `{stopped, clients}`), `session.Stop` | not running | `Steps.ResumeSession`, and switch the clients back |
    | `move` | checked | `task.MoveFolder(from, to)`; output `{moved}` | `movedHere` → Happened; from there and to not → NotHappened; else Unknown | today's `moveBack` |
    | `repair` | checked | `worktree.Repair` for every worktree | each is linked at its new path | — (`move`'s undo repairs back) |
    | `links` | unchecked, best effort | `Steps.LinkConversations` | — | — |
    | `records` (pivot) | local | `migrateRecords` with the `migrated` event | — | — |
    | `settings` | checked | `Steps.Settings` | the settings file exists | — |
    | `rebuild` | checked | when `stop` stopped it: `Steps.ResumeSession`, then switch the clients back | the session runs | — |

    `links` is unchecked, not checked (finding 29): it has no probe, and a link already there stays, so running it again does no harm.

    - Input is `{task_id, name, clients, session_ran}`. `session_ran` (added in Task 118's review) says whether the task's session ran when the run started: a `stop` with no output, which a probe found done, is taken to have stopped the session only then, so a run never starts a session that wasn't running. Task 119's `RunMigrate` sets it; migration 20's runs leave it out, as each gives `stop` an output or leaves it pending. Each activity works out `from`, `to` and `folder` from the task's records and the tasks folder, as `migrateStep.place` does today. That's possible because the records move only at the pivot, and it lets a run converted from the columns (Decision 21) resume with no saved paths.
    - `wisp migrate --yes` starts one run per task, keeps `migrateLock`, and resumes a task's parked migrate run instead of starting another.
21. **Migration 20 converts the three columns once.**
    - For each task with `migrate_rebuild = 1`, `migrate_finish = 1` or `migrate_name IS NOT NULL`, it inserts a parked `migrate` v1 run: caller `{"kind":"user"}`, no environment, reason `converted from a wisp migrate that was cut short`, input `{task_id, name: migrate_name}`, and the seven activities.
    - Activity states:

      | Columns | Done | Pending |
      |---|---|---|
      | `finish = 1` | `stop` (output `{"stopped": rebuild}`) through `records` | `settings`, `rebuild` |
      | `finish = 0`, `rebuild = 1` | `stop` (`{"stopped": true}`) | the rest |
      | only `name` | — | all seven |

    - The name is `migrate_name`. With none (or `''`), it is the task's name once its records moved (`finish = 1`), else what `wisp migrate` moves it as: a lone worktree's own name (the worktree whose path is the task's folder), or the task's name.
    - Then it takes the lock for each and drops the three columns. Every activity's `Do` is safe to run again (today's code already is), so a pending one that had in fact run does no harm.
    - A task that another unfinished run already holds (a run of the task, or the task's lock) keeps that run. Its progress is dropped, and it gets an ended run instead, as a trace: a `cancelled` migrate run with the same input and its seven activities pending (its progress is in its reason alone), holding no lock, whose reason names the progress dropped and says `backups/wisp-before-20.db` keeps it (`not converted: another unfinished run held the task, so the progress of a wisp migrate cut short (rebuild, finish, name "…") was dropped; backups/wisp-before-20.db keeps it`). `wisp workflow list --all` and `wisp workflow show` keep it until ended runs are pruned.
    - `wisp migrate --yes` resumes them, as rerunning it finishes such a task today. It resumes a run in its own process, in the foreground, not in a `wisp _run` child: a `_run` of a migrate run waits for the migrate lock, which `wisp migrate` holds (finding 32).
    - Before resuming a run that hasn't moved the records, `wisp migrate` runs its own checks (the repo search, one disk, the agents). When one fails, it cancels the run only when the run has something to undo: its `stop` stopped the session or was cut short partway, or its `move` began. A run with nothing to undo stays parked, with its name, for the next `wisp migrate`.

### Visible behaviour

Each change below needs the owner's answer (Question 7). Each is pinned by a golden case or a named test.

22. **`errs.Parked`, code `parked`, exits 1** like every code. `Codes()` lists six. `apps/cli`'s table gains its row. Pinned by `TestCodes` and by the `exits.golden` cases `parked: add to a task with a parked run` and `conflict: a busy task`.
23. **The new command `wisp workflow`:** `list [--all]`, `show <id>`, `resume <id>`, `cancel <id> [--abandon]`. `<id>` is a run's display id or qid. Usage and completion gain it. Pinned by `exits.golden`: `usage workflow`, `not found: run`, `refused: workflow abandon`, `usage _run`, `refused: _run`, `usage: _run's id`.
24. **Ctrl-C** (Decision 13). Today the process dies by SIGINT, wherever it is, with no message. Pinned by `TestCtrlCBeforeThePivotUndoes`, `TestCtrlCAfterThePivotFinishes` and `TestASecondCtrlCParks`.
25. **A failed run that undid something says so.** One line before the error: `wisp: undid the <workflow> of <task> (run <display id>)`. A run that failed with nothing to undo prints today's error alone. Retries print their lines (Decision 5). Pinned by `TestAFailedCheckoutIsUndone`.
26. **`_cleanup` and `_migrate` become `_run`, and `cleanup.log` and `migrate.log` become `runs.log`.**
    - `remove`'s line `wisp: finishing in the background (log: <cleanup.log>)` becomes `wisp: finishing in the background: wisp workflow show <display id> (log: <runs.log>)`.
    - `migrate`'s background line names `runs.log`.
    - The tmux message on a background failure is Decision 11's.
    - The six `exits.golden` cases for `_cleanup` and `_migrate` go in Tasks 117 and 119. Pinned by `TestAFailedRemoveFromInsideTheSessionIsLoggedAndShown`, rewritten.
27. **`archive` from inside its own session hands off.** It prints `wisp: archiving <task> in the background; wisp resume <task> brings it back (log: <runs.log>)` instead of `wisp: archived …` before it dies. Pinned by `TestArchiveFromInsideItsSessionHandsOff`.
28. **A task with an unfinished run shows it.**
    - `wisp list`'s state cell gains `, <workflow> <state>`.
    - `wisp info` gains a `run` row: `<workflow> <state> at <activity>: <reason>; wisp workflow show <display id>`.
    - The picker's row shows `⚠ <workflow> <state>` in place of the outcome line, and its detail pane shows the `run` row. Its keys don't change.
    - `list --json` keeps its shape (stage 5, Decision 17).
    - `reads.golden` gains cases only for two new fixture tasks.
29. **Commands on a busy, parked or interrupted task** fail or finish the run first, as Decisions 12 and 14 say. Today two commands on one task run at once.
30. **A second `wisp add` of the same new name at the same moment** fails in `records` with today's message, and the loser undoes nothing. Today the loser could remove the winner's records through delete-on-failure.

### Scope

31. **The event envelope and `setup_run`'s qid wait for 7b** (Question 5).
    - Stage 3f ruled that the envelope comes "with stage 6, where local activities first commit events with their checkpoints". Stage 3e2-4 said `setup_run` would get its qid with stage 6's runs.
    - What stage 6 needs from the envelope is that each event names its run and commits with its change. `event.run_id` and `log.RecordIn` give both without rebuilding `event`.
    - The envelope's other parts (`type`, `partition_key`, `payload`, `source` with a request id, `qid::event`) serve consumers, which arrive with the daemon. Building them in 7b rebuilds `event` once, with every part filled. `setup_run` is rebuilt with `wisp _setup` in 7b for the same reason.
32. **No `wisp doctor` in stage 6.** The spec's `doctor` reports what the daemon knows: config reloads, failing consumers and parked runs. Parked runs show here in `wisp workflow list`, `list`, `info` and the picker. `doctor` comes in 7b (Question 6).
33. **What 7b inherits.**
    - The engine has no global state. `Execute` takes the run id and a channel of signals. 7b feeds that channel from `POST /v1/runs/{id}/cancel`, and `_run` and the hand-off go.
    - Claiming by epoch lets the daemon take over runs a stage-6 CLI left interrupted. Versions let it park runs it can't follow. The saved environment gives it the caller's.
    - `wire` gains run types in 7b; `view.RunRow` is already plain (stage 5, Decision 1).

## Global Constraints

- **No user-visible change except Decisions 22–30.** Everything else prints the same, byte for byte, with the same exit code.
  - `exits.golden` changes only in Tasks 110 (Decisions 22, 23), 114 (22), 117 and 119 (26). Each of those commits changes only the cases its Decisions name, and its message names them.
  - `reads.golden` changes only in Task 111 (Decision 28), and only by adding cases.
- **Tests use only the sandbox** (`command/sandbox_test.go`) **or private `-L` tmux servers.** They never touch the default tmux server. `TestMain` points `WISP_TMUX_SOCKET` at an empty folder.
- **Never signal a process you didn't start, and never kill by pattern.** A test that sends Ctrl-C or SIGKILL sends it to the exact pid of the `wisp` it started (`cmd.Process.Signal`). `waitForDetached` only waits.
- **Each migration takes the automatic `backups/wisp-before-<N>.db` copy** (19 and 20). The runner does it; a test checks the file is there.
- **No down-migrations.** Rolling a PR back means installing the previous build and `wisp db restore <wisp-before-N.db>`. Each PR body says so.
- **Every commit builds**, and these pass at every commit:
  - `go run ./tools/deplint lint`, and `diagram` with no tracked change beyond what a task regenerates;
  - `env -u TMUX -u TMUX_PANE -u CLAUDECODE go test ./... -count=1`;
  - `GOOS=linux go vet ./...`;
  - `mise exec golangci-lint@2.15.0 -- golangci-lint run ./...`;
  - `mise exec sqlc@1.31.1 -- sqlc diff`.
- **deplint passes.**
  - `domain-platform-workflow`'s folder rules become `run: [activity, lock]`, `activity: ['-']`, `lock: ['-']`.
  - `lib/common/probe` is new, under `common/*`.
  - `domain-orchestration`'s folder rules stay `['-']`: no workflow imports another.
  - Run `go run ./tools/deplint diagram` and commit the regenerated `DEPENDENCIES.md` and READMEs.
- **sqlc for queries.** Each of `run`, `activity` and `lock` has a `queries.sql`, an `internal/db` and an entry in `sqlc.yaml`. After a migration: `go test ./lib/gateway/sqlite -run TestSchemaFileIsCurrent -update`, then `mise exec sqlc@1.31.1 -- sqlc generate`. Never hand-edit generated code. Every `sqlc.arg` comes before any `sqlc.slice`.
- **Errors are typed codes from `lib/common/errs`. Only `main.go` exits.** `TestOnlyMainExits` keeps it so. The engine returns errors; a parked run is `errs.Parked`.
- **TDD.** Each task's tests come first and fail. A test that doesn't compile yet counts as failing.
- **Test-only failure points.** `builtWisp` builds with `-tags wisptest`. Only under that tag, `run`'s `failpoint_wisptest.go` reads `WISP_FAIL_ACTIVITY=<workflow>/<activity>=<fail|conflict|pause>`. `pause` writes `<state>/paused` and waits for it to be removed, so a test can signal the pid it started at a known point. Production builds have the no-op file.
- **The real machine:** never touch `~/.local/state/wisp`, `~/.config/wisp`, `~/.claude` or `~/.local/bin/wisp`, except reading the database with `sqlite3 -readonly`. Real-data checks run on a copy: `sqlite3 -readonly ~/.local/state/wisp/wisp.db ".backup <scratchpad>/real.db"`.
- **Docs:** each touched domain's `README.md` and `doc.go` say what changed, in present tense.

## Review Focus

1. **Undo never deletes work you made.** You open the new worktree while `wisp add` is still opening windows, edit a file or commit, then press Ctrl-C. The run parks with `conflict`, and the worktree and branch stay. (`TestUndoKeepsAWorktreeYouChanged`, `TestUndoKeepsACommitYouMade`, Task 113)
2. **Two processes, one run.**
   - A detached `_run` and a `wisp workflow resume` race for the same run: exactly one claims it, and the other says `run <id> is being run by pid <n>`. (`TestOnlyOneProcessClaimsARun`, Task 107)
   - A run whose owner's pid now belongs to another process (the same pid with another start time) counts as interrupted. (`TestAReusedPidIsNotTheOwner`, Task 107)
3. **A terminal closed mid-run.** SIGHUP during `wisp remove` after teardown leaves the run at a checkpoint with no owner. The next `wisp list` shows it interrupted, and the next `wisp remove` on that task finishes it without running teardown twice. (`TestAHungUpRemoveIsFinishedByTheNextCommand`, Task 117)
4. **The real database's progress columns.** Migration 20 on a copy of your database turns every task with a non-zero column into a parked run, drops the columns, and keeps `wisp-before-20.db`. A task with no flags gets no run. (`TestMigration20ConvertsTheProgressColumns`, Task 119; the rehearsal, Task 123)
5. **A resumed run is checked as whoever started it.**
   - An agent's interrupted `add` of a sub task, resumed by your next command, still runs as the agent: an activity that would act outside its scope is refused.
   - An agent can't resume, cancel or abandon your run, or run `_run`.
   - (`TestAResumedRunKeepsItsCaller`, Task 109; `TestAnAgentCantResumeTheUsersRun`, Task 110)

---

## 6a: the engine and its surface (PR `arch/6a-workflow-engine`)

### Task 105: The caller in the context; `check.Check` fails closed; `parked`; run ids; probes

**Files:**
- Modify:
  - `lib/common/actor/actor.go`;
  - `lib/domain-platform-policy/check/check.go`;
  - `lib/domain-platform-policy/policy/policy.yaml`: `workflow/resume`, `workflow/cancel`, `workflow/abandon`, `workflow/run`;
  - `lib/common/errs/errs.go`, `apps/cli/exit.go`;
  - `lib/common/qid/entity.go`;
  - `command/actor.go`: `refuseAgent` calls `CheckActor`.
- Create: `lib/common/probe/probe.go`
- Modify: `lib/gateway/process/process.go`: `Alive`, `Started`
- Test: `lib/common/actor/actor_test.go`, `lib/domain-platform-policy/check/check_test.go`, `lib/common/errs/errs_test.go`, `apps/cli/exit_test.go`, `lib/common/qid/entity_test.go`, `lib/gateway/process/process_test.go`

**Interfaces:**
- Produces:
  ```go
  // package actor
  func With(ctx context.Context, a Actor) context.Context
  func From(ctx context.Context) (Actor, bool)

  // package check
  var ErrNoCaller error // errs.Internal: "no caller in the context; refused"
  // Check is CheckActor with the actor from ctx; ErrNoCaller with none.
  func Check(ctx context.Context, resource, action string, f Facts) error
  func CheckActor(a actor.Actor, resource, action string, f Facts) error // today's Check
  // Facts gains:
  RunTask string // the task id of the agent that started a run; "" for the user

  // package errs
  const Parked Code = "parked" // Codes(): usage, not_found, refused_for_agent, conflict, parked, internal

  // package qid
  type Run struct{} // Name() "run"

  // package probe: what a domain's probe found.
  type Outcome int
  const (Unknown Outcome = iota; Happened; NotHappened)
  func (o Outcome) String() string

  // package process
  // Started is a process's start time as ps prints it; "" when none runs.
  func Started(pid int) (string, error)
  // Alive reports whether pid runs and started at started.
  func Alive(pid int, started string) bool
  ```
- The new policy entries, with today's wording style:
  - `workflow/resume` ("resume that run") and `workflow/cancel` ("cancel that run"): agents refused `when: not_its_run`, "another caller started it";
  - `workflow/abandon` ("abandon a run past its pivot"): agents always refused, "it leaves the work half done";
  - `workflow/run` ("run a workflow by its id"): agents always refused, "only wisp starts it, once it has checked the run".

- [ ] **Step 1: Write the failing tests:**
  - `TestWithAndFrom`: no actor → `false`; `With` then `From` → the same actor, scope included.
  - `TestCheckFailsClosed`: `Check(context.Background(), "task", "archive", …)` is `ErrNoCaller`, code `internal`. With the user in ctx → nil; with an agent outside scope → `*Refusal`.
  - `TestNotItsRun`: an agent whose `TaskID` equals `RunTask` → allowed; `RunTask` `""` → refused; another task → refused. The user → allowed for all.
  - `TestWorkflowAbandonAndRunRefuseEveryAgent`.
  - `TestCodes`: six, in the order above. `apps/cli`'s `TestEveryCodeExitsOne` covers `parked`.
  - `TestRunQid`: `qid.NewOf[qid.Run]` gives `qid::run:…` with a display id.
  - `TestAliveNeedsTheSameStartTime`: this process → true; its pid with another start time → false; a pid from a finished child it started → false.
- [ ] **Step 2:** Run `go test ./lib/common/... ./lib/domain-platform-policy/... ./lib/gateway/process ./apps/cli -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement. `Started` uses `ps -o lstart= -p <pid>` (today's `StartTimes`).
- [ ] **Step 4:** Run the full suite (both golden files unchanged), deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `actor in the context; check fails closed; parked; run ids; probes`.

### Task 106: Migration 19 and the workflow tables' queries

**Files:**
- Modify: `lib/gateway/sqlite/schema.go` (migration 19 `workflow`), `schema.sql` (regenerated), `sqlc.yaml` (three entries)
- Create: `lib/domain-platform-workflow/run/queries.sql`, `codec.go`, `run.go`; `activity/queries.sql`, `codec.go`, `activity.go`; `lock/queries.sql`, `lock.go`; each folder's `internal/db` (generated)
- Modify: `lib/domain-platform-events/log/log.go`, `codec.go`, `queries.sql`: `Event.RunID`, `WithRun`, `RunOf`, `RecordIn`
- Modify: `lib/domain-platform-workflow/.deplint.rules.yml` (`run: [activity, lock]`)
- Test: `lib/gateway/sqlite/schema_test.go`, `lib/domain-platform-workflow/{run,activity,lock}/*_test.go`, `lib/domain-platform-events/log/log_test.go`

**Interfaces:**
- Produces:
  ```go
  // package activity
  type Kind string  // Local "local", Checked "checked", Unchecked "unchecked"
  type State string // Pending, Started, Done, Failed, Undone, Skipped
  type Row struct {
      Seq        int
      Name       string
      Kind       Kind
      Args       json.RawMessage
      State      State
      Attempts   int
      Output     json.RawMessage
      Error      string
      StartedAt, FinishedAt time.Time
  }
  func Insert(tx sqlite.Execer, runID qid.Qid, rows []Row) error
  func ForRun(q sqlite.Tx, runID qid.Qid) ([]Row, error) // by seq
  func ForRuns(q sqlite.Tx, ids []qid.Qid) (map[qid.Qid][]Row, error)
  // Set writes one row's state, attempts, output, error and times, only
  // while the run's epoch is epoch; false when it isn't.
  func Set(tx sqlite.Tx, runID qid.Qid, epoch int64, r Row) (bool, error)

  // package lock
  // Take gives key to runID; holder is the run that has it, "" when taken.
  func Take(tx sqlite.Tx, key string, runID qid.Qid) (holder qid.Qid, err error)
  func Release(tx sqlite.Execer, runID qid.Qid) error

  // package run (rows; the engine is Task 107)
  type ID = qid.Of[qid.Run]
  type State string // Running, Undoing, Parked, Completed, Cancelled, Failed
  type Owner struct{ PID int; Started string }
  type Run struct {
      ID         ID
      DisplayID  string
      Workflow   string
      Version    int
      TaskID     qid.Qid
      Task       string
      Input      json.RawMessage
      Caller     actor.Actor
      Env        []string
      State      State
      Pivot      int // 0: none
      Reason     string
      Error      string
      Owner      Owner // zero: none
      Epoch      int64
      Cancel     bool
      MakesTask  bool
      StartedAt, UpdatedAt, EndedAt time.Time
      Activities []activity.Row
  }
  func Get(q sqlite.Tx, id ID) (Run, error)          // errs.NotFound with none
  func Find(q sqlite.Tx, idOrDisplay string) (Run, error)
  func Unfinished(q sqlite.Tx) (map[qid.Qid]Run, error) // running, undoing or parked, by task id
  func List(q sqlite.Tx, all bool) ([]Run, error)       // unfinished; with all, ended ones too; newest first
  func Sweep(tx sqlite.Execer, now time.Time) (int, error) // ended more than 30 days before now

  // package log
  // Event gains:
  RunID qid.Qid
  func WithRun(ctx context.Context, id qid.Qid) context.Context
  func RunOf(ctx context.Context) qid.Qid
  // RecordIn is Record in tx with the actor from ctx (when e.Actor is
  // empty) and the run from ctx.
  func RecordIn(ctx context.Context, tx sqlite.DBTX, e Event) error
  ```

- [ ] **Step 1: Write the failing tests:**
  - `TestMigration19AddsTheWorkflowTables`: on a store at 18, migrating makes the three tables and `event.run_id`, and writes `backups/wisp-before-19.db`.
  - CHECKs: a run id without `qid::run:`, an unknown state or an unknown kind is refused.
  - `TestDeletingARunDeletesItsActivitiesAndLock`.
  - `TestTakeGivesAKeyToOneRun`: a second `Take` of the key returns the first run as holder; after `Release`, it's free.
  - `TestSetChecksTheEpoch`: `Set` with a stale epoch returns false and changes nothing.
  - `TestUnfinishedIsByTask`, `TestFindTakesADisplayIDOrAQid`.
  - `TestSweepKeepsThirtyDays`: ended 29 days ago → kept; 31 → gone; unfinished at any age → kept.
  - `TestRecordInNamesTheRun`: with `WithRun` and an actor in ctx, the row's `run_id` and actor are set; without them, `run_id` is NULL.
- [ ] **Step 2:** Run `go test ./lib/gateway/sqlite ./lib/domain-platform-workflow/... ./lib/domain-platform-events/... -count=1`. Expected: FAIL.
- [ ] **Step 3:** Write migration 19, rewrite `schema.sql`, write the queries, run `sqlc generate`, and implement.
- [ ] **Step 4:** Run the full suite, deplint, `diagram`, lint and `sqlc diff`. Expected: PASS.
- [ ] **Step 5:** Commit: `workflow: tables, their queries, and events that name their run`.

### Task 107: The engine runs a plan forward

**Files:**
- Create: `lib/domain-platform-workflow/activity/def.go`; `run/engine.go`, `run/registry.go`, `run/failpoint.go`, `run/failpoint_wisptest.go`
- Test: `lib/domain-platform-workflow/run/engine_test.go` (test workflows over a temp store; `Sleep` and `Now` stubbed)

**Interfaces:**
- Consumes: Task 106's rows and queries; `actor.With`; `log.WithRun`; `probe.Outcome`; `process.Alive`.
- Produces:
  ```go
  // package activity
  // Call is what an activity gets.
  type Call struct {
      Args    json.RawMessage
      Outputs map[string]json.RawMessage // done activities' outputs, by name
      Tx      sqlite.Tx                  // Local only: the transaction its checkpoint commits in
      Out     io.Writer                  // what the CLI shows
  }
  type Def struct {
      Kind       Kind
      Do         func(ctx context.Context, c Call) (output any, err error)
      Probe      func(ctx context.Context, c Call) (probe.Outcome, error) // required for Checked
      Undo       func(ctx context.Context, c Call) error                  // nil: nothing to undo; Local gets c.Tx
      BestEffort bool
      Limit      time.Duration // after the pivot; 0: Options.Limit
  }

  // package run
  type Workflow struct {
      Name       string
      Version    int
      Activities map[string]activity.Def // keyed by the name before any ':'; "checkout:backend" is "checkout"
  }
  type Step struct { Name string; Args any }
  type Plan struct {
      Steps []Step
      Pivot string // a step's name; "" for none
  }
  type Registry struct{ /* by name and version */ }
  func NewRegistry(ws ...Workflow) *Registry
  func (r *Registry) Get(name string, version int) (Workflow, bool)
  func (r *Registry) Latest(name string) (Workflow, bool)

  type Options struct {
      Now     func() time.Time
      Sleep   func(time.Duration)
      Self    Owner
      Alive   func(Owner) bool
      Scope   func(q sqlite.Tx, a actor.Actor) (actor.Scope, error)
      Out     io.Writer // stderr's lines: retries, undo, the pivot, parking
      Verbose bool      // also a line per activity
      Backoff []time.Duration // default {500 * time.Millisecond, 2 * time.Second}
      Limit   time.Duration   // default 10 * time.Minute
  }
  type Engine struct{ /* … */ }
  func New(st *sqlite.Store, reg *Registry, o Options) *Engine

  type Begin struct {
      Workflow string // the latest version is used
      Plan     Plan
      LockKey  string // a task's qid
      TaskID   qid.Qid
      Task     string
      Input    any
      Env      []string
      MakesTask bool // Decision 10: TaskID is in the caller's scope from the start
  }
  // Start writes the run, its whole plan and its lock in one transaction,
  // as the caller in ctx, unowned. It returns check.ErrNoCaller with no
  // actor, a conflict when the key is held by a running run, and a
  // *ParkedError when it is held by a parked one. The caller decides
  // about an interrupted holder (Decision 12): Start returns *BusyError
  // naming the holder.
  func (e *Engine) Start(ctx context.Context, b Begin) (Run, error)
  // Execute claims the run and runs it until it ends or parks.
  func (e *Engine) Execute(ctx context.Context, id ID, sig <-chan Signal) (Run, error)
  // Interrupted reports whether a running or undoing run has no live owner.
  func Interrupted(r Run, alive func(Owner) bool) bool

  var ErrLostClaim error // errs.Internal
  type BusyError struct{ Holder Run; Interrupted bool } // errs.Conflict
  type ParkedError struct{ Run Run }                    // errs.Parked
  ```
- Execute's results:
  - completed → nil;
  - failed → the activity's error, as it was;
  - parked → `*ParkedError`, with the text `<task>: <workflow> parked at <activity>: <reason>; wisp workflow show <display id>`;
  - claimed by a live owner → `conflict: run <display id> is being run by pid <n>`.

- [ ] **Step 1: Write the failing tests:**
  - `TestStartWritesTheRunItsPlanAndItsLock`: caller JSON without scope; env; every step `pending`; `pivot` is the pivot's seq.
  - `TestStartRefusesWithoutACaller`: `ErrNoCaller`, no row.
  - `TestStartRefusesABusyTask`: a held lock → `*BusyError`, code `conflict`, `Interrupted` true only when the holder's owner is dead; a parked holder → `*ParkedError`.
  - `TestExecuteRunsInOrderAndCompletes`: outputs reach later activities through `Call.Outputs`; at the end `ended_at` is set, `env` is NULL, and the lock is free.
  - `TestALocalActivityCommitsWithItsCheckpoint`: a local `Do` inserts a row and calls `log.RecordIn`. With the failpoint `fail` after `Do`, neither the row nor the event is there, and the activity is still `pending`.
  - `TestACheckedActivityIsStartedBeforeItRuns`: `Do` reads its own row as `started`.
  - `TestResumeProbesAStartedCheckedActivity`, a table: Happened → done without `Do`; NotHappened → `Do` runs; Unknown → parked, reason `couldn't tell whether <activity> happened`.
  - `TestResumeRerunsAStartedUncheckedActivityAndSaysSo`.
  - `TestRetriesAnUncodedFailure`: fails twice, then succeeds; sleeps 500 ms and 2 s; `attempts` 3; two retry lines.
  - `TestCodedFailuresAndUncheckedActivitiesAreNotRetried`.
  - `TestABestEffortFailureIsAWarning`.
  - `TestOnlyOneProcessClaimsARun`: two engines with different `Self` execute one run at once; one claims it, and the other returns the conflict naming the pid.
  - `TestAReusedPidIsNotTheOwner`: an owner whose `Alive` is false is claimed.
  - `TestEveryWriteChecksTheEpoch`: another engine claims mid-run (bump the epoch from inside an activity), and the first returns `ErrLostClaim` and writes nothing more.
  - `TestTheCallerIsRestoredBeforeEachActivity`: each activity sees `actor.From(ctx)` equal to the run's caller, with the scope `Options.Scope` gives at that moment. Change the scope between two activities, and the second sees the new one.
  - `TestAnUnknownVersionParks`: a run at v2 with a registry that has only v1 → parked, `this build has no <workflow> v2`.
  - `TestAnEndDeletesRunsEndedThirtyDaysAgo`.
- [ ] **Step 2:** Run `go test ./lib/domain-platform-workflow/... -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement. Each checkpoint is one transaction with `AND epoch = ?`. `Execute` releases nothing on return except at an end state.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `workflow: the engine runs a plan forward`.

### Task 108: The pivot, undo, cancel and parking

**Files:**
- Modify: `lib/domain-platform-workflow/run/engine.go`; create `run/undo.go`, `run/control.go`
- Modify: `lib/gateway/scripts/scripts.go`: `RunContext` (deadline; own process group; stdin `/dev/null`)
- Test: `lib/domain-platform-workflow/run/undo_test.go`, `lib/gateway/scripts/scripts_test.go`

**Interfaces:**
- Produces:
  ```go
  // package run
  type Signal int
  const (
      Cancel  Signal = iota + 1 // the first Ctrl-C
      Park                      // the second
      Release                   // SIGHUP, SIGTERM
  )
  // RequestCancel marks a run to be cancelled; its owner sees it between
  // activities. Past the pivot, it is ignored.
  func (e *Engine) RequestCancel(ctx context.Context, id ID) error
  // CancelParked undoes a parked run that hasn't passed its pivot: a
  // conflict past it.
  func (e *Engine) CancelParked(ctx context.Context, id ID) (Run, error)
  // Abandon ends a parked run as failed without undoing, and frees its lock.
  func (e *Engine) Abandon(ctx context.Context, id ID) (Run, error)
  var ErrCancelled error // errs.Internal; text "cancelled: <workflow> of <task> undone"

  // package scripts
  // RunContext is Run under ctx's deadline, in its own process group, with
  // no terminal input; past the deadline it ends that group, which it started.
  func RunContext(ctx context.Context, label string, globalCmds, repoCmds []string, workdir string, env Env) error
  ```
- The engine's lines on `Options.Out`:
  - `wisp: cancelling: finishing <activity>, then undoing`;
  - `wisp: past the point of no return; finishing`;
  - `wisp: stopping after <activity>; wisp workflow resume <display id> goes on[, wisp workflow cancel <display id> undoes it]`;
  - `wisp: undid the <workflow> of <task> (run <display id>)`.

- [ ] **Step 1: Write the failing tests:**
  - `TestAFailureBeforeThePivotUndoesInReverse`: undo order is the reverse of done; state `failed`; the error returned is the activity's; the undo line is printed.
  - `TestUndoProbesAStartedActivityFirst`.
  - `TestAnUndoThatFindsChangedStateParks`: an `Undo` returning a conflict → parked, reason `undoing <activity> would lose work: <err>`; the lock is held.
  - `TestAFailureAtThePivotIsUndone`.
  - `TestAFailureAfterThePivotParksAfterItsRetries`.
  - `TestCancelBeforeThePivot`: send `Cancel` while activity 2 of 4 runs; activity 2 finishes, then 2 and 1 are undone; `ErrCancelled`; state `cancelled`.
  - `TestCancelAtOrAfterThePivotFinishes`: the line, then `completed`.
  - `TestParkStopsAfterTheCurrentActivity`: reason `stopped by Ctrl-C`; the line names both commands before the pivot and only `resume` after it.
  - `TestReleaseLeavesTheRunUnowned`: state `running`, no owner, `Interrupted` true.
  - `TestRequestCancelFromAnotherEngineIsSeen`.
  - `TestCancelParkedPastThePivotIsAConflict`; `TestAbandonEndsAsFailedWithoutUndo`.
  - `TestAnActivityPastItsLimitAfterThePivotParks`: `Limit` 20 ms; `Do` waits on ctx → parked, `ran past its 20ms limit`.
  - `TestRunContextEndsItsGroupAtTheDeadline` (scripts): a script that starts `sleep 30` in the background; at a 100 ms deadline both are gone; the script's process group isn't this test's.
- [ ] **Step 2:** Run `go test ./lib/domain-platform-workflow/... ./lib/gateway/scripts -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `workflow: the pivot, undo, cancel and parking`.

### Task 109: Running in-process: Ctrl-C, the hand-off, interrupted runs

**Files:**
- Create:
  - `command/workflow_run.go`: the engine's composition and the runner;
  - `command/workflow_test_wisptest.go`: under `wisptest`, the test workflow `test/steps` and the hidden `_test-run` command that starts it;
  - `command/workflow_run_e2e_test.go`.
- Modify: `main.go` (`_run`; `_run` and `_test-run` in `background`), `README.md` ("Daemon" says workflows run in-process until 7b)

**Interfaces:**
- Consumes: Tasks 105–108.
- Produces:
  ```go
  // package command
  // workflows is the registry every command uses; Tasks 113, 116, 118,
  // 120 and 121 add theirs.
  func workflows(st *sqlite.Store, cfg *config.Config) *run.Registry
  func newEngine(st *sqlite.Store, cfg *config.Config, out io.Writer) *run.Engine // Self from process.Started(os.Getpid())
  // startRun starts a run as by. A held lock is Decision 12's and 14's:
  // an interrupted holder is resumed first, in resumeInChild, when by may.
  func startRun(ctx context.Context, st *sqlite.Store, cfg *config.Config, by actor.Actor, b run.Begin) (run.Run, error)
  // runForeground executes a run here, turning SIGINT into Cancel, then
  // Park, then the default, and SIGHUP and SIGTERM into Release.
  func runForeground(ctx context.Context, e *run.Engine, id run.ID) (run.Run, error)
  // handOff spawns `wisp _run <id>` detached with the run's environment
  // less CLAUDECODE, its output appended to runs.log.
  func handOff(r run.Run) error
  // resumeInChild runs `wisp _run <id>` in the foreground with the run's
  // environment less CLAUDECODE, and returns its failure as errs.Quiet.
  func resumeInChild(r run.Run) error
  func runsLog() string // stateLog("runs.log")
  // RunRunner is `wisp _run <id>`: refused to agents (workflow/run); runs
  // the run under its stored caller; when detached, shows a failure in tmux.
  func RunRunner(args []string) error
  ```

- [ ] **Step 1: Write the failing tests** (sandbox, the `test/steps` workflow: four checked activities that each create a file; its pivot is step 3; `WISP_FAIL_ACTIVITY` pauses it):
  - `TestCtrlCBeforeThePivotUndoes`: pause at step 2, send SIGINT to the pid this test started, remove the pause file. Expected: exit 1, `wisp: cancelled: …`, no files left, the run `cancelled`.
  - `TestCtrlCAfterThePivotFinishes`: pause at step 3. Expected: the line, exit 0, all four files.
  - `TestASecondCtrlCParks`: two SIGINTs at step 2. Expected: exit 1 with the `parked` text; the run parked; `wisp workflow`'s rows come in Task 110, so this reads the row with `s.sql`.
  - `TestAKilledRunIsInterruptedAndFinishedByTheNextStart`: SIGKILL the pid at step 2; a second `_test-run` on the same task key prints `wisp: finishing the test/steps of … that was cut short` and completes both runs.
  - `TestAnAgentDoesntFinishTheUsersInterruptedRun`: the same, with the second as an agent (`asAgentIn`). Expected: the conflict text; the run untouched.
  - `TestAResumedRunKeepsItsCaller`: an agent's run, killed, then finished by the user's command. Each activity writes `actor.From(ctx)` to its file: the agent each time.
  - `TestHandOffRunsDetached`: `_test-run --hand-off` returns at once; `waitForDetached`; the files are there; `runs.log` has the run's lines.
  - `TestAFailedHandOffShowsInTmux`: with `fail` at step 4 and a client attached on the sandbox server, tmux shows the Decision 11 message.
  - `TestRunIsRefusedToAgents`.
- [ ] **Step 2:** Run `go test ./command -run 'CtrlC|Killed|HandOff|Resumed|RunIs|Agent.*Interrupted' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement. `runForeground` restores Go's default SIGINT handling after the second, so the third ends the process.
- [ ] **Step 4:** Run the full suite (both golden files unchanged), deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `workflows run in-process: Ctrl-C, the hand-off and interrupted runs`.

### Task 110: `wisp workflow list|show|resume|cancel`

**Files:**
- Create: `command/workflow.go`, `command/workflow_test.go`
- Modify: `main.go` (usage, `workflow`), `command/complete.go`, `command/exits_e2e_test.go` and `command/testdata/exits.golden` (Decisions 22, 23), `README.md` ("Daily use": "Workflows")

**Interfaces:**
- Produces:
  ```go
  // RunWorkflow is `wisp workflow list [--all] | show <id> | resume <id> | cancel <id> [--abandon]`.
  func RunWorkflow(args []string) error
  func printRuns(out io.Writer, runs []run.Run, now time.Time, alive func(run.Owner) bool)
  func printRun(out io.Writer, r run.Run, now time.Time, alive func(run.Owner) bool)
  ```
- Output:
  - `list`: `RUN  WORKFLOW  TASK  STATE  AT  STARTED  BY`. STATE is `running`, `undoing`, `interrupted` (Decision 12), `parked` or an end state. AT is the current activity. BY is `you` or `agent (<task>)`. With no runs: `No unfinished runs.`
  - `show`: a header (run, workflow v, task, state, reason, started, by), then one line per activity: `<seq>. <name>  <state>  [attempts]  [error]`. While another live process runs it, `show` redraws every 250 ms until it ends or parks; Ctrl-C stops watching and exits 0.
  - `resume <id>`: a parked or interrupted run, in `resumeInChild`. A running one with a live owner is the conflict from Task 107. An ended one: `conflict: run <id> has ended (<state>)`.
  - `cancel <id>`: a running run → `RequestCancel`, and `show` until it ends. A parked or interrupted one → `CancelParked`. Past the pivot: `conflict: run <id> is past the point of no return: wisp workflow resume <id> finishes it, or wisp workflow cancel --abandon <id> leaves it as it is`.
  - `cancel --abandon <id>`: only a parked or interrupted run past its pivot; agents are refused.
  - Each checks its policy key (Task 105) with `RunTask` from the run's caller.

- [ ] **Step 1: Write the failing tests:**
  - `TestListShowsUnfinishedRunsAndAllShowsEnded`, `TestShowListsEachActivity` (`printRuns` and `printRun` on built runs, with a fixed `now`).
  - `TestResumeAndCancelOfAnEndedRunAreConflicts`, `TestCancelPastThePivotSaysHowToFinish`.
  - `TestAnAgentCantResumeTheUsersRun` (e2e): refused; the agent's own run → allowed.
  - `exits.golden`, new cases: `usage workflow`, `not found: run`, `refused: workflow abandon`, `usage _run`, `refused: _run`, `usage: _run's id`.
- [ ] **Step 2:** Run `go test ./command -run 'Workflow|Runs|Exits' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement. Run the exits test with its update flag, and check `git diff` shows only the new cases.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `workflow: wisp workflow list, show, resume and cancel (Decisions 22, 23)`.

### Task 111: `list`, `info` and the picker show runs

**Files:**
- Modify:
  - `lib/domain-orchestration/view/facts.go` (`Runs`, `RunOwners`), `gather.go` (`readDB` reads `run.Unfinished` and the activities; `Gather` calls `process.Alive` once per distinct owner, only when there are runs), `item.go` (`Run *RunRow`), `assemble.go` (`assembleTask` sets it), `doc.go`;
  - `command/list.go` (state cell), `command/info.go` (`run` row), `pick/view.go` (row and detail);
  - `command/reads_e2e_test.go`, `command/testdata/reads.golden` (Decision 28: new cases only).
- Test: `lib/domain-orchestration/view/assemble_test.go`, `gather_test.go`, `item_test.go` (unchanged: it walks `RunRow` too), `pick/view_test.go`

**Interfaces:**
- Produces:
  ```go
  // Facts gains:
  Runs      map[task.ID]run.Run // unfinished: running, undoing or parked
  RunOwners map[run.ID]bool     // process.Alive of each run's owner
  // Item gains:
  Run *RunRow `json:"run,omitempty"`
  type RunRow struct {
      ID        string    `json:"id"`
      DisplayID string    `json:"display_id"`
      Workflow  string    `json:"workflow"`
      State     string    `json:"state"`    // running, undoing, interrupted, parked
      Activity  string    `json:"activity"` // the current one
      Reason    string    `json:"reason,omitempty"`
      Since     time.Time `json:"since"`    // updated_at
  }
  ```

- [ ] **Step 1: Write the failing tests:**
  - `TestRunRow`, a table: no run → nil; parked → `parked`, reason, activity; running with a live owner → `running`; running with a dead owner → `interrupted`; a run of a task with no row → ignored.
  - `TestGatherReadsRunsAndTheirOwners`: one `Alive` call per owner; none with no runs.
  - `TestListStateNamesARun`: `no session, remove parked`.
  - `TestInfoRunRow`.
  - `TestPickerRowShowsAParkedRun` (`pick/view_test.go`).
  - `reads.golden`: fixture tasks `W` (a parked `remove` run at `trash:backend`, inserted with `s.sql`) and `V` (a `running` `add` run whose owner is the pid of a finished child the test started). New cases `list`, `info W`, `info V`, and picker frames with `W` and `V` selected.
- [ ] **Step 2:** Run `go test ./lib/domain-orchestration/view ./command ./pick -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement. Run `TestReadsMatchTheGoldenFile` with `-update-reads`, and check `git diff` adds cases and changes none.
- [ ] **Step 4:** Run the full suite (`exits.golden` unchanged), deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `view: tasks show their unfinished runs (Decision 28)`. The PR body says:
  - what 6a adds, and that no command runs a workflow yet;
  - Decisions 22, 23 and 28, before and after;
  - migration 19, and rolling back: install the previous build and `wisp db restore` the `wisp-before-19.db` copy.

**6a is merged and installed before 6b starts.**

---

## 6b: `add` (PR `arch/6b-workflow-add`)

### Task 112: The services `add` calls check the policy

**Files:**
- Create a `service.go` in each folder below, holding only the functions in Interfaces; each calls `check.Check` first:
  - `lib/domain-task/task/`: `CreateRecords`, `MakeFolder`, `RemoveFolderIfEmpty`, `SetAboutIn`, `SetArchivedIn`, `DeleteRecords`;
  - `lib/domain-worktree/worktree/`: `Record`, `Checkout`, `CheckedOut`, `Uncheckout`;
  - `lib/domain-session/session/`: `CreateRecord`, `Stop`, `CloseRepoWindows`, `IsRunning` as a probe;
  - `lib/domain-setup/runs/`: `BeginIn`, `DeleteRun`.
- Modify: `lib/domain-platform-policy/policy/policy.yaml` (`session/stop`), `command/remove.go` (`closeRepoWindows` calls `session.CloseRepoWindows`)
- Test: each folder's `service_test.go`; `lib/domain-platform-policy/check/scope_table_test.go`

**Interfaces:**
- Produces (each refuses with no caller, and checks the key Decision 15 gives it):
  ```go
  // package task
  type NewRecords struct {
      TaskID     ID     // planned; used when the task is new
      Name, Folder string
      Parent     ID
      Worktrees  []worktree.Worktree // with planned ids
      CreatedAt  time.Time
      Checked    ID // the task the scope table allowed; "" for a new task
  }
  // CreateRecords writes a task's records for an add in tx: the task when
  // new, the worktrees, their members and the new task's session.
  func CreateRecords(ctx context.Context, tx sqlite.Tx, r NewRecords) (made bool, err error)
  func DeleteRecords(ctx context.Context, tx sqlite.Tx, taskID ID, worktrees []worktree.ID, taskToo bool) error
  func MakeFolder(ctx context.Context, path string) (made bool, err error)
  func RemoveFolderIfEmpty(ctx context.Context, taskID ID, path string) error
  func SetAboutIn(ctx context.Context, tx sqlite.Tx, id ID, about string) (old string, err error)
  func SetArchivedIn(ctx context.Context, tx sqlite.Tx, id ID, archived bool) error

  // package worktree
  func Record(ctx context.Context, tx sqlite.Tx, taskID qid.Qid, w *Worktree) error
  type Made struct{ Head string; BranchCreated bool }
  func Checkout(ctx context.Context, taskID qid.Qid, repoDir, path, branch, baseRef string) (Made, error)
  func CheckedOut(path, branch string) probe.Outcome
  // Uncheckout removes a worktree an add made: a conflict when it has
  // changes or its HEAD isn't m.Head; its branch only when m.BranchCreated
  // and the branch is still at m.Head.
  func Uncheckout(ctx context.Context, taskID qid.Qid, id ID, repoDir, path, branch string, m Made) error

  // package session
  func CreateRecord(ctx context.Context, tx sqlite.Execer, key qid.Qid, tmuxName string) error
  func Stop(ctx context.Context, key qid.Qid, name string) error // nil when not running
  func CloseRepoWindows(ctx context.Context, key qid.Qid, worktreeID qid.Qid, name, repo string) error
  func IsRunning(name string) probe.Outcome

  // package runs
  func BeginIn(ctx context.Context, tx sqlite.Tx, t *Target) (id int64, tookBlock bool, err error)
  func DeleteRun(ctx context.Context, tx sqlite.Tx, t *Target, id int64, freeBlock bool) error
  ```
- `session/stop` in `policy.yaml`: what `stop that task's session`; agents refused `when: not_sub_task`, `it stops every agent in the task`.

- [ ] **Step 1: Write the failing tests:**
  - In each `service_test.go`, `TestEveryServiceRefusesWithoutACaller`: a table over that folder's services with `context.Background()`, each giving `ErrNoCaller` and changing nothing (rows read back, files and git as before).
  - `TestServicesFollowTheScopeTable` (`scope_table_test.go`): for each key in Decision 15's table, the user and the agent on its own task, a sub task and another task; the result equals the spec's scope table row. `worktree/remove` has both of its conditions.
  - `TestCheckedOut`: on a temp repo, a worktree on the branch → Happened; nothing → NotHappened; a plain folder, or a worktree on another branch → Unknown.
  - `TestUncheckoutRemovesWhatAddMade`; `TestUncheckoutRefusesAChangedWorktree` (an edited file → conflict; a new commit → conflict; nothing removed); `TestUncheckoutKeepsABranchThatExistedBefore`.
  - `TestCreateRecordsRefusesATaskMadeMeanwhile`: today's `addRecords` case, moved.
- [ ] **Step 2:** Run `go test ./lib/domain-task/... ./lib/domain-worktree/... ./lib/domain-session/... ./lib/domain-setup/... ./lib/domain-platform-policy/... -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement on top of today's functions (`task.CreateInTask`, `worktree.Insert`, `worktree.CreateIn`, `runs.Begin`, `tmux.KillSession`).
- [ ] **Step 4:** Run the full suite (both golden files unchanged), deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `add's services check the policy with the caller from the context`.

### Task 113: The `add` workflow

**Files:**
- Create: `lib/domain-orchestration/add/add.go` (`Input`, `Plan`, `Workflow`, `Steps`), `activities.go`, `add_test.go`; replace `doc.go`
- Modify: `lib/domain-orchestration/README.md` (`add`)

**Interfaces:**
- Consumes: Task 112's services; `run.Workflow`, `run.Plan`, `activity.Def`.
- Produces:
  ```go
  const Name = "add"
  const Version = 1
  type Repo struct {
      Repo, RepoName, Dir, Path string // Dir: the main checkout
      WorktreeID worktree.ID
      HasSetup   bool
  }
  type Input struct {
      TaskID   task.ID // planned when new
      Name, Folder, BaseRef string
      New      bool
      Parent   task.ID
      Checked  task.ID
      Repos    []Repo
      Existing []worktree.ID // members before this add
      Running  bool          // its session ran when planned
      Agent    bool
      About, Brief string    // Brief: the file's text
      CreatedAt time.Time
  }
  type Steps struct {
      Settings        func(ctx context.Context, taskID task.ID, folder string) error
      OpenSession     func(ctx context.Context, in Input, setupRuns map[string]int64) error
      OpenRepoWindows func(ctx context.Context, in Input, repo string, setupRun int64) error
      ResumeSession   func(ctx context.Context, taskID task.ID) error
      OpenSetupWindow func(ctx context.Context, in Input, repo string, setupRun int64) error
  }
  // Plan is Decision 18's table for in: which rows appear depends on New,
  // Running, Agent, About, Brief and each repo's HasSetup.
  func Plan(in Input) run.Plan
  func Workflow(s Steps) run.Workflow
  ```

- [ ] **Step 1: Write the failing tests** (temp store, temp git repos; `Steps` are fakes that record calls and check `actor.From(ctx)`):
  - `TestPlan`, a table: a new task with two repos and setup on one; joining a running task; the user joining a stopped task (`resume`); an agent joining a stopped task (`keep_stopped`, no `windows`); with `About` and `Brief`. Each lists the exact step names in order, with no pivot.
  - `TestAddCompletes`: a new task's run completes. The records, worktree, events (`run_id` set), setup run and fake `OpenSession` call are all there.
  - `TestAFailedCheckoutIsUndone`: `fail` at `checkout:frontend`. backend's worktree and branch, the records, the folder and the events are gone, and `worktree_removed` and `task_removed` are recorded. The state is `failed`.
  - `TestUndoKeepsAWorktreeYouChanged`, `TestUndoKeepsACommitYouMade`: cancel at `windows` after editing backend's worktree, or committing in it → parked with the conflict; the worktree, branch and records stay.
  - `TestUndoOfAJoinKeepsTheTask`: joining an existing task, failed at `windows` → the new worktree goes, and the task, its other worktree and session stay.
  - `TestEveryAddActivityRefusesWithoutACaller`: each `Def.Do` with `context.Background()` → `ErrNoCaller`.
  - `TestAnAgentsAddOutsideItsScopeIsRefusedAtRecords`: an agent actor whose scope lacks `Checked` → `refused_for_agent` at `records`; nothing changed.
- [ ] **Step 2:** Run `go test ./lib/domain-orchestration/add -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the full suite, deplint, `diagram` and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `add: the workflow`.

### Task 114: `wisp add` runs the workflow

**Files:**
- Modify: `command/task.go` (`addTask` keeps its checks, then plans, starts and runs; `addRecords` and the delete-on-failure code go), `command/workflow_run.go` (`workflows` registers `add`)
- Create: `command/add_steps.go` (fills `add.Steps`; each function checks first)
- Test: `command/add_e2e_test.go`, `command/exits_e2e_test.go`, `command/testdata/exits.golden` (Decision 22's case)

**Interfaces:**
- Consumes: `add.Plan`, `add.Workflow`, `startRun`, `runForeground`.
- Produces:
  ```go
  func addSteps(st *sqlite.Store, cfg *config.Config) add.Steps
  ```
  `addTask`: checks as today → `add.Input` → `startRun` (by = `currentActor(st)`, lock key = the task id) → `runForeground` → on success, `tellAgent` and attach as today.

- [ ] **Step 1: Write the failing tests:**
  - Every existing `add_e2e_test.go` test passes unchanged. `TestAFailedWorktreeLeavesNoRecord` and `TestAnAddThatCantBeRecordedLeavesNoWorktree` now pass through undo.
  - `TestCtrlCDuringAddUndoesIt`: pause at `windows`, SIGINT the pid. Expected: exit 1, `wisp: cancelled: add of X undone`; no worktree, branch, records, folder or session.
  - `TestAnAddCutShortIsFinishedByTheNextCommand`: pause at `checkout:backend`, SIGKILL the pid; then `wisp add X --repos frontend`. Expected: the "cut short" line, both repos in `X`.
  - `TestAddToATaskWithAParkedRunSaysSo`, also the `exits.golden` case `parked: add to a task with a parked run` (a parked run inserted with `s.sql`).
  - The `exits.golden` case `conflict: a busy task`: a `running` run inserted with `s.sql` whose owner is the test process (its pid and start time).
  - `TestTwoAddsOfOneNewNameDontUndoEachOther` (Decision 30): two `wisp add Y` started together; one completes, the other fails at `records` with today's message, and `Y`'s worktree and records are intact.
  - `TestEveryAddStepChecksThePolicy`: each `addSteps` function with `context.Background()` → `ErrNoCaller`.
- [ ] **Step 2:** Run `go test ./command -run 'Add|Exits' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement. `grep -n 'deleteRecords\|addRecords' command/task.go` prints nothing.
- [ ] **Step 4:** Run the full suite (`reads.golden` unchanged), deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `add: runs as a workflow; delete-on-failure goes (Decisions 24, 25, 29, 30)`. The PR body names those Decisions with a before and after, says there's no migration, and says rolling back is installing the previous build.

**6b is merged and installed before 6c starts.**

---

## 6c: `remove` (PR `arch/6c-workflow-remove`)

### Task 115: The services `remove` calls check the policy

**Files:**
- Modify (adding to each `service.go`):
  - `lib/domain-setup/runs`: `Teardown` (moved from `cleanup`, through `scripts.RunContext`), `DeleteFor`;
  - `lib/domain-worktree/worktree`: `Trash` (the unsaved-work check, `trash.Trash`, and the `git worktree remove` fallback, from `cleanup`), `Forget`, `DeleteBranch`, `DeleteRecord`, `Gone(path)` as a probe;
  - `lib/domain-task/task`: `RemoveFolder` (today's `removeTaskFolder` and `holdsOtherWork`);
  - `lib/domain-setup/ports`: `FreeIn`, `StopListeners` (from `command/remove.go`);
  - `lib/domain-session/session`: `DeleteRecord`;
  - `lib/domain-worktree/trash`: `StartPurge`.
- Modify: `command/remove.go` (calls the moved functions; still runs as today)
- Test: each folder's `service_test.go`

**Interfaces:**
- Produces:
  ```go
  // package runs
  func Teardown(ctx context.Context, w TeardownTarget) error // TeardownTarget: worktree, task, dir, commands, env
  // DeleteFor deletes a worktree's setup runs, as deleteRecords does today.
  func DeleteFor(ctx context.Context, tx sqlite.Execer, w TeardownTarget) error
  // package worktree
  type Unsaved struct{ Dirty, Unpushed int }
  // Trash moves a worktree to the trash, or removes it where the trash
  // refuses. Unless force, a conflict when it has unsaved work (allowUnpushed
  // lets unpushed commits on a branch through). entry is the trash entry, "" when removed.
  func Trash(ctx context.Context, w Worktree, trashDir string, force, allowUnpushed bool, now time.Time) (entry string, err error)
  func Gone(path string) probe.Outcome
  func Forget(ctx context.Context, w Worktree, repoDir string) error
  func DeleteBranch(ctx context.Context, w Worktree, repoDir, branch, base string) error
  func DeleteRecord(ctx context.Context, tx sqlite.Tx, w Worktree) error
  // package task
  func RemoveFolder(ctx context.Context, taskID ID, folder string, others []string) error
  // package ports
  func FreeIn(ctx context.Context, tx sqlite.Execer, taskID qid.Qid) error
  func StopListeners(ctx context.Context, taskID qid.Qid, number int) error
  // package session
  func DeleteRecord(ctx context.Context, tx sqlite.Execer, key qid.Qid) error
  // package trash
  func StartPurge(dirs []string, start func() error) error
  ```

- [ ] **Step 1: Write the failing tests:** `TestEveryServiceRefusesWithoutACaller` gains each new service; `TestServicesFollowTheScopeTable` gains their keys (`worktree/remove` with `own_task_not_added_here`, `task/remove`, `worktree/force-remove`); `TestTrashRefusesUnsavedWorkUnlessForced`; `TestGone`.
- [ ] **Step 2:** Run the folders' tests. Expected: FAIL.
- [ ] **Step 3:** Move the code. `wisp remove` still runs as today.
- [ ] **Step 4:** Run the full suite (all `remove_e2e_test.go` tests and both golden files unchanged), deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `remove's services move to their owners and check the policy`.

### Task 116: The `remove` workflow

**Files:**
- Create: `lib/domain-orchestration/remove/remove.go`, `activities.go`, `remove_test.go`; replace `doc.go`

**Interfaces:**
- Produces:
  ```go
  const Name = "remove"
  const Version = 1
  type Target struct {
      Worktree worktree.Worktree
      RepoDir, Branch, TeardownDir string // read before anything changes, as cleanup reads them
      Teardown []string
      Env      scripts.Env
  }
  type Input struct {
      TaskID       task.ID
      Task, Folder string
      Session      string
      TaskGoes     bool // these are its last worktrees
      Number       int  // its port block's number, read before it's freed
      Targets      []Target
      Force, AllowUnpushed, DeleteBranch bool
      TrashDir     string
      BaseRef      string
  }
  type Steps struct {
      CaptureSnapshot func(ctx context.Context, taskID task.ID) error
      ResumeSession   func(ctx context.Context, taskID task.ID) error
      OpenRepoWindows func(ctx context.Context, taskID task.ID, repo string) error
      Purge           func() error
  }
  func Plan(in Input) run.Plan // Decision 19; pivot: the first trash:<repo>
  func Workflow(s Steps) run.Workflow
  ```

- [ ] **Step 1: Write the failing tests:**
  - `TestPlan`: one worktree of two (no `listeners`, `folder` or session stop; `stop` closes windows); a whole task of two; with `DeleteBranch`. Each lists the exact steps, and the pivot is the first `trash:`.
  - `TestRemoveCompletes`: a whole task; records, folder and session gone; the trash entry there; `worktree_removed` and `task_removed` name the run.
  - `TestAFailedTeardownUndoesNothingAndKeepsTheWorktree`: today's behaviour, now as a run: state `failed`, nothing removed.
  - `TestCancelBeforeTheTrashBringsTheSessionBack`: cancel at the pivot's start → `Steps.ResumeSession` called, worktrees in place.
  - `TestTheTrashFindingNewWorkIsUndone`: a file edited after planning → `conflict` at the pivot → undone (session back), not parked.
  - `TestAFailureAfterTheTrashParks`: `fail` at `records:backend` three times → parked; the worktree stays in the trash.
  - `TestEveryRemoveActivityRefusesWithoutACaller`.
- [ ] **Step 2:** Run `go test ./lib/domain-orchestration/remove -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the full suite, deplint, `diagram` and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `remove: the workflow`.

### Task 117: `wisp remove` runs the workflow; `_cleanup` goes

**Files:**
- Modify:
  - `command/remove.go`: `RunRemove` keeps its checks, then plans and starts, then runs in the foreground or hands off. `cleanup`, `RunCleanup`, `removeEach`, `removedBy`, `spawnCleanup`, `cleanupLog` and `deleteRecords` go.
  - `command/workflow_run.go`: registers `remove`.
  - `main.go`: `_cleanup` goes from the switch and `background`.
  - `command/complete.go`.
  - `lib/domain-platform-policy/policy/policy.yaml`: `worktree/cleanup` goes.
  - `command/exits_e2e_test.go`, `command/testdata/exits.golden`: the three `_cleanup` cases go (Decision 26).
- Create: `command/remove_steps.go`
- Test: `command/remove_e2e_test.go`

**Interfaces:**
- Produces:
  ```go
  func removeSteps(st *sqlite.Store, cfg *config.Config) remove.Steps
  ```

- [ ] **Step 1: Write the failing tests:**
  - Every `remove_e2e_test.go` test passes, with `TestAFailedRemoveFromInsideTheSessionIsLoggedAndShown` rewritten for Decision 26's texts.
  - `TestRemovingFromInsideTheSessionHandsOff`: the line names the run; `waitForDetached`; the task is gone; the run is `completed`.
  - `TestAHungUpRemoveIsFinishedByTheNextCommand`: pause at `trash:backend`, SIGHUP the pid, remove the pause file; the run has no owner; `wisp list` shows `remove interrupted`; `wisp remove X` prints the "cut short" line and finishes; teardown's marker file was written once.
  - `TestCtrlCAfterTheTrashFinishesTheRemove`.
  - `TestAnAgentsRemoveOfItsOwnAddedWorktreeStillWorks` and `TestAnAgentsRemoveOfAWorktreeItDidntAddIsRefused`: the scope table through the run.
- [ ] **Step 2:** Run `go test ./command -run 'Remov|Exits' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement. Then:
  - `grep -rn '_cleanup\|cleanupLog\|RunCleanup\|WISP_REMOVED_BY' --include='*.go' . | grep -v _test` prints nothing;
  - the exits test with its update flag changes only the three `_cleanup` cases.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `remove: runs as a workflow; _cleanup goes (Decision 26)`. The PR body names Decisions 24–26 and 29 with a before and after, says there's no migration, and says rolling back is installing the previous build.

**6c is merged and installed before 6d starts.**

---

## 6d: `migrate` (PR `arch/6d-workflow-migrate`)

### Task 118: The `migrate` workflow

**Files:**
- Create: `lib/domain-orchestration/migrate/migrate.go`, `activities.go`, `place.go`, `migrate_test.go`; replace `doc.go`
- Modify (adding to `service.go`, each taking a `why`, Decision 15 ²):
  - `lib/domain-task/task`: `MoveFolder`, `MoveRecords` (today's `migrateRecords`, through `task.Migrate`, `session.Rename`, `snapshot.MoveDirs` and `agent.MoveResumeDirs`);
  - `lib/domain-worktree/worktree`: `Repair`, `LinkedAt(path)` as a probe.

**Interfaces:**
- Produces:
  ```go
  const Name = "migrate"
  const Version = 1
  type Input struct {
      TaskID  task.ID
      Name    string   // the name it moves under
      Clients []string // terminals to switch back
  }
  // Place is where a task moves, worked out from its records and the
  // tasks folder: valid until records, the pivot.
  type Place struct{ From, To, Folder string; Lone bool; Repo string }
  type Config struct{ TasksDir, OldRoot string; AgentWindow func(string) bool }
  type Steps struct {
      CaptureSnapshot   func(ctx context.Context, taskID task.ID) error
      ClientsOn         func(session string) []string
      SwitchAway        func(client string)
      SwitchBack        func(clients []string, session string)
      ResumeSession     func(ctx context.Context, taskID task.ID) error
      LinkConversations func(ctx context.Context, taskID task.ID, from, to, folder string) error
      Settings          func(ctx context.Context, taskID task.ID, folder string) error
  }
  func Plan() run.Plan // stop, move, repair, links, records (pivot), settings, rebuild
  func Workflow(c Config, s Steps) run.Workflow
  ```

- [ ] **Step 1: Write the failing tests** (ported from `migrate_test.go`'s step cases):
  - `TestPlanIsTheSameSevenSteps`.
  - `TestMigrateMovesALoneWorktree`, `TestMigrateMovesATaskFolder`.
  - `TestAFailedRepairMovesTheFolderBack`: `fail` at `repair` → undone: folder back, git repaired back, session resumed.
  - `TestAMoveFoundHalfDoneIsUnknown`: both `from` and `to` exist → parked.
  - `TestMovedHereIsHappened`: a run resumed after `move` with `move` still `started` → probed done, not moved twice.
  - `TestAFailureAfterRecordsParks`.
  - `TestEveryMigrateActivityRefusesAnAgent`: an agent actor → `refused_for_agent` at `stop` (`task/migrate`).
- [ ] **Step 2:** Run `go test ./lib/domain-orchestration/migrate -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the full suite, deplint, `diagram` and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `migrate: the workflow`.

### Task 119: Migration 20 converts the progress columns; `wisp migrate` runs the workflow; `_migrate` goes

**Files:**
- Modify:
  - `lib/gateway/sqlite/schema.go`: migration 20 `migrate-progress-converted`; `schema.sql` regenerated;
  - `lib/domain-task/task/queries.sql`, `migrate.go`, `codec.go`: `GetMigrateState`, `SetMigrateName`, `SetMigrateRebuild` and `FinishMigrate` go; `Migrate` stops setting `migrate_finish`;
  - `command/migrate.go`: `RunMigrate` plans as today, but reads "finish" and "live" from the task's parked migrate run, not the columns. Per task it resumes that run or starts one, then runs it in the foreground; it hands off for its own task. `migrateOne`, `migrateMove`, `migrateFinish`, `restartSession`, `RunMigrateTask`, `spawnMigrate` and `migrateLog` go.
  - `main.go` (`_migrate`), `command/complete.go`, `policy.yaml` (`task/migrate-one` goes);
  - `command/exits_e2e_test.go`, `command/testdata/exits.golden`: the three `_migrate` cases go (Decision 26).
- Create: `command/migrate_steps.go`
- Test: `lib/gateway/sqlite/schema_test.go`, `command/migrate_e2e_test.go`, `command/migrate_test.go`

**Interfaces:**
- Migration 20's SQL builds each run's qid with the registered `wisp_legacy_qid('run', <task's display id>, <the migration's time>)` (finding 31), so each run has its task's display id, which no other run has. The activity rows come from Decision 21's table. Then it drops `migrate_rebuild`, `migrate_finish` and `migrate_name`.

- [ ] **Step 1: Write the failing tests:**
  - `TestMigration20ConvertsTheProgressColumns`: a store at 19 with four tasks (finish, rebuild only, name only, none). Expected: three parked `migrate` runs with Decision 21's activity states and outputs, caller `{"kind":"user"}`, each task locked; none for the fourth; the columns gone; `wisp-before-20.db` written.
  - `TestMigrateFinishesATaskWhoseRecordsMovedBeforeTheInterruption`, `TestMigrateRebuildsASessionItStoppedBeforeTheInterruption`, `TestMigrateFinishesAMoveInterruptedAfterTheRename`: rewritten to set up the interruption through a converted run (a store at 19 with the columns set, then migrated) and, separately, through a real interruption (pause and SIGKILL). Both finish with `wisp migrate --yes`.
  - `TestMigrateRunFromInsideATaskMovesItLast`: the hand-off; `runs.log`.
  - `TestMigrateWithAnotherNameThanTheParkedRunIsAConflict`: `--name` differs from the parked run's name → `conflict` naming both.
- [ ] **Step 2:** Run `go test ./lib/gateway/sqlite ./command -run 'Migrat|Exits' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement. Then:
  - `grep -rn 'migrate_rebuild\|migrate_finish\|migrate_name' lib command --include='*.go' --include='*.sql' | grep -v 'schema.go\|testdata'` prints nothing;
  - `grep -rn '_migrate\b\|migrateLog' --include='*.go' . | grep -v _test` prints nothing.
- [ ] **Step 4:** Run the full suite, deplint, lint and `sqlc diff`. Expected: PASS.
- [ ] **Step 5:** Commit: `migrate: runs as a workflow; its progress columns become runs; _migrate goes (Decision 26)`. The PR body says:
  - migration 20 runs, and the `wisp-before-20.db` copy is kept;
  - how many tasks a copy of your database converts (Task 123 reads it first);
  - rolling back is installing the previous build and `wisp db restore` of `wisp-before-20.db`, which brings the columns back;
  - Decisions 26 and 29.

**6d is merged and installed before 6e starts.**

---

## 6e: `archive`, `rename`, docs and a rehearsal (PR `arch/6e-workflow-archive-rename`)

### Task 120: The `archive` workflow

**Files:**
- Create: `lib/domain-orchestration/archive/archive.go`, `archive_test.go`; replace `doc.go`
- Modify: `command/archive.go` (plans, starts, runs, or hands off from inside its own session), `command/workflow_run.go`
- Test: `command/archive_e2e_test.go` (new)

**Interfaces:**
- Produces:
  ```go
  const Name = "archive"
  const Version = 1
  type Input struct{ TaskID task.ID; Task, Session string }
  type Steps struct {
    CaptureSnapshot func(ctx context.Context, taskID task.ID) error
    Archived        func(ctx context.Context, taskID task.ID) (bool, error)
  }
  // Plan: archive (local: task.SetArchivedIn and task_archived; undo sets
  // it back), snapshot (unchecked, best effort: preflight finding 29),
  // stop (checked, the pivot: session.Stop, probe session.IsRunning).
  func Plan() run.Plan
  func Workflow(s Steps) run.Workflow
  ```

- [ ] **Step 1: Write the failing tests:** `TestArchiveCompletes`; `TestCtrlCBeforeTheStopUnarchives`; `TestArchiveFromInsideItsSessionHandsOff` (Decision 27); `TestAnAgentArchivesASubTaskButNotItsOwn` (the scope table through the run); `TestEveryArchiveActivityRefusesWithoutACaller`.
- [ ] **Step 2:** Run `go test ./lib/domain-orchestration/archive ./command -run Archive -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the full suite (both golden files unchanged), deplint, `diagram` and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `archive: runs as a workflow (Decision 27)`.

### Task 121: The `rename` workflow

**Files:**
- Create: `lib/domain-orchestration/rename/rename.go`, `rename_test.go`; replace `doc.go`
- Modify: `command/rename.go` (conflict checks as today, then plan, start and run; the hand-written move-back goes), `command/workflow_run.go`; `lib/domain-task/task` and `lib/domain-worktree/worktree` gain `RenameRecords` and `RenameBranch` services
- Create: `command/rename_steps.go`

**Interfaces:**
- Produces:
  ```go
  const Name = "rename"
  const Version = 1
  type Move struct{ Worktree worktree.ID; Repo, RepoDir, From, To string; RenameBranch bool }
  type Input struct {
      TaskID task.ID
      OldName, NewName, NewSession, OldFolder, NewFolder string
      Moves []Move
  }
  type Steps struct {
      LinkConversations func(ctx context.Context, taskID task.ID, from, to string) error
      RunRenameHooks    func(ctx context.Context, taskID task.ID, oldName string) error // after-worktree-rename, through scripts.RunContext
  }
  // Plan: move (checked; undo moves it back and repairs back), repair
  // (checked), records (local, pivot, task_renamed), branch:<repo>
  // (unchecked, best effort), links (unchecked, best effort), hooks
  // (unchecked, best effort). branch and links are unchecked per
  // preflight finding 29: each is safe to run again.
  func Plan(in Input) run.Plan
  func Workflow(s Steps) run.Workflow

  // package task: today's renameRecords, checking task/rename, for the
  // task's own records only (finding 10): records also calls
  // session.RenameIn, snapshot.MoveDirsIn and agent.MoveResumeDirsIn.
  func RenameRecords(ctx context.Context, tx sqlite.Tx, id ID, newName, newSession, newFolder string, moves map[worktree.ID]string) error
  // package worktree: today's git.RenameBranch, checking task/rename.
  func RenameBranch(ctx context.Context, taskID qid.Qid, repoDir, from, to string) error
  ```

- [ ] **Step 1: Write the failing tests:** every test in `command/rename_test.go` and `command/rename_e2e_test.go` passes unchanged; `TestAFailedRepairMovesTheFolderBack`; `TestAFailedHookIsAWarning` (today's text); `TestEveryRenameActivityRefusesWithoutACaller`.
- [ ] **Step 2:** Run `go test ./lib/domain-orchestration/rename ./command -run Rename -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement. `grep -n 'moveFolderBack' command/rename.go` prints nothing.
- [ ] **Step 4:** Run the full suite (both golden files unchanged), deplint, `diagram` and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `rename: runs as a workflow`.

### Task 122: Docs, deplint and comments

**Files:**
- Modify:
  - `lib/domain-platform-workflow/README.md` and each folder's `doc.go`: the engine (Decisions 1–10), what the CLI does in its place until 7b (11–14), and "Adding a workflow" (a `Plan`, a `Workflow` with its `Activities`, the services they call, registered in `command/workflow_run.go`, tests for undo and for no caller);
  - `lib/domain-orchestration/README.md`: a section per workflow with its table (Decisions 18–21), and the `Steps` seam (Decision 16);
  - `lib/domain-orchestration/{restore,resume,prune}/doc.go`: what waits for 7b, and why (Decision 17);
  - `lib/domain-platform-events/README.md`: `run_id`, and that the envelope comes in 7b (Decision 31);
  - `lib/domain-platform-policy/README.md`: services check with the caller from the context;
  - each touched domain's README: its new `service.go`;
  - `README.md`: "Daily use" (workflows, Ctrl-C, `wisp workflow`), "State" (`workflow_run`, kept 30 days; `runs.log`), "For agents" (`_run` replaces `_cleanup` in the list of internal commands; `wisp workflow resume|cancel` for their own runs), "For contributors" (a `Workflows` section; `parked` in the codes list);
  - `DEPENDENCIES.md` (regenerated).

- [ ] **Step 1:** Write the docs.
- [ ] **Step 2:** Run these:
  - `grep -rn 'stage 6' lib command pick README.md` prints only lines that now say what stage 6 did, or `until stage 7`;
  - `grep -rn 'cleanup.log\|migrate.log\|_cleanup\|_migrate' README.md lib command --include='*.go' --include='*.md' | grep -v _test` prints nothing.
- [ ] **Step 3:** Run `go run ./tools/deplint diagram`, then the full suite, deplint, lint and `sqlc diff`. Expected: PASS.
- [ ] **Step 4:** Commit: `docs: workflows`.

### Task 123: Rehearsal on a copy of your database

Run from the scratchpad, never against `~/.local/state/wisp` or the default tmux server.

- [ ] **Step 1: Copy.** Take two copies: `sqlite3 -readonly ~/.local/state/wisp/wisp.db ".backup <scratchpad>/A/wisp.db"`, and the same into `B/`. Before migrating, read on copy A: `SELECT count(*) FROM task WHERE migrate_rebuild OR migrate_finish OR migrate_name IS NOT NULL`.
- [ ] **Step 2: Migrate.** Build `origin/main` before 6a and this branch into the scratchpad. With `XDG_STATE_HOME=<scratchpad>/B`, `HOME` a scratch folder, and `WISP_TMUX_SOCKET` a private `-L` server's folder, run `wisp list --all` with the new build. Expected:
  - `backups/wisp-before-19.db` and `-20.db` exist;
  - `PRAGMA table_info(task)` has no `migrate_` column;
  - `SELECT count(*) FROM workflow_run` equals Step 1's count, all `parked`.
- [ ] **Step 3: Reads.** Run `wisp list --all`, `wisp list --all --json`, `wisp info <task>` for every task, and `wisp workflow list` with the old build on A (no `workflow`) and the new on B, `TZ=UTC`. Expected: the `diff` shows only Decision 28's lines for converted runs, each named in the report.
- [ ] **Step 4: Writes, in a sandbox** (a fresh scratch state folder, the private `-L` server, two scratch repos). Run each command once and check the run is `completed` with every activity `done`:
  - `wisp add R --repos a,b --no-attach`;
  - `wisp rename R S` (after `wisp archive R`);
  - `wisp remove S/a`;
  - `wisp remove S`;
  - a `wisp migrate --yes` of a scratch old-layout worktree.

  Then repeat `add` with a teardown script that sleeps 5 s and a SIGINT to the pid you started at `windows`, and check it was undone. Time `wisp add` and `wisp remove` five times each on the old and new builds, and put the medians in the report.
- [ ] **Step 5:** Commit nothing from the scratchpad. The PR body says:
  - stage 6 is complete;
  - the rehearsal's counts, diff and timings;
  - Decisions 22–30, with a before and after for each;
  - there's no migration in 6e, so rolling back is installing the previous build.

**6e merged and installed completes stage 6.** Stage 7b moves the engine into `wispd`: runs execute there, `_run` and the hand-off go, the `Steps` seam's bodies move into the daemon's domains, `resume`, `restore`, `setup` and `prune` become workflows or chores, and `wisp doctor` arrives.

---

## Questions only the owner can answer

1. **What happens to a run the CLI was running when its process died** (Decision 12), before the daemon exists?
   - A: the next command on that task resumes it first, under the run's own caller and environment, when the new command is yours or the run's own caller's.
   - B: it parks, and you resume it by hand.
   - C: only the same command resumes it.
   - **Recommended: A.** It's what the daemon will do at start in 7b, so nothing changes in behaviour then. B makes a closed terminal during `wisp add` your chore. C refuses `wisp resume X` after `wisp archive X` died with its own session.
2. **The second Ctrl-C parks the run** after the current activity (Decision 13). The alternative is handing the run to a detached `wisp _run`, as the daemon will keep it running.
   - **Recommended: park.** Pressing Ctrl-C twice in a terminal means "stop". A detached run would go on doing things you just tried to stop, with nothing on screen.
3. **`resume`, `resume --all` and `wisp setup` wait for 7b; `prune` needs no workflow of its own** (Decision 17).
   - **Recommended: accept.** `resume` and restore are forward-only and already safe to run again. Their agent starts change with 7b's tokens, and restore at login becomes the daemon's. `prune` already runs `archive` and `remove`, which become runs.
4. **`wisp workflow cancel --abandon`** ends a parked run past its pivot as failed, without undo, and frees the task.
   - **Recommended: keep it, yours only.** Without it, a run that can never finish (its repo deleted, say) holds its task's lock for good.
5. **The event envelope and `setup_run`'s qid wait for 7b**, against stages 3f and 3e2-4, which put them in stage 6 (Decision 31). Stage 6 adds `event.run_id` and writes events in the activity's transaction.
   - **Recommended: 7b.** Consumers, the only readers of the envelope's other parts, come with the daemon, and 7b can then rebuild `event` once with every part filled.
6. **No `wisp doctor` in stage 6** (Decision 32). Parked runs show in `wisp workflow list`, `list`, `info` and the picker.
   - **Recommended: accept.** `doctor`'s other contents (config reloads, consumers, the daemon) are 7b's.
7. **The visible changes, Decisions 22–30:**
   - a new `parked` code that exits 1;
   - `wisp workflow`;
   - Ctrl-C undoes before the pivot and finishes after it;
   - a line when a failed run undid something;
   - `_run` and `runs.log` in place of `_cleanup`, `_migrate`, `cleanup.log` and `migrate.log`;
   - `archive` from inside its session hands off;
   - runs shown in `list`, `info` and the picker;
   - commands wait for or finish a task's unfinished run;
   - concurrent `add`s of one new name can't undo each other.

   **Recommended: accept them all.** Each comes from the spec's workflow section, or from replacing a detached process with a run you can see.
8. **The `Steps` seam** (Decision 16): opening a session's layout, rebuilding a session, Claude settings, conversation links, rename hooks and snapshots stay in `command` until 7b, called through each workflow's `Steps`, which check the policy.
   - The alternative is moving them into `domain-session` and `domain-agent` now, with `restore.go` and `setup.go` changed to call them there.
   - **Recommended: the seam.** Those bodies read the root `config` and `taskhook`, and 7b rewrites agent starts anyway. The seam is about ten functions, each named in one struct, and 7b deletes it.
9. **A run stores its caller's whole environment until it ends** (Decision 10), as the spec says. A daily backup taken while a run is unfinished keeps that environment for 7 days, and a `wisp-before-<N>.db` copy keeps it for good.
   - The alternative is storing only the variables wisp and its scripts need, which would have to be listed.
   - **Recommended: the whole environment.** Teardown and hook scripts may read any variable, and runs are short. If you'd rather, the engine can drop variables whose names end in `_TOKEN`, `_KEY` or `_SECRET`.
