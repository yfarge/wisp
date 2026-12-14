# wisp stage 7b: the daemon takes over

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `wispd` becomes required and, by the end, the database's only writer. It opens the store and runs migrations; it serves every read; it decides who is calling; it applies every hook, routes tool permissions, raises events and delivers notifications; it executes every workflow run and resumes unfinished ones when it starts; and it runs the chores that detached processes and the first command of the day run today. Every `wisp` command becomes a client of it. When wispd can't start, a command asks launchd to start it, waits up to 2 s, then fails and prints the end of `wispd.log`. A hook never fails: it spools.

**Architecture:** Five PRs. Each is merged and installed before the next starts, and each leaves wisp working.
- **7b-1, wispd owns the database and serves reads** (Tasks 7b.1–7b.8): wispd opens the store, migrating and taking the `wisp-before-<N>.db` copy; `GET /v1/tasks`, `/v1/tasks/{ref}`, `/v1/runs`, `/v1/runs/{id}`; `list`, `info`, `workflow list|show` and the picker read through it; commands kick launchd and wait; `install-hooks` installs wispd; a first `wisp doctor`.
- **7b-2, caller identity** (Tasks 7b.9–7b.14): migration 21 adds `agent.token_hash`; `wisp agent claude -- …` and `SessionStart` hand agents their token; the decision moves to `lib/domain-agent/caller` and runs once at wispd's edge; `AI_AGENT` counts and `CLAUDECODE` alone doesn't; `daemon/install` joins the policy file; `wisp title` stops refusing you.
- **7b-3, hooks, the router, status, notifications and events go through wispd** (Tasks 7b.15–7b.22): migration 22 rebuilds `event` with the design's envelope and adds `event_consumer` and `hook_inbox`; `POST /v1/hooks/{harness}`; the spool's applier; `status.changed` and `notification.requested`; wispd's timer replaces `_notify`; the 5 s check is a chore; the router asks wispd for its decision.
- **7b-4, workflows run in wispd** (Tasks 7b.23–7b.33): an endpoint per command; progress streams to the CLI; Ctrl-C per the owner's answer 2; `_run` and the hand-off go; the `Steps` seams are deleted and their bodies move into domains; every write command but 7b-5's becomes a client.
- **7b-5, the remaining commands and the chores** (Tasks 7b.34–7b.41): migration 23 gives `setup_run` a qid; `wisp _setup`; `resume` and `resume --all` become forward-only workflows; `prune` calls the API; the chores; `wisp doctor` complete; `!` commands told apart from tool calls.

**Tech Stack:** Go 1.26, `net/http` over the Unix socket, sqlc 1.31.1 through mise, `modernc.org/sqlite` (WAL), the sandbox (`command/sandbox_test.go`: a private `-L` tmux server and git in a temp folder per test), `tools/deplint`, launchd through `lib/gateway/launchd` and its fake (`launchdtest.Fake`).

**Spec:** `docs/design/2026-12-09-wisp-layered-architecture-design.md`: "Writing: workflows", "Events", "The daemon", "Who is calling", "Agents and harnesses", "Calls made for the build" (1, 4 and 5) and "Pinned for later" (the `!` commands). Research: `docs/research/2026-12-10-daemon-and-clients.md`, `2026-12-10-caller-identity.md`, `2026-12-10-telling-users-from-agents.md`.

The previous plans are `2026-12-11-wisp-stage-6-workflows-plan.md` (Tasks 105–123), whose shape this one follows, and `2026-12-11-wisp-stage-7a-daemon-foundation-plan.md` (Tasks 7a.1–7a.7), whose budgets, test rules and "Files wispd keeps" this one extends.

**Starts after:** stage 6 (`626f266`, `Merge pull request #3 from yfarge/arch/6e-archive-rename`), merged and installed. On 2026-12-12 `origin/main` is `b5fab06`, which adds only docs. Branches, each from `origin/main` after the previous one merges: `arch/7b-1-daemon-reads`, `arch/7b-2-caller`, `arch/7b-3-hooks-events`, `arch/7b-4-workflows`, `arch/7b-5-commands-chores`. Paths are from the repo root. The repo has no `CLAUDE.md` or `AGENTS.md`.

## What was measured

| Piece | On `b5fab06` |
|---|---|
| wispd | `apps/wispd`: `Run(ctx, Options)` serves `/v1/health` and `/v1/version` (`internal/server`), holds `wispd.lock` (`internal/instance`), and drains the spool every 2 s with `Options.Apply == nil`, so nothing in `spool/new` is applied. It imports no domain and opens no SQLite. |
| Caller evidence | `apps/wispd/internal/caller`: `PeerOf`, `Evidence{Peer, Client, TmuxPane, Token}`, and `token.go` (`Issue`, `HashSecret`, `TokenClaim.Matches`). Nothing calls `Issue`. |
| Client | `lib/client`: `HookBudget` 30 ms, `RouterBudget` 150 ms, `ProbeBudget` 300 ms, `CommandBudget` 2 s; `Do`; `Check` returns `*SkewError`. Nothing calls `spool.Put`. |
| launchd | `lib/gateway/launchd`: `Install`, `Uninstall`, `Status`. No `kickstart`. `launchdtest.Fake` records calls and answers per verb. |
| Daemon tests | `command/daemon_e2e_test.go`: `startDaemon(t, home, state)` runs the test-built `wisp _daemon` and kills only its own pid. |
| The caller | `command/actor.go:24`: `isAgent()` is `CLAUDECODE == "1"`. `currentActor` walks `ps` parents to a pane pid for an agent and takes the scope from `subtasks.Scope`. `AI_AGENT` appears nowhere. `common/actor.Actor{Kind, Task, TaskID, Pane, Scope}`. 63 test lines set `CLAUDECODE`. |
| Policy | `hooks/install` is already a rule (`command/hooks.go:48`). `wisp daemon install` refuses through `refuseAgentDaemon` (`command/daemon.go:96`), on `isAgent()`. `wisp title` refuses the user (`command/title.go:27`). |
| Schema | 20 migrations. `agent` has no `token_hash`. `event`: integer `id`, `at`, `kind`, `task`, `task_id`, `repo`, `actor`, `actor_task`, `actor_pane`, `detail`, `run_id`. `setup_run.id` is an integer, referenced by `status.setup_run_id`, `status_history.setup_run_id` and `pending_notification.setup_run_id`. |
| Events | 14 kinds (`lib/domain-platform-events/log/log.go:46-61`). `consumer` is a `doc.go`. `eventlog.Find` has one caller (`command/migrate.go:588`). |
| Hooks | `wisp hook claude <event>` (`command/status.go` `RunHook`) does status, agent, conversation, resume command and title in-process. `report` schedules a `pending_notification` and spawns a detached `_notify`, which sleeps 2 s. `install-hooks` registers 11 events with a 10 s timeout. |
| Router | `wisp _hook <PreToolUse\|PostToolUse>` (`command/hook_router.go`) finds the task from `cwd` (`taskOfCwd`, which opens the store) and calls `taskhook.Route`, which reads each target repo's `.claude/settings.json`, runs its hooks, and applies its permission rules (`taskhook/permissions.go`, 1,964 lines). |
| Status | `status.Set` stamps `since` with `time.Now()`. `status_history` keeps 90 days (`status.Retention`). `wisp status-line` runs `check` and `keepRestore` every 5 s, per tmux client. `lib/domain-platform-notification` has `channel` and `desktop`. |
| Reads | `view.Item` and its rows are plain, JSON-tagged structs. `list` and `info` build a `view.Composer` per call; the picker keeps one and reloads every 1 s (`pick/model.go:139`). Targets resolve in `command/target.go` with the process's `cwd` and `tmux.CurrentSession()`. |
| Workflows | `lib/domain-platform-workflow/run`: `Engine.Start`, `Execute(ctx, id, sig)` with `Cancel`, `Park`, `Release`; `Storable` drops secret-named variables from a stored environment and `ResumeEnv` takes them from the resuming process (stage 6, ruling Q9). `command/workflow_run.go` holds `startRun`, `meetHolder`, `finishInterrupted`, `runForeground`, `relaySignals`, `handOff`, `detach`, `runInChild` and `_run`. |
| Steps seams | `add.Steps` (`Settings`, `OpenSession`, `OpenRepoWindows`, `ResumeSession`, `OpenSetupWindow`, `InTx`), `remove.Steps` (`CaptureSnapshot`, `ResumeSession`, `OpenRepoWindows`, `Purge`), `migrate.Steps` (`CaptureSnapshot`, `ClientsOn`, `SwitchAway`, `SwitchBack`, `ResumeSession`, `LinkConversations`, `Settings`), `archive.Steps` (`CaptureSnapshot`, `Archived`), `rename.Steps` (`LinkConversations`, `RunRenameHooks`), filled by `command/*_steps.go`. |
| Store opens in the CLI | `openStore` (daily backup, legacy import) in 20 commands; `quietStore` in `pane`, `hook`, `_notify`, `status-line`, `snapshot`, `_watch-agent`, `jump`, completion; `sqlite.Open` directly in `_hook`, `import`, `db`, `_run` and `runInChild`. |
| Restore, setup, prune | Nothing runs `wisp resume --all` but you: `tmux-init` doesn't, and there's no launchd job for it. The setup window runs `wisp setup --run <id> <task>/<repo>`. `prune` runs child `wisp archive` and `wisp remove` (`runWs`). |
| Chores today | `_purge`, spawned by `add`, `tmux-init`, `migrate` and `remove`'s `purge` activity. The daily backup in `openStore`. Snapshots from tmux hooks (`wisp snapshot`), the status line and the Steps. No config reload. |
| Agent starts | `startAgents` types each pane's command (`claude`, `claude --resume <id>`) with `tmux.SendLine`, 4 at a time (`agentBatch`), and spawns `_watch-agent` per resumed agent. Agent windows from `[[windows]]` are typed the same way (`openWindows` → `runIn`). |
| Pinned tests | `command/testdata/exits.golden` (77 cases; `usage: title as the user`, `usage _run`, `refused: _run`, `usage: _run's id` change here), `command/testdata/reads.golden`. |

## Decisions

### wispd and the store

1. **wispd is required, and there is one code path** (the owner's answer 1).
   - Every command reaches wispd through `command/daemon_client.go`'s `daemon(ctx)`. It calls `client.Ensure`: when nothing answers, it asks launchd to start wispd (`launchd.Kickstart`, `launchctl kickstart gui/<uid>/dev.wisp.daemon`), then asks again every 50 ms for up to 2 s. Still down, the command fails with code `internal`: `wisp: wispd isn't answering (<why>); the end of <log>:` and the log's last 20 lines.
   - When wispd answers with another build (an upgrade not yet picked up), `Ensure` asks it to restart (`POST /v1/restart`, Decision 4) and waits the same 2 s for this build.
   - A kick finding no job (`launchctl` exits 113) fails at once: `wisp: wispd isn't installed: wisp install-hooks installs it`. On Linux (`launchd.ErrNoLaunchctl`) it fails at once with `wisp: wispd isn't running: start it with wisp _daemon`.
   - Hooks and the status line never wait: they kick without waiting (`launchd.KickDetached`), at most once every 2 s (the mtime of `spool/kicked`), and go on.
   - Rejected: a fallback that writes in-process when wispd is down. That is two code paths, and the owner ruled it out.
2. **Migrations run only in wispd.**
   - wispd opens the store when it starts, before it listens: `sqlite.Open` migrates and takes `backups/wisp-before-<N>.db` as today. The legacy JSON import that `openStore` does on first use stays there until 7b-5 moves it into wispd with `wisp import`.
   - Every other process opens with the new `sqlite.OpenCurrent`, which never migrates. A database behind this build fails with `conflict: wisp.db is at schema <n>; this wisp needs <m>: wisp daemon status`. A database ahead of it fails as `Open` does today.
   - A command reaches `OpenCurrent` only after `daemon(ctx)` saw this build answer, so wispd has migrated. Until 7b-3, hooks and the status line open with `OpenCurrent` and stop quietly on a database behind them, after kicking. The cost: status events from the seconds between installing a schema PR (7b-2) and wispd restarting are lost.
   - The daily backup stays in `openStore` until 7b-5 moves it into a chore.
   - wispd opens the store before listening, so a long migration can outlast a command's 2 s wait. That command fails with the log's tail, which says `wispd: migrating wisp.db to <n>`; the next one works. Each schema PR's body says to run `wisp daemon status` once after installing.
3. **Two writers until 7b-5** (the brief's call). The CLI and wispd both write while 7b-1 to 7b-4 are in. WAL and `busy_timeout(5000)`, which `dsn` already sets, cover it, and every transaction is `BEGIN IMMEDIATE`. 7b-4 makes every workflow command and every database-only write a client; the commands 7b-5 converts (`resume`, `setup`, `prune`, `snapshot`, `_watch-agent`, `tmux-init`, `import`, `db restore`, `explain`, `jump`, completion) still open the store until then. `TestOnlyWispdOpensTheStore` (Task 7b.31) lists them, and 7b-5 empties the list. wispd is the only writer once 7b-5 is installed.
   - Why: each PR stays small enough to review and roll back, and stage 6 already runs several writers (the CLI, hooks, `_run`) on this setup.
   - The cost if wrong: a command waits up to 5 s behind a long wispd transaction and then fails with `internal`. wispd keeps every transaction short: nothing runs a script or tmux inside one.
4. **Restarting wispd on purpose.** `POST /v1/restart` makes wispd stop as it does when its executable changes, and exit 75 (`wire.ExitRestart`). launchd starts it again after its 1 s throttle (`ThrottleInterval`, R11). From 7b-4 it first stops each run it executes after the current activity (Decision 27).

### Reads

5. **Wire types mirror `view`.** `wire.Task` and its rows copy `view.Item` and its rows field for field, with the same JSON names, because `wire` imports only `common/*` and the design keeps domain types off the wire. `TestWireTaskMatchesViewItem` (in `apps/wispd`, which imports both) fills every field of a `view.Item` by reflection, converts it, and compares the two JSON encodings. The CLI turns a `wire.Task` back into a `view.Item` (`command/wireview.go`), so `printTable`, `printInfo`, `list --json` and `reads.golden` don't change. `wire.Run` carries what `wisp workflow list|show` prints and never a run's input or environment.
6. **Requests carry the caller's folder and pane.** Every CLI request sends `Wisp-Cwd` (its working folder), beside 7a's `Wisp-Tmux-Pane`. wispd resolves a command's target with them: `command/target.go`'s `resolveTarget` and `lookupTarget` move to `lib/domain-task/task/target.go` as `task.Resolve`, and the "session you're in" comes from the pane's session in tmux, not from the client's `$TMUX`.
7. **Errors keep their codes.** wispd answers a failed call with `wire.Error{Code, Message}`, where `Code` is the `errs` code. `command.fromWire` turns it back into `errs.New(errs.Code(code), …)` with the same text, so exit codes and messages are byte for byte as before.
8. **The picker in 7b keeps polling, through the API.** Its `Load` is `GET /v1/tasks` within `ProbeBudget`, every 1 s as now, and wispd keeps one `view.Composer` for its life, so the caches the picker had are now shared by every reader. The picker no longer opens the store. It restarts when wispd's build differs from its own, in place of `st.NewerSchema()` and `replacedSince`. On `ErrDown` it kicks without waiting and shows `reload: wispd isn't answering`, keeping its last rows, as it shows any load error today. Its actions still run child `wisp` processes. Stage 8 replaces polling with `GET /v1/watch`. The picker doesn't report a `config.toml` that wispd's config chore couldn't reload (Decision 38): that waits for stage 8 too; until then `wisp doctor` says it (7b-5 F12).
9. **`wisp install-hooks` installs or updates wispd's launch agent** (the owner's answer 4), with `wisp daemon install`'s code, after the hooks and the skill. It prints `wisp: wispd <build> is running (launchd: dev.wisp.daemon)`. `wisp install-hooks --remove` leaves the daemon: wisp can't run without it, and `wisp daemon uninstall` stays for that.
10. **Tests bring their own wispd.** `newSandbox` starts `wisp _daemon` with the sandbox's environment (`startDaemon`), waits for health, and on cleanup sends SIGTERM to that pid and waits before `waitForDetached`. It also puts `launchdtest.Fake` first on `PATH`, so a kick is recorded and starts nothing. Tests outside the sandbox that call a command in-process use `testDaemon(t)`, the same thing without tmux. No test uses real launchd or the owner's state. The design's 2 s wait is tested against a daemon the test starts when the fake records the kick.
    - Why: a test that reached launchd would start or restart the owner's wispd.
    - The cost if wrong: starting a wispd per sandbox adds about 50 ms to each e2e test, and a test whose daemon dies says `wispd isn't answering` rather than what failed; `newSandbox`'s cleanup prints the test's `wispd.log` when the test failed.

### Who is calling

11. **`lib/common/actor.Actor` stays** (the brief's call). It gains `AgentID string` (the agent's qid) and the kind `system` for wispd's chores, and is filled only at an edge: wispd's, or a CLI command's until 7b-4. The design's `common.Actor{User, Agent}` names the same facts: `Kind` says whether an agent acts, and the user is always you. Renaming it would touch every policy call and every stored caller for no change in what is decided. The cost if wrong: a later rename is mechanical. Stored callers (`workflow_run.caller`, `worktree.added_by`) gain `agent_id` and keep their other keys.
12. **The decision** is `caller.Decide` in `lib/domain-agent/caller`, run once per request at wispd's edge, and by a CLI command in-process on its own evidence until 7b-4.
    - A caller is an agent when it sends any token (valid or not), has a process a harness adapter recognises among its parents, or has `AI_AGENT` set (the client sends `Wisp-AI-Agent: 1`; a header that can only restrict is safe to trust). `CLAUDECODE` alone no longer counts. Anything else is you.
    - Which agent: a token that matches an agent's `token_hash` names that agent; otherwise the nearest parent that is a tmux pane's first process (`#{pane_pid}`) names the pane, and the pane's open agent and task. `Wisp-Tmux-Pane` is a hint only, as now.
    - The scope comes from `subtasks.Scope`, added by the edge: `domain-agent` can't import `domain-task`. A token that matches nothing still makes the caller an agent, with no task and an empty scope.
    - Every signal can only restrict. An agent wispd can't place (no pane, no matching token) has no task and nothing in scope.
13. **Tokens.** `Issue`, `HashSecret` and the claim move from `apps/wispd/internal/caller` to `lib/domain-agent/caller`.
    - `wisp agent claude -- <command…>` asks wispd for a token for its pane's agent (`POST /v1/agents`, which starts or reopens the agent row as `SessionStart` does and stores the hash), then `exec`s the command with `WISP_AGENT` set. The pane's shell only ever sees the command line; the token is in the agent's process and its children.
    - Every agent start wisp makes goes through it: `[[windows]]` agent commands, `startAgents`' fresh and resume commands, and add's agent windows.
    - A Claude started some other way (you type `claude`) gets its token at `SessionStart`: when the hook's environment has no `WISP_AGENT`, the hook asks for one and appends `export WISP_AGENT=<token>` to `$CLAUDE_ENV_FILE`, which Claude Code sources for its Bash tool, never for the pane's shell. With no answer the agent has no token, and the parent check still finds it.
    - Restore issues a new secret for the same agent id.
14. **Refusals move into the policy file.** `daemon/install` ("install or remove wispd's launch agent", agents refused, "it changes what runs at the user's login") replaces `refuseAgentDaemon`. `hooks/install` is already there. Every refusal now goes through `check.CheckActor`.
15. **`wisp title` stops refusing you.** It names the conversation of the agent in the pane it runs in; it fails only where there's none (`not found: wisp title names the conversation of an agent in a wisp task's pane; this isn't one`). The `exits.golden` case `usage: title as the user` becomes that `not found` case.
16. **`!` commands** (the owner's answer 3) come last, in 7b-5, gated on a check that a `!` command fires no `PreToolUse`. Decision 37.

### Hooks, events and status

17. **The event envelope (migration 22).** `event` is rebuilt as `id` (`qid::event:<uuidv7>`), `seq`, `type`, `schema` (1), `partition_key`, `payload` (JSON), `produced_at` and `source` (JSON: `kind`, `agent_id`, `task_id`, `task`, `pane`, `run_id`, `request_id`, each left out when empty).
    - `seq` is not in the design. It is `MAX(seq)+1`, taken inside the writing transaction, which is always `BEGIN IMMEDIATE`, so it follows commit order. Consumers keep their place by `seq`: two processes can make UUIDv7s out of commit order within one millisecond, and a consumer reading by `id` would skip one.
    - Old rows: `id` from `wisp_legacy_qid('event', CAST(id AS TEXT), at)`; `seq` the old `id`; `type` the old `kind`, unchanged; `payload` the old `detail` with `task`, `task_id` and `repo` added; `source` from `actor`, `actor_task`, `actor_pane` (with the pane's agent where `agent.pane_id` knows it) and `run_id`; `partition_key` the `task_id`.
    - The 14 kinds keep their names, so nothing that reads them changes. New types use the design's dotted names: `status.changed`, `notification.requested`, `turn.started`, `turn.ended`, `setup.failed`.
    - Each type's payload is a Go struct registered with `log.Register(type, partitionKey func(payload) string)`, checked when written.
18. **Consumers.** `event_consumer(consumer, last_event_id, last_seq, failing_since, error)`. `consumer.Dispatcher` runs in wispd: after each of wispd's own commits it is woken, and it also polls every 1 s, for the CLI's writes until 7b-5. It hands each consumer the events after its `last_seq`, in order, and moves `last_seq` in the same transaction as the consumer's own writes. A failing consumer is retried after 1 s, 5 s, then every 30 s, logs once per new error, and shows in `wisp doctor`; it blocks only itself. Consumers must be safe to see an event twice.
19. **The hook path.** `wisp hook claude <event>` builds a `wire.HookEnvelope` and posts it to `POST /v1/hooks/claude` within `HookBudget`.
    - On a miss (down, slow or a skew it can't use) it puts the envelope in the spool, kicks, and exits 0. It always exits 0 (`guardHook` stays).
    - wispd applies a posted envelope and a spooled one with the same function, `hooks.Apply` (`wispd.Options.Apply` from 7b-3). It drops one whose id is in `hook_inbox`, and writes the id in the same transaction as what the event changed.
    - **An older event never overwrites a newer status.** `status.Change` gains `At` (the envelope's `at`); `status.Set` writes nothing when `At` is before the stored `since`, and stamps `since` with `At`.
    - **Answers.** `UserPromptSubmit` waits for its answer within `HookBudget`, as all hooks do, and prints the title reminder wispd returns, as `applyTitle` prints it today. Without an answer the prompt goes through unnamed. `SessionStart`'s answer carries the token (Decision 13).
    - Hooks whose work needs the hook's own processes read them in wispd from the envelope's `ppid` while the hook waits; a spooled one whose processes are gone is applied as if `claude -p` weren't running.
20. **Status changes are events.** `status.Set` records `status.changed` (partition key the agent's id, or the setup run's) in its transaction, with `from`, `to`, `reason`, `source`, `notify`. `status_history` stays for `wisp explain`.
    - The `status/notify` consumer schedules a `pending_notification` for a change to needs you or done with `notify` set, as `report` does today.
    - wispd's timer, every 250 ms, takes the due rows (`notify.Delay`, 2 s, unchanged), builds each note as `notify.Deliver` does, and records `notification.requested`.
    - The `desktop` consumer delivers it. `_notify` and `spawnNotify` go.
21. **The status line only reads.** `wisp status-line` prints the queue from `GET /v1/queue` within `ProbeBudget`, or nothing on a miss (and kicks). `check`, `clearExitedOwners` and `captureSnapshots` become wispd's 5 s chore, run once rather than once per tmux client. `wisp jump` reads the queue the same way and switches tmux itself.
22. **The router.** `taskhook.Route` splits in two.
    - Deciding (which repos a call targets, their hooks, their permission rules) moves to `lib/domain-repo/permissions` with `permissions.go`, unchanged.
    - Running the hooks and combining their answers stays in `taskhook` as `taskhook.Run`.
    - `wisp _hook` posts the call to `POST /v1/router` within `RouterBudget`; wispd finds the task from `cwd` and answers with each repo's hooks, its rule decision, or its settings error. `_hook` runs those hooks itself, in the repo's folder, with Claude's timeouts, as today (design call 1).
    - **With no answer:** `PreToolUse` answers `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"ask","permissionDecisionReason":"wisp couldn't reach wispd; asking you"}}`. `PostToolUse` spools its envelope and exits 0, so the repo's `PostToolUse` hooks don't run for that call (the design's rule).
    - Blocks are reported as a `RouterBlocked` envelope on the hook path, so `hook_blocked` events spool too.
23. **Pane hooks are hooks.** `wisp pane register|seen|status|set-resume`, which tmux and agents run, post `wire.HookEnvelope{Harness: "wisp", Event: "pane-register"|…}` to `POST /v1/hooks/wisp`, and spool on a miss.
24. **Agent-activity events are pruned.** Once an hour wispd deletes `status.changed`, `turn.started`, `turn.ended` and `notification.requested` events that every consumer's `last_seq` has passed and that are older than 7 days. Every other event is kept for good.
25. **`turn.started` and `turn.ended`** are recorded by the applier for `UserPromptSubmit` and `Stop` (`lib/domain-agent/turn`). Nothing consumes them yet. The applier still sets status itself through `status.Map`, rather than status consuming turn events. That is the design's later shape; it needs per-agent ordering that nothing else needs yet.

### Workflows in wispd

26. **wispd executes every run** (`apps/wispd/internal/runner`).
    - A command's endpoint checks, plans and starts the run, then executes it in a goroutine. It replies `202` with the run's id.
    - The CLI then reads `GET /v1/runs/{id}?watch`: newline-delimited JSON, one `wire.RunUpdate` per line. Each line is either an engine line (what `Options.Out` wrote) or the run's state at a checkpoint. The last line holds the end: completed, or the error's code and message.
    - The CLI prints the engine lines to stderr as `runForeground` does today, and exits with the error.
    - A stream that ends without an end (wispd restarting) is read again through `daemon(ctx)`.
27. **Upgrades and restarts.** When wispd's executable changes, or on `POST /v1/restart`, it sends `run.Release` to every run it executes. Each stops after its current activity, unowned, with no time limit before the pivot and the 10-minute limit after it. Then wispd exits 75. The next wispd resumes them.
28. **wispd resumes unfinished runs when it starts.** Every `running` or `undoing` run whose owner has stopped (stage 6's interrupted runs included) is executed again, as its stored caller and with its stored environment. Parked runs wait for you. A command that meets a task's run no longer finishes it in a child: wispd is already finishing it, so the command gets stage 6's `conflict: <task> is busy` while it runs.
29. **Ctrl-C** (the owner's answer 2).
    - **The first, before the pivot:** the CLI posts `POST /v1/runs/{id}/cancel` and keeps showing progress; the run undoes, and the CLI exits 1 with `wisp: cancelled: <workflow> of <task> undone`.
    - **The first, at or after the pivot:** the CLI prints `wisp: past the point of no return; finishing` and keeps showing progress.
    - **The second:** the CLI stops watching and exits 1 with `wisp: stopped watching; the run goes on: wisp workflow show <display id>`. The run goes on in wispd. This replaces stage 6's "second Ctrl-C parks". `wisp workflow show <id>` watches it again.
    - SIGHUP and SIGTERM to the CLI stop it watching, silently.
30. **The environment.**
    - The CLI sends its whole environment with each command, over the 0600 socket.
    - wispd stores it as `run.Storable` stores it (secret-named variables dropped, stage 6's ruling Q9) and keeps the whole of it in memory for that execution only.
    - `wisp workflow resume` sends the resumer's environment, which fills the secret names (`run.ResumeEnv`).
    - A run wispd resumes when it starts has no secret-named variables. A script that needs one fails there, and the run is undone or parks as any failure does.
31. **What goes.** `_run`, `handOff`, `detach`, `runInChild`, `resumeInChild`, `relaySignals`, `runForeground`, `finishInterrupted`, `finishUndo`, `runs.log` and the migrate lock file. `archive`, `remove` and `migrate` from inside the session they stop switch the terminal away first, client-side, as they do today, then post. Their background lines change (Decision 40).
32. **The `Steps` seams are deleted.** Each body moves into the domain that owns it, and deplint checks every move.

    | Body | Moves to |
    |---|---|
    | `taskWindows`, `repoWindows`, `waitWrap`, `openWindows`, `keepAgentOut`, tags, `buildSession`'s layout half | `lib/domain-session/session/layout.go` (`Layout`, `Open`, `Rebuild`) |
    | agent start and resume commands, `startAgents`, `_watch-agent`'s check | `lib/domain-agent/harness/claude` (`StartCommand`, `ResumeCommand`, through `wisp agent claude --`) and `lib/domain-agent/agent` (`Starts`) |
    | `writeTaskSettings`, `linkClaudeProjects` (conversation links), the trust entry | `lib/domain-agent/harness/claude` |
    | the rename hooks | `lib/domain-setup/runs` (`RunRenameHooks`) |
    | `captureSnapshots` | `lib/domain-session/snapshot` (`Capture`) |
    | `migrate`'s `ClientsOn`, `SwitchAway`, `SwitchBack` | `lib/domain-session/session` |
    | `archive`'s `Archived`, `add`'s `InTx` | the workflow packages, calling `domain-task` and `sqlite` directly |

    The composition that needs both a session and agents (rebuilding a stopped task with its agents) is `domain-orchestration`'s job. It lives in the workflow that needs it, with the shared part in `lib/domain-orchestration/resume` (`Rebuild`), which `add`, `remove`, `migrate` and `restore` may import (folder rules change to `[resume]`).
33. **Config.** wispd loads `config.toml` through `domain-platform-config` and each domain's `config` folder (`apps/wispd/internal/compose.Config`), as the root `config` package does today. The root `config` package keeps only what CLI-side code still reads (the picker's binding and `tmux-init`), and `TestRootConfigIsOnlyReadBy` pins those readers.
34. **Add's undo runs teardown when setup had started** (carried from stage 6). `setup:<repo>`'s undo, when its run had started (`setup_run.started_at` set and the window opened), runs the repo's teardown through `runs.Teardown` before it deletes the run. Its failure parks the run, since what setup made outside the worktree (a per-task database) may still be there.

### The remaining commands and the chores

35. **`resume` and `resume --all` become forward-only workflows** (`resume`, `restore`), pivot at their first activity, so Ctrl-C stops after the current activity and running them again picks up. `wisp resume --all` stays manual: nothing runs it automatically today.
36. **Setup reports to wispd.** The setup window runs `wisp _setup <setup run qid> <task>/<repo>`, which runs the scripts in the window, as `runInWindow` does, and reports start and finish to `POST /v1/setup/{id}/started|finished`. wispd writes `setup_run` and the window's status, and raises `setup.failed`, which `status` consumes (needs you, as now). A failed setup shows ✗ with `r` to retry, and never parks a run (design call 4). Migration 23 gives `setup_run` its qid (`qid::setup_run:…`) and display id, and rewrites the references in `status`, `status_history`, `pending_notification`, and the `setup:<repo>` outputs of unfinished `add` runs.
37. **`!` commands** (the owner's answer 3). The router's `PreToolUse` and `PostToolUse` for `Bash` tell wispd which tool calls are in flight in each conversation; `PermissionRequest` marks a call as one you approved.
    - A caller in an agent's process tree is yours when that agent's current conversation has no `Bash` call in flight, or when the call in flight had a permission prompt.
    - A call in flight is one whose `PreToolUse` came and whose `PostToolUse` hasn't, for at most its timeout.
    - This is gated, in Task 7b.40, on the owner's check that a `!` command fires no `PreToolUse`. If it does, the task stops there and the PR body says so.
38. **The chores** wispd runs (`apps/wispd/internal/chores`). Each runs as the `system` actor with the plist's environment.

    | Chore | When | Replaces |
    |---|---|---|
    | status check, exited owners, snapshots | every 5 s | the status line's `check` and `keepRestore` |
    | notifications due | every 250 ms | `_notify` |
    | trash purge: `wisp _purge` at background priority, as wispd's child, one at a time (7b-5 F10) | after a remove's `purge` activity, an add, or a migrate that moved the old trash, at start, and hourly | `_purge` started detached by add, migrate, remove and `tmux-init` |
    | daily backup | at start and hourly, once per day | `openStore`'s |
    | snapshots asked for by tmux hooks (`POST /v1/snapshot`) | 500 ms after the last ask, for any session, then one capture of them all (7b-5 F27) | `wisp snapshot` |
    | status-history pruning, 7 days | hourly | 90 days, on the status check |
    | run sweep (`run.Sweep`) | hourly | only at end states |
    | event pruning (Decision 24), the hook inbox, and the tool calls that ended or timed out a day before (7b-5 F17) | hourly | — |
    | config reload: the config wispd's reads, composer and chores share (7b-5 F12) | on a change to `config.toml`'s mtime or inode, checked every 2 s | one load per process |
    | `wispd.log` | at start and daily: past 10 MB, copied to `wispd.log.1` and truncated | — (7a left it) |

    wispd never prunes tasks on its own: `wisp prune` stays interactive, and its archive and remove calls become API requests.
39. **`wisp doctor`** reports what wispd knows: its build and uptime against this `wisp`, launchd's state, the spool's counts, parked runs, interrupted runs (7b-1); failing consumers and the last config reload error (7b-5). It exits 1 when wispd doesn't answer, a consumer is failing, or the config is rejected; 0 otherwise.

### Visible behaviour

Each change needs the owner's answer (Question 4) and is pinned by a golden case or a named test.

40. 
    - A command fails when wispd can't start (Decision 1). (`TestDaemonDownFailsWithTheLogTail`)
    - A second Ctrl-C stops watching (Decision 29). (`TestASecondCtrlCStopsWatching`)
    - `wisp title` names your conversation too (Decision 15); `exits.golden`.
    - `CLAUDECODE=1` alone is you: a command typed in an IDE terminal is no longer refused. (`TestClaudecodeAloneIsTheUser`)
    - `wisp agent claude -- …` is new, and agent windows type it (Decision 13).
    - `install-hooks` installs wispd (Decision 9).
    - `remove`, `archive` and `migrate` from inside their own session say `wisp: <verb> goes on in wispd: wisp workflow show <display id>` in place of the `runs.log` lines. A failure there is no longer shown in a tmux message (ledger 65 deletes `ShowMessageUntilKey`): `wisp workflow show` shows it. (`TestAFailedRemoveFromInsideTheSessionIsShown`, rewritten; `TestArchiveFromInsideItsSessionSwitchesAwayFirst`: archive says it on stderr, and nothing on stdout; `TestMigrateRunFromInsideATaskMovesItLast`)
    - Removing a task switches every terminal showing its session to its last session, or the next, before the session stops, not only the one that ran the command (F8). (`TestRemovingATaskSwitchesEveryTerminalShowingIt`)
    - A remove undone after its stop switches those terminals back to the session it brings back, each still where it was moved to; one you moved since stays. (`TestAnUndoneRemoveSwitchesTheTerminalBack`, `TestSwitchBackLeavesATerminalYouMovedSince`)
    - A wisp whose executable was replaced since it started no longer restarts the new build's wispd: it fails with `<skew>; <path> was replaced since this wisp started: run the command again`, and a run it watches goes on, `the run goes on: wisp workflow show <id>` (F21). (`TestEnsureLeavesTheWispdOfTheBuildThatReplacedThisWisp`)
    - A command that starts a run (`add`, `remove`, `archive`, `rename`, `migrate`) waits up to `client.StartBudget` for wispd's checks, not 2 s; checks that take longer than `wire.StartWithin` start nothing, and say so. (`TestARemoveWhoseChecksTakeTooLongStartsNothing`)
    - Teardown runs in wispd: it no longer reads your terminal, its output comes through a pipe, and Ctrl-C lets a running teardown finish before undoing (F26). (`TestCtrlCFromTheTerminalLetsTeardownFinish`)
    - Archiving a task switches every terminal showing its session to its last session, or the next, in the run's stop, after its checks, not only the one that ran the command, and not before the run starts: a terminal stays on the session while the archive is checked (F8). A stop that fails switches them back. (`TestTheStopSwitchesEveryTerminalAwayFirst`, `TestArchiveFromInsideItsSessionSwitchesAwayFirst`)
    - `wisp archive` from inside its session with no other session to switch to says `couldn't switch away to stop the session: no other tmux session to switch to`, in place of tmux's own error after that colon. (`TestPrepareTellsAnArchiveInItsOwnSession`)
    - The rename hooks run in wispd: their output comes through a pipe, and a hook that fails is a warning on the run's stream; they still read no terminal (F26). (`TestRenameHooksGetNoStdin`, `TestRenameHooksRunInEachWorktree`)
    - A closed terminal no longer cuts an archive or a rename short: the command stops watching, and the run goes on in wispd. (`TestAHungUpArchiveGoesOnInWispd`, `TestAHungUpRenameGoesOnInWispd`)
    - An archive or a rename that meets an interrupted run holding its task says the task is busy, and wispd finishes that run; `wisp: finishing the <archive|rename> of <task> that was cut short (run <id>)` and the undo's `finishing the undo … first` are gone from both, and a run of the same kind is no longer counted as their own. (`TestAnArchiveOrRenameMeetsAnInterruptedRunOfItsTaskByResumingIt`, `TestAnArchiveCutShortIsFinishedByTheNextWispd`)
    - When wispd restarts while a command watches its run (an upgrade, or a crash), the next wispd finishes the run and the command exits with its result, but it may not say what the run says once it completes: `wisp: archived <task>; wisp resume <task> brings it back`, `wisp: bring it back with wisp resume <new>`, or what add tells an agent. Its watch reaches the new wispd after the run ended. `wisp workflow show` shows the run. This holds for every workflow wispd runs (F3). (`TestAnArchiveCutShortIsFinishedByTheNextWispd`)
    - When wispd stops answering while a command watches its run (an upgrade, a restart, a crash), the command says once `wisp: <why it can't reach wispd>` (as `wisp: wispd isn't answering …`) and `wisp: trying again until wispd answers`, tries again until one answers, and goes on watching the run. (`TestTheStreamReconnectsAcrossARestart`, `TestWorkflowShowReconnectsAcrossARestart`)
    - Two `wisp migrate` no longer refuse each other (`a wisp migrate is already running …`): wispd executes one migrate run at a time, and one started or resumed while another executes waits its turn, saying `wisp: waiting for wisp migrate`, `wisp workflow resume` of a migrate run included. A `wisp migrate --yes` that meets a task whose migrate run is under way (another `wisp migrate`'s, or one wispd resumed as it started) follows that run to its end, saying `wisp: the migrate of <task> is under way (run <id>); following it`, then moves what it left, so neither fails nor cancels the other's tasks; its plan notes such a task `(its migrate run <id> is under way: this follows it)`, and a signal only stops it following. `wisp workflow cancel` of a migrate run no longer waits for the migrate lock, which is gone; one still waiting its turn that has done nothing is cancelled at once. (`TestTwoMigrateYesQueueInWispd`, `TestAMigrateDuringWispdsStartFollowsTheRunItResumes`, `TestTwoMigratesQueueInWispd`, `TestCancellingAQueuedRunEndsItAtOnce`, `TestCancellingAQueuedParkedRunEndsItAtOnce`)
    - A hang-up, a shutdown or a second Ctrl-C during `wisp migrate` stops it watching: the task's run goes on in wispd to its end, not left for the next migrate; the migrate still stops there, `wisp: stopped; run wisp migrate again to move the rest`. (`TestAMigrateHangUpLeavesTheRunGoingOnInWispd`)
    - A Ctrl-C while wispd checks a task, before its run starts, no longer stops the migrate before the run: the run starts and is cancelled, so a fresh run ends cancelled, and a run a migrate cut short is undone rather than left as it was. The checks' git and lsof run in wispd, so the Ctrl-C no longer reaches them. (`TestACtrlCDuringATasksChecksCancelsItsRun`, for a fresh run and a converted one; `TestMigrateStoppedDuringATasksChecksStartsNoRun` and `TestMigrateStoppedWhileACheckFailsLeavesTheRunAsItWas` are gone)
    - Migrating a task switches every terminal showing its session to its last session, or the next, in the run's stop, after its checks, not only the one that ran the command (F8), and switches them back once the session runs again, each still where it was moved to. A terminal it can't switch back is `wisp: warning: switching the terminals back to <session>: <err>`. (`TestMigrateRunFromInsideATaskMovesItLast`, `TestATerminalMigrateCantSwitchBackIsAWarning`; `TestATerminalThatCantSwitchIsAWarning` for an older build's terminals)
    - `wisp migrate` from inside the only session there is says `wisp: couldn't switch away from <task> to move it (no other tmux session to switch to); run wisp migrate from outside it`, with no run started, in place of tmux's own error inside those brackets. (`TestMigrateFromInsideTheOnlySessionIsRefused`)
    - A migrate cut short by a crash is finished by the next wispd as it starts, `wispd: resuming <id> (migrate of <task>)` in its log, not by the next `wisp migrate`; so is the undo of one cut short while it was undone, and `wisp migrate --yes` then says no `finishing the undo … first` for it, unless it follows that undo still under way. `wisp migrate --yes` follows each undo under way in wispd rather than wait for it in one request: a signal during one stops the migrate, `wisp: stopped; run wisp migrate again to move the rest`, and the undo goes on. (`TestMigrateFinishesAMoveInterruptedAfterTheRename`, `TestMigrateRebuildsASessionItStoppedBeforeTheInterruption`, `TestMigrateFinishesATaskWhoseRecordsMovedBeforeTheInterruption`, `TestMigrateFinishesAnUndoUnderWayFirst`)
    - `wisp migrate` without `--yes` notes a task whose migrate run is being undone: `(once the undo of its migrate run <id> finishes)` (ledger 305). (`TestMigrateFinishesAnUndoUnderWayFirst`)
    - A move that fails no longer leaves an empty task folder behind (ledger 231). (`TestAFailedMoveLeavesNoEmptyTaskFolder`)
    - A check that fails before a run cut short whose stop failed partway undoes that run, as for one whose stop stopped the session (ledger 259). (`TestUndoableCountsAFailedStop`)
    - A session of the task's name with no tag is tagged by the run's stop, as its first check, so a run wispd resumes on its own meets it too; an agent mid-turn or waiting there is a conflict, the same message and exit code. (`TestAnUntaggedSessionOfTheTasksNameIsTaggedAndStopped`, `TestResumingAMigrateRunChecksForAgentsFirst`, `TestAMigrateRunsStopChecksForAgentsItself`)
    - `wisp resume` (and `resume --all`) that meets an interrupted run holding the task has wispd finish it (since 7b.35, as the resume's own start, POST `/v1/tasks/resume`; before, POST `/v1/runs/{id}/meet`) and follows it, saying `wisp: finishing the <workflow> of <task> that was cut short (run <id>)` as before, in place of a `wisp _run` child; a migrate run included, so `<task> is being moved by migrate run <id>, which wispd finishes: wisp workflow show <id>` is gone (F14, 7b.31). Once it ends, the resume goes on when it completed, or when its undo ended it, cancelled or failed (`wisp: the <workflow> of <task> is undone; going on`); one that parks again, or fails going forward, is the resume's error, its own reason and exit code, as before. (`TestResumeHasWispdFinishARunCutShortHoldingItsTask`, `TestAMetHolderIsFollowedThenTheTaskResumed`, `TestAMetUndoGoesOnOnceUndone`, `TestAMetHolderThatDoesntFinishIsTheError`, `TestAResumeFinishesTheRunCutShortHoldingItsTask`)
    - An agent's `wisp resume` that meets an interrupted run another caller started no longer says `<task> has an unfinished <workflow> started by <caller>; ask the user`: wispd finishes it as its stored caller, as a start that meets it does (7b.24), when the agent may resume that task (`task/resume`). (`TestAResumeFinishesTheHolderAsItsStoredCaller`)
    - A run `wisp resume` finishes runs with its stored environment, and takes its secret-named variables from the resuming shell only when the resumer is the run's own caller (the user of the user's run, an agent of a run an agent of its task started), as `wisp workflow resume` does. Another caller's run, which the `_run` child ran with the resumer's secrets, now runs without them; so does the user's resume of an agent's run. (`TestAnAgentsResumeFillsSecretsOnlyForItsOwnRun`, `TestTheUsersResumeOfAnAgentsRunHasNoSecrets`, `TestResumeHasWispdFinishARunCutShortHoldingItsTask`)
    - A signal while `wisp resume` follows a run it met only stops it following, a quiet exit 1, and the run goes on in wispd; before, the terminal's Ctrl-C reached the `wisp _run` child and cancelled or parked the run. (`TestASignalStopsFollowingTheHolder`)
    - A run an older build left, interrupted or handed off for its `wisp _run` and so released with no owner, is finished by wispd as it starts, or by the next start or `wisp resume` that meets it. (`TestARunAnOlderBuildLeftIsFinishedByWispdAsItStarts`, `TestAStartThatMeetsAnOlderBuildsRunHasWispdFinishIt`)
    - `wisp workflow resume|cancel|abandon` of a run of a workflow no wisp command has (only a newer build could store one) is wispd's conflict, `wispd doesn't run <workflow> v<n>`, and the run stays as it is; before, the CLI parked it (`this build has no <workflow> v<n>`). (`TestResumeOfARunWispdDoesntRunIsAConflict`)
    - `wisp resume <task>` is a `resume` run in wispd (7b.35, F6), whose point of no return is its first step: a first Ctrl-C says `wisp: past the point of no return; finishing` and the resume finishes; a second stops watching, `stopped watching; the run goes on: wisp workflow show <id>`; a hang-up stops watching quietly, and the run goes on in wispd. Before, a signal killed the command wherever it was. Every resume now leaves a run in `wisp workflow list`, a resume of a running task included. (`TestACtrlCDuringAResumeFinishesIt`)
    - Ruled (M10): `wisp resume --all` restores each task in a `resume` run of its own, most recently active first, as `wisp migrate` moves its tasks. Any stop ends it as stopped, during the last task too: a Ctrl-C finishes the task in hand; a second Ctrl-C, a hang-up or a shutdown stops watching it, and its run goes on in wispd (a second Ctrl-C says `wisp: stopped watching; the run goes on: wisp workflow show <id>`, and the task isn't listed as skipped). It then prints the summary of what it restored (`wisp: <n> sessions, <n> agents resumed`), then `wisp: stopped; run wisp resume --all again to restore the rest`, exits 1, and attaches to nothing; the next `wisp resume --all` restores the rest. Before, a signal killed it partway. Each task's agents start once its session is built, four at a time within the task, not all tasks' agents together once every session was built. (`TestCtrlCDuringResumeAllStopsAfterTheCurrentTask`, `TestAStoppedRestoreSaysWhatItRestored`, `TestAnyStopDuringTheLastTaskEndsTheRestoreStopped`, `TestASecondCtrlCIsNotASkippedTask`)
    - A resume takes its task's lock, as every task command does: an archive, remove, rename or migrate of the task while a resume runs is refused, `<task> is busy: resume run <id> (pid <n>)`. Before, a resume could bring a task back in the middle of an archive. (`TestResumeAndArchiveOfOneTaskDontInterleave`)
    - Ruled (I2 item 5, a consequence of F6: one run per task): `wisp resume --all` decides which of two restored panes resumes a conversation both had task by task: a pane of a task restored earlier, live by then, keeps it, and a later task's pane starts fresh, `another pane has its conversation`. Before, the one used last across all the tasks restored kept it, so a shared conversation may now resume in a different pane. Within one task the rule is as before. (`TestResumeAllGivesASharedConversationToTheTaskRestoredFirst`, `TestLoadRecordsResumesAConversationInThePaneUsedLast`)
    - A task `wisp resume --all` planned that is archived, or whose session runs, by the time its turn comes is passed over quietly; before, it was rebuilt anyway. (`TestPrepareOfATaskToRestoreArchivedSinceRunsNothing`, `TestPrepareOfATaskToRestoreWhoseSessionRunsByItsTurnRunsNothing`)
    - wispd watches each agent a resume, add, remove or migrate resumed, in place of a detached `wisp _watch-agent`; one whose resume fails is marked failed and started fresh as before. A watch ends when wispd stops: an agent whose resume fails across a wispd restart in the 30 s after it was typed is no longer started fresh then; its next restore starts it fresh. `_watch-agent` is gone: `wisp _watch-agent` is an unknown command, exit 1, and `exits.golden` loses `_watch-agent bad args`; a `_watch-agent` an older build left running fails as it finishes. (`TestAResumedAgentIsWatchedByWispd`, `TestAFailedResumeIsMarkedAndStartsFresh`)
    - A Ctrl-C on a run past its pivot that no process runs, as one wispd released, says `wisp: past the point of no return; finishing`, even when a second Ctrl-C follows at once; before, it said nothing (F19). (`TestCtrlCOnAReleasedRunPastItsPivotSaysSo`)
    - A run wispd's runner leaves interrupted, as after a write that failed, ends its command with `<err>; the run is interrupted: wisp workflow resume <id> finishes it`, not the bare error (F19). (`TestTheEndOfAStrandedRunSaysItIsInterrupted`, `TestTheEndOfARunLeftInterruptedIsTheCommandsError`)
    - `_notify` and `_run` are gone; `exits.golden` loses `usage _run`, `refused: _run` and `usage: _run's id`, and the policy loses `workflow/run`. `wisp _run` is an unknown command, exit 1. `runs.log` is never written.
    - `wisp explain` shows 7 days of history, not 90.
    - `wisp doctor` is new.
    - The setup window runs `wisp _setup <id> <task>/<repo>` in place of `wisp setup --run …` (Decision 36).
    - A `!` command is yours (Decision 37).
    - Ruled (7b.40, changes 1-8, and the fix round 1 ruling, C1/I1/I2/I3): a `wisp` command you type with `!` in Claude, which runs under Claude as the agent's own do, is yours, in the agent's pane and task, only when all five hold. (a) Its live parent chain is `wisp` ← a shell run with `-c` (`sh`, `bash`, `zsh`, `dash`, `ksh`, `mksh`) ← the agent's own `claude`, directly, with no other harness between that `claude` and the agent's pane, and the shell started after the agent's latest call began or ended, to the second. (b) Wispd has heard a tool call of the agent since its Claude last started or resumed a conversation, and no call of any tool is in flight unapproved. (c) No background mark: none of its calls ran in the background (`run_in_background`, a `Monitor`, or a call moved there with Ctrl+B). (d) Nothing unapplied: the spool holds no envelope and no router request is being handled. (e) Every call in flight was approved by a `PermissionRequest` that matched it alone. The rule runs on the token path too: a `!` shell holds `WISP_AGENT`. Before, it was always the agent's. It stays the agent's in F16's four cases: before the conversation's first tool call; in a Claude not started in a task folder (no router); while an unapproved call runs beside it; and in a session older than the install until its first tool call after it. It is also the agent's: from a job a call left behind (`nohup … &`), a shell an MCP server, a `Monitor` or a nested `claude` started, or any shell older than the agent's latest call; within the second the agent's last call began or ended; while wispd has hooks to apply; and in any Claude that runs in `bypassPermissions` or auto mode, whose calls never prompt (Decision 41). (`TestABangCommandIsTheUsers`, `TestAToolCallIsTheAgents`, `TestAnApprovedToolCallIsTheUsers`, `TestAnUnapprovedParallelCallKeepsTheAgent`, `TestAConversationWispdNeverHeardIsTheAgents`, `TestABangCommandWithTheTokenIsTheUsers`, `TestAFailedCallEnds`, `TestAJobLeftBehindWithTheTokenIsTheAgents`, `TestAJobLeftBehindIsTheAgents`, `TestOnlyAShellOfTheAgentsOwnClaudeIsYours`, `TestAShellThatOutlivedItsCallIsTheAgents`, `TestAShellThatStartedBeforeTheLastCallIsTheAgents`, `TestACallOfAnyToolKeepsTheAgent`, `TestACallMovedToTheBackgroundKeepsTheAgent`, `TestAMonitorKeepsTheAgent`, `TestUnappliedHooksKeepTheAgent`, `TestOnePromptApprovesOnlyItsOwnCall`, `TestAPromptForACallNotHeardApprovesNone`)
    - Ruled (7b.40): the commands the CLI refuses an agent itself, before asking wispd (`install-hooks`, `daemon install`, `db restore`, `import`, `migrate`, `jump`, the picker, `workflow abandon`, and `resume`'s attach), still treat a `!` command as the agent's: they decide in-process, with no calls in flight to read. Only what wispd decides follows the rule.
    - Ruled (7b.40, the owner's background ruling, made stricter; fix round 1): a background job keeps the agent's commands, and your `!` ones, the agent's until Claude quits. A call marks it when its input asks for the background (`run_in_background`), when it is a `Monitor`, or when its `PostToolUse` result names a background task (Ctrl+B; Decision 41 says what wispd reads). Its `PostToolUse`, the turn's `Stop`, `/clear` and `/resume` keep the mark, since the job runs on in the same Claude; a background `PostToolUse` sets it even when its `PreToolUse` went unheard. (`TestABackgroundCallKeepsTheConversationTheAgents`, `TestACallMovedToTheBackgroundKeepsTheAgent`, `TestAMonitorKeepsTheAgent`)
    - Ruled (7b.40): a Claude that starts, or resumes a conversation (`SessionStart` other than `/clear`'s and compaction's), forgets the calls heard before: a `!` command is the agent's until its first tool call, and a call still in flight from before keeps the agent's until Claude quits. Why: a Claude resumed in a repo's folder loads no router, and an ended agent reopened there would otherwise count as heard. (`TestARestartForgetsWhatWasSeen`)
    - Ruled (7b.40; M6): a call whose end wispd misses stays in flight, keeping a `!` command the agent's, until the turn's `Stop`, or for 30 minutes (the time Claude gives the router's `PreToolUse`) plus its timeout, ten minutes when it gives none. A `BASH_DEFAULT_TIMEOUT_MS` you set above ten minutes isn't read: a call with no timeout of its own stops counting 40 minutes after it began, while it may still run. An interrupted call (Esc) ends at its `PostToolUseFailure`, which `wisp hook` posts. (`TestACallInFlightPastItsTimeoutEnds`, `TestACallWithNoTimeoutHasBashsLongest`, `TestStopEndsACallWhoseEndWasMissed`, `TestAFailedCallEnds`, `TestAnInterruptedCallsFailureIsPosted`)
    - Ruled (7b.40, fix round 1 I2; M5): a permission prompt approves only the call in flight whose agent, subagent and fingerprint (its tool and input, hashed) match exactly one unapproved call; two calls with the same command, or none, approve nothing. "Approved" means a `PermissionRequest` fired for the call, not that you said yes: a call you denied, one a `PermissionRequest` hook of yours allowed or denied, and one Claude denied counts too. A subagent's call stays in flight past its turn's `Stop`, as a background subagent runs on. (`TestAPromptApprovesOnlyTheCallItMatches`, `TestOnePromptApprovesOnlyItsOwnCall`, `TestAPromptForACallNotHeardApprovesNone`, `TestStopEndsTheTurnsCallsButASubagents`)
    - Ruled (7b.40, F16; fix round 1): a `PreToolUse` or `PostToolUse` wispd misses, of any tool, is spooled by the router, with what names the call, its fingerprint, its timeout and whether it runs in the background, never its input, and wispd applies it before it serves; a `PreToolUse` a repo may be about still asks you, and the ask is no approval. `hook.log` says `PreToolUse: wispd didn't answer (<why>); asked you and spooled the call`. (`TestAPreToolUseWispdMissedIsSpooled`, `TestPostToolUseIsSpooledWhenWispdMissesIt`, `TestSpooledPreToolUseIsAppliedBeforeWispdServes`)
    - Ruled (7b.40; fix round 1 extends it to every tool): a `PreToolUse` or `PostToolUse` that wispd can't record (its database fails, or tmux can't read the router's pane) is answered with wispd's error (500), so the router asks you (PreToolUse), or lets the call through with no repo hook (PostToolUse), and reports its failure as `router_error`, where before wispd answered with the repos' hooks and rules. Fix round 2 (N1): the router reads a 500 from wispd as its own failure, not a miss, so it spools nothing and kicks nothing; and a `PreToolUse` wispd can't tie to an agent (its pane can't be read, a spooled one names no pane or one whose tag changed, or a `PreToolUse` `router_error` names no agent) marks every open agent unsure until its `Stop`. A call whose naming fields wispd can't read as Claude sends them (a `tool_use_id` that isn't a string, or a `PreToolUse` with none) is refused (400): the router asks you, or lets a PostToolUse through with no repo hook. (`TestTheRouterHearsEveryToolsCallOfItsOwnServer`, `TestACallFromAPaneWispdCantReadFails`, `TestARouterCallWispdCantRecordFails`, `TestACallWispdFailedAsksAndIsReported`, `TestARouterCallFromAPaneWispdCantReadMarksEveryAgentUnsure`, `TestASpooledPreToolUseWispdCantTieToAnAgentMarksEveryAgentUnsure`, `TestARouterFailureWithNoAgentMarksEveryAgentUnsure`, `TestPostRouterSendsTheCallAndTellsAMissFromARefusal`)
    - Unruled (7b.40 fix round 1): the router sends wispd every tool's `PreToolUse` and `PostToolUse` (wispd's calls in flight need them all, rule (b)), with, for a call no repo can be about, only what names it and its timeout; wispd answers it no repo, so nothing runs and nothing is said. With wispd down, such a `PreToolUse` goes through as before, is spooled, and kicks launchd; `hook.log` says `PreToolUse: wispd didn't answer (<why>); spooled the call`. When it can't be spooled either (no state folder, a full disk), the router asks you, `wisp couldn't reach wispd; asking you`, where before such a call never asked, and reports it as `router_error` (fix round 2). (`TestTheRouterSendsWispdEveryToolsCall`, `TestACallNoRepoCanBeAboutIsSpooledWhenWispdMissesIt`, `TestTheRouterSendsACallMovedToTheBackground`)
    - Unruled (7b.40 fix round 1): wispd, as it starts, can't know the calls it missed while it was down, so each open agent is unsure until its turn's `Stop`: a `!` command is the agent's until then. A router failure on a `PreToolUse` (posted as `router_error`) makes the agent unsure the same way. (`TestSpooledPreToolUseIsAppliedBeforeWispdServes`, `TestARouterFailureKeepsTheAgentUntilItsStop`, `TestAnUnsureAgentIsTheAgentsUntilItsTurnEnds`)
    - Unruled (7b.40 fix round 1, M4): a main session started with `--agent`, whose hooks carry an `agent_type` but no `agent_id`, is a Claude like any other: its `SessionStart` starts or resumes its agent and forgets the calls heard before, and its `SessionEnd` (other than `/clear`'s and `/resume`'s) ends the agent. Before, both were skipped, as for a subagent. (`TestAMainSessionStartedWithAnAgentIsAClaudeLikeAny`)
    - Unruled (7b.40 fix round 1, M3): the events chore also deletes every tool call of an agent that ended, whenever it ended, and keeps each open agent's latest ended call, which dates its calls for rule (a). (`TestTheEventsChoreForgetsToolCallsADayAfterTheyEnd`, `TestForgetCallsKeepsEachAgentsLatestEnd`)
    - Ruled (7b.36, changes 1-7): `wisp setup --run` is gone. `wisp setup --run …` is the usage error `usage: wisp setup [<task>[/<repo>]]`; `wisp _setup` takes `<setup run> <task>/<repo>` and is otherwise `usage: wisp _setup <setup run> <task>/<repo>`. `exits.golden`'s `usage: another worktree's setup run` runs `wisp _setup $SETUP_RUN P/frontend`, and prints the same line. (`TestSetupRejectsArgumentsWithAUsageError`, `TestExitsMatchTheGoldenFile`)
    - Ruled (7b.36, changes 1-7): a setup window needs wispd. One whose wispd can't start says `wisp: <why>`, waits for `q close`, and exits 1 with nothing more; before, the window ran with no wispd. (`setupInWindow`)
    - Ruled (7b.36, changes 1-7): a failed setup's needs-you and its note come from wispd's `status/setup` consumer of `setup.failed`, a moment after wispd records the end, not in the window's own write; the icon redraws after it. A window closed (`q`) before the consumer runs stays clear. (`TestAFailedSetupRaisesSetupFailedAndNeedsYou`, `TestASetupFailureDoesntParkTheAdd`)
    - Ruled (7b.36, changes 1-7): an end the setup's process can't post, with wispd down, is tried for 10 s, then spooled, saying nothing; wispd records it as it drains the spool, when it starts and every 2 s while it runs (so a wispd that was only slow records it within seconds), as of when it was spooled, by the user, and the needs-you of a failed run comes then. A failed window still offers `r retry · q close`; `r` with wispd down says why and waits for `q close`. (`TestSetupFinishedSpoolsWhenWispdIsDown`)
    - Ruled (7b.36, changes 1-7): a retry or a close that wispd refuses, or can't be reached for, is said: `wisp: <err>`, then the window waits for `q close`; before, a failed retry ended the window with the error and a close wrote the status itself. An end wispd refuses is `wisp: recording the setup run's end: <err>`.
    - Ruled (7b.36, changes 1-7): `setup_finished`'s `seconds` counts from when wispd began the run (for a window, before it opened), not from when its commands started; its time is wispd's when the end arrives.
    - Ruled (7b.36, changes 1-7): a failure to prune a worktree's old setup runs is a line in wispd's log, `pruning old setup runs: <err>`, not `wisp: warning: pruning old setup runs: <err>` in the window or terminal.
    - Ruled (7b.36 change 8): an agent's `wisp add` of a repo to a task whose session stopped after its windows step opens no setup window (which would start a session of that one window), and tells the agent `wisp: added <task>/<repo>, but its session stopped meanwhile; the user's wisp resume <task> brings the task back`, as when the windows step finds it stopped. The run the add began reads as died, so setup reruns on the next resume, or `wisp setup`; before, the add's setup_window step failed with tmux's error and left the same run (ledger 149). (`TestAnAgentsAddOpensNoSetupWindowOnceItsSessionIsGone`, `TestACompletedAddTellsItsAgentFromTheRun`)
    - Ruled (7b.36 change 9): a repo hook (the router's) whose input couldn't all be written to it, for a reason other than its exiting without reading it (EPIPE), has `writing the hook's input: <err>` added to its stderr, and never loses its own answer (fail closed): an exit 2 still blocks, and a deny it printed still denies. Only a hook that exited 0 and printed nothing fails, with code 1: a non-blocking error to Claude, or a block with `onFailure: "block"`. Before, the write's error was dropped. (`TestTheStdinWriterReportsAllButEPIPE`, `TestAnUnwrittenInputKeepsTheHooksOwnAnswer`)
    - Unruled (7b.36 fix round 1): `wisp setup --wait` waits on across a wispd restart, as it did when it read the store: while wispd misses it says once `wisp: <why>` and `wisp: trying again until wispd answers`, and reads again every second; a wisp replaced by an upgrade runs the new build in its place. Only a refusal, as for a worktree that's gone, ends it. Before this round it exited 1 at the first miss, and the wait window's command never ran. It reads only the worktree's setup (`GET /v1/setup?ref=`), not every task. (`TestSetupWaitGoesOnAcrossAWispdRestart`, `TestSetupWaitRunsTheNewBuildOnceReplaced`, `TestSetupStateReadsOneWorktreesSetup`)
    - Unruled (7b.36 fix round 1): a setup window whose start wispd refuses (or misses) says `wisp: <why>` and waits for `q close`, then exits as the refusal does, so its message stays readable; outside a terminal, as in `exits.golden`, it prints the same as before. (`TestARefusedStartKeepsTheSetupWindowOpen`)
    - Unruled (7b.36 fix round 1): the setup window's `_setup` refuses a pane outside its run's task's session: `wisp: pane <pane> isn't in <task>'s session, setup run <display id>'s`, exit 1. (`TestAnAgentCantAimItsSetupRunAtAnotherTasksPane`)
    - Unruled (7b.36 fix round 1): a setup run that's gone (its worktree was removed) is a conflict, `setup run <display id>: sql: no rows in result set`: its window says `wisp: recording the setup run's end: …` at once, rather than try for 10 s and spool an end wispd drops. A retry of a run that hasn't ended, or that was retried already, is the conflict `setup run <id> hasn't ended` or `setup run <id> isn't <task>/<repo>'s latest: it was retried already`; a `wisp setup` in your terminal whose session started meanwhile is `<task>/<repo>'s session <session> started meanwhile; wisp setup <task>/<repo> again reruns it in its setup window`, and begins no run. (`TestAGoneSetupRunIsAConflict`, `TestARetryNeedsTheLatestFinishedRun`, `TestSetupHereOnceTheSessionRunsIsAConflict`)
    - Unruled (7b.36 fix round 1): `wisp setup` of a task with no worktrees still says the config's warnings. (`TestSetupSaysTheConfigsWarningsWithNoWorktrees`)
    - Ruled (7b.37, F18): a signal while `wisp prune --yes` runs an answer goes to that answer's run, as `wisp archive`'s or `wisp remove`'s would (Decision 29), and prune ends once the run is done with, asking about nothing more. A Ctrl-C asks wispd to cancel the run; prune waits for it to end, says nothing of it, and exits 1. A second Ctrl-C stops watching, `wisp: stopped watching; the run goes on: wisp workflow show <id>` on stderr, exit 1. A hang-up or a shutdown stops watching quietly, exit 1, and the run goes on in wispd. Before, the signal killed prune at once (exit by signal), and its child `wisp archive` or `wisp remove` met the signal on its own. A signal while prune lists or asks still kills it, as before. (`TestASignalDuringAnAnswerEndsPruneAfterThatRun`)
    - Ruled (7b.37): `wisp prune` no longer takes the daily backup (`backups/wisp-<date>.db`) or imports the old JSON records, as `openStore` did: `wisp: warning: daily backup failed: …` and `wisp: imported <n> old records …` no longer come from it, as for `wisp list` and `wisp info` since 7b.5.
    - Ruled (7b.37): `wisp prune`'s plan is wispd's (`GET /v1/prune`): a session counts as running when wispd's tmux server runs it, not the terminal's (`$TMUX`), and the plan waits up to `client.StartBudget` for wispd, failing with wispd's timeout past it; before, the command read tmux and git itself, with no limit. On one tmux server the candidates are the same. (`TestPruneListsWhatWispdPlans`)
    - Ruled (7b.38, F27): `wisp snapshot`, which tmux's hooks run, no longer opens the store or captures the sessions itself: it posts `POST /v1/snapshot` within the hook budget and returns, and wispd captures every running session once, 500 ms after the last ask for any session. With wispd down it kicks wispd and drops the ask; the 5 s status chore captures anyway. A snapshot asked for in the 500 ms before wispd stops is captured as it stops. Before, each run captured at once. (`TestASnapshotPendingAsWispdStopsIsTaken`, `TestSnapshotAsksWispd`, `TestASnapshotPostCapturesOnceAfterTheLast`, `TestSnapshotsAreDebouncedPerSession`)
    - Ruled (7b.38): no command takes the daily backup: wispd does, at its start and then hourly, once the day's `backups/wisp-<date>.db` is missing, keeping 7. `wisp: warning: daily backup failed: …` no longer comes from any command; a failure is `backup: <err>` in `wispd.log`, once while it lasts, and each backup taken is `took the daily backup <path>` there. Before, the first command of the day took it. (`TestTheDailyBackupIsTakenOncePerDay`, `TestWispdTakesTheDailyBackupAsItStartsUnlessManual`)
    - Ruled (7b.38, F10): `wisp _purge` runs only as wispd's child, waited on, one at a time, at background priority: at wispd's start, hourly, and when a remove's `purge` activity, an add, or a migrate that moved the old trash asks. Before, add, migrate, remove and `wisp tmux-init` each started one detached, with the caller's environment, which outlived wispd. A purge wispd stops is sent SIGTERM, then killed 2 s on; the next purge finishes it. `_purge` reads config.toml itself and empties the trashes it names; wispd's config in force only decides whether a trash holds anything to start one for. While config.toml doesn't decode, the purge fails (`purge: <command>: <err>` in `wispd.log`) and deletes nothing. A purge still running after an hour is stopped the same way, SIGTERM then SIGKILL 2 s on, and `purge: _purge ran past its limit of 1h0m0s; stopped it: …` is logged; the next purge starts afresh. (`TestTrashIsPurgedAfterARemoveAndHourly`, `TestAPurgePastItsLimitIsStopped`, `TestAnAddFinishesThePurgeARemoveLeft`, `TestThePurgeStepPokesThePurgeChore`)
    - Ruled (7b.38, F10): `wisp tmux-init` reads no `config.toml` and starts no purge. (`TestTmuxInitStartsNoPurge`)
    - Ruled (7b.38, F13): status history is kept 7 days, not 90, so `wisp explain` shows at most a week; wispd's history chore deletes older rows at its start and hourly, not the 5 s check. The first start after the upgrade deletes the history older than a week. Two panes recorded with one conversation, both idle a week, both read as never used (`status.LastUsed`), and the first wins it. (`TestStatusEventsAreKeptSevenDays`, `TestStatusHistoryIsKeptSevenDays`, `TestTheCheckLeavesTheHistoryToItsChore`)
    - Ruled (7b.38): runs that ended over 30 days ago are deleted at wispd's start and hourly, not as another run ends, so `wisp workflow list --all` can show one up to an hour longer. Each sweep that deletes any is `swept <n> runs that ended over 30 days ago` in `wispd.log`. (`TestEndedRunsAreSweptHourly`, `TestARunsEndLeavesTheSweepToItsChore`)
    - Ruled (7b.38, F12): wispd reads `config.toml` again within 2 s of a change to its modification time or inode: its reads (a worktree's old layout against the tasks folder), its composer and its chores (the purge's trashes) use the new one, and `config: reloaded <path>` and its warnings go to `wispd.log`. A file that no longer decodes keeps the previous one, logs `config: <path>: <err>; wispd keeps the previous config` once, and `wisp doctor` says `config.toml: <err> (wispd's chores keep the previous one; commands fail until it's fixed)`, never `all good`, and exits 1 (Decision 39) until it decodes. Before, wispd kept the config it started with. (`TestAGoodConfigIsPickedUp`, `TestABadConfigKeepsTheOldOne`, `TestDoctorReportsAConfigThatNoLongerDecodes`, `TestDoctorReportsABadConfig`)
    - Ruled (7b.38): at wispd's start and daily, a `wispd.log` past 10 MB is copied to `wispd.log.1`, replacing the one before, and emptied; launchd's open file stays the log. What wispd logs between the copy and the emptying is lost; `rotated <path> to <path>.1` is the new log's first line from wispd. Before, it grew without limit. (`TestTheLogIsRotatedPastTenMegabytes`)
    - Ruled (7b.38, F17): the events chore also deletes the tool calls that ended or timed out over a day before, and its line in `wispd.log` is `pruned <n> agent activity events, <n> hook inbox ids and <n> tool calls`, not `pruned <n> agent activity events and <n> hook inbox ids`. Nothing records a tool call until 7b.40. (`TestTheEventsChoreForgetsToolCallsADayAfterTheyEnd`)
    - Ruled (7b.39, F14): `wisp db restore` with wispd down holds wispd's lock (`wispd.lock`, `client.HoldLock`) while it restores, then releases it. A wispd launchd starts meanwhile waits for the lock for its 2 s, then logs `another wispd holds the lock <path>; leaving it to serve` and exits 0, which launchd's `KeepAlive` doesn't restart: wispd stays down until the next command kicks launchd. When the lock is held already, by a wispd that is starting and doesn't answer yet, one still stopping with the database open, or another restore, the restore refuses, `wisp: wispd's lock <path> is held (a wispd starting or stopping, or another wisp db restore): wait for it to finish and run wisp db restore again; if wispd keeps starting, wisp daemon uninstall first`, exit 1, and leaves the database as it was; before, it restored under that wispd. With wispd answering or launchd having it loaded it refuses as before. (`TestDBRestoreWithWispdDownHoldsItsLock`)
    - Ruled (7b.39, F25): the old JSON records are imported by wispd as it starts, once `config.toml` is read, not by the first command that opened the store. `wisp: imported <n> old records into <db> (<n> whose worktree is missing); the JSON records are kept in <dir>`, `wisp: adopted <n> worktrees with no record, as archived (…)` and `wisp: warning: adopting worktrees: <err>` no longer come from a command on stderr: the same lines, without `wisp: `, go to `wispd.log`. A failed import no longer fails every command with `importing old records from <dir>: <err>`: wispd logs it, serves, and tries again at its next start (`TestRunServesWhenTheOldRecordsDontImport`). The folder is the one wispd's environment names (`WISP_STATE_DIR`, else `~/.config/wisp/workspaces`), not the command's. So `wisp import --dry-run` finds no records to preview once wispd has started (`wisp: no JSON records in <dir>; nothing to import`). (`TestRunImportsTheOldRecordsBeforeItServes`, `TestTheOldRecordsAreImportedAsWispdStarts`)
    - Ruled (7b.39): `wisp import` asks wispd (`POST /v1/import`), which imports from its folder of old records (above), checks `database/import` (only you), and reads `config.toml` for the adoption; it opens no store. Its lines are the same, said once wispd answers, within `client.StartBudget` (35 s), as wisp prune's plan waits, and a slower import fails with wispd's timeout while wispd finishes it; before, it had no limit. The adoption's git reads run in wispd. `wisp help`'s line is `import     Import the old JSON records (wispd does this once, as it starts)`, one line where it was two (`exits.golden`'s `no arguments`, `help` and `unknown command`). (`TestImportPreviewsThenImportsTheOldRecords`; `exits.golden`'s `refused: import` and `usage import` unchanged)
    - Ruled (7b.39): `wisp explain` reads through wispd (`GET /v1/explain/{ref}`), and opens no store. It prints the same lines; it waits up to 5 s for wispd's answer and fails with wispd's timeout past it, where before it read with no limit. For a task, `config.toml` is read by wispd for the request, and its warnings are said first, as before. wispd checks the whole database first (`quick_check`), as opening the store did, so a damaged one gives the recovery steps, and a read that fails is wispd's error, not `no panes recorded`. (`TestExplainReadsThroughWispd`, `TestExplainReadsAPanesStatusAndEvents`, `TestExplainShowsTheDisplayID`, `TestExplainOfADamagedDatabaseGivesTheRecoverySteps`; `exits.golden`'s `not found: explain` unchanged)
    - Ruled (7b.39): `wisp install-hooks` links every task's skills from the tasks wispd reads (`GET /v1/tasks`), within 5 s, and opens no store. A read that fails is `wisp: warning: not linking the tasks' skills: <err>`, as before, with wispd's error. It no longer skips the linking when there was no `wisp.db` before the install: wispd made one, with no tasks, so it links nothing. (`TestInstallHooksLinksTheSkillsOfAnExistingTask`, `TestInstallHooksInstallsWispdBeforeLinkingTaskSkills`)

### Design differences, recorded

41. 
    - `Actor` keeps its name and shape (Decision 11).
    - `event.seq` (Decision 17).
    - `hook_inbox`, owned by `lib/domain-agent/turn`: the design's spool dedupe needs a table, and 7a named it "the inbox".
    - The hook and router clients stay in `command`, and `apps/hooks` stays empty: `apps/hooks` may import only `wire`, `client` and `common/*`, and the kick needs `gateway/launchd` and the router needs `gateway/scripts`.
    - Old event kinds keep their names (Decision 17).
    - Status is set by the applier, not by consuming turn events (Decision 25).
    - `!` commands in `bypassPermissions` and auto mode (7b.40 fix round 1 ruling): those modes never send a `PermissionRequest`, so every call stays unapproved while in flight and a `!` command during one is the agent's; one typed when none is in flight still is yours. A router ask that may not prompt in those modes is covered by rule (d): the call was spooled, and nothing lifts until wispd applied it.
    - Skill-injected commands (the ruling): a `!` command a skill runs as it loads (`` !`cmd` `` in a `SKILL.md`) runs under Claude as yours do, and may count as yours. Skills are ones you installed; wispd doesn't tell them apart. So may a command Claude itself runs from your settings, outside a tool call: a hook's command or the status line's, which also run as a shell of Claude's own (not ruled; listed for the owner).
    - Forged posts (the ruling, a documented limit): the agent can post wispd the hooks it reads, as `wisp hook` does, and make itself look idle. The easiest is a `Stop`: `wisp hook claude Stop` from the agent's own shell ends its turn's calls. Rule (a) still holds: only a shell of the agent's own `claude`, started after its latest call, lifts.
    - Ctrl+B (fix round 1, C1): Claude Code documents no field that says a Bash call went to the background (the `tool_response` it documents has `stdout`, `stderr`, `interrupted` and `isImage`). wispd reads a `PostToolUse` as background when any key of its `tool_response` names `background` (as `backgroundTaskId` does) with a value set (`claude.Background`), and doesn't rely on it: rule (a)'s start time makes a shell older than the agent's latest call the agent's, whatever the payload says.
    - The wall clock (the N3 ruling, a documented assumption): rule (a) compares a shell's start, the kernel's fork time, with the time wispd or the hook recorded the agent's latest call beginning or ending. It assumes the clock doesn't step backwards between them. A step back larger than a call's length, between the fork of its shell and the recording of its end, could let that call's surviving shell pass as yours.
    - Forward-only (Decision 17) means, for `resume`, that its pivot is its first step (`settings`): one task's resume finishes once begun, a Ctrl-C included, and running it again picks up where it stopped (each step's probe, or its output). The exception is the agents of a rebuild cut short: resumed, the run starts none, since `rebuild`'s probe finds the session tagged and the step is done with no output, or the rerun finds the session running, which plans none; the session runs without its agents, as when the old command was killed while it built it, and the next `wisp resume --all` after tmux dies restores them (M1: the text now says what the code does). `restore` has no workflow: `wisp resume --all` is the CLI's loop of per-task `resume` runs over wispd's plan (`GET /v1/restore`), so for it forward-only means it stops after the task in hand (F6, 7b.35).
    - A resume that meets an interrupted holder finishes it in its own start (`startTask`'s `plan.Meet`, once the start is in time, `api.meet`): `task/resume` on the run's task, a parked run its `ParkedError`, a live one busy, and the caller's secret-named variables only when it is the run's own (`ownRun`); stricter than `wisp workflow resume`, which checks only the run's own rule (F7). POST `/v1/runs/{id}/meet` and `wire.RunMeet` are gone, as nothing called them (M4). `command.meetHolder` and `meetTaskHolder` are gone.
    - A setup that a resume of a running session can't open again is the resume's error, exit 1, as before (I2 item 4, reverted): the step is no longer best effort, and its error is its output's, which the run's result gives (`Result.Error`), so the run completes holding no lock. (`TestASetupThatFailsIsTheResumesError`, `TestAResumeWhoseSetupCantRunAgainFails`)
    - The `agents` step types each line only into a pane whose `@ws_pane` is still the one the rebuild tagged; another is that start's problem (M9). (`TestAnAgentsLineGoesOnlyToItsOwnPane`)
    - A completed run's result is the workflow's (`run.Workflow.Result`), read from its activities' outputs, and served on `GET /v1/runs/{id}` (`wire.Run.Result`); only resume has one.
    - `wisp setup` runs no workflow (F26): in a running session wispd begins each worktree's run and opens its setup window, and the window does the work, posting its moments (`started`, `finished`, `retry`, `closed`) as design call 4 has add's setup do; with no session the client runs it in your terminal, holding the worktree's lock (7b.36).
    - `wisp prune` stays a CLI loop of archive and remove runs, not the spec's forward-only `prune` workflow: each answer is a run of its own (F26, 7b.37).

### Shipping

42. **Rollback is installing the previous build** (the brief's call). A PR with a migration (7b-2: 21, 7b-3: 22, 7b-5: 23) also needs `wisp db restore` of `wisp-before-<N>.db` before the old wispd starts, since an older build refuses a newer schema. Each PR body says which. Why: there are no down-migrations, and the automatic backup is already how stage 6 rolled back. The cost if wrong: what was written between the install and the restore is lost (statuses, events, runs), which each PR body says.
43. **The controller asks the owner before installing 7b-1** (the brief's call): it loads wispd under launchd for the first time, and from then on every command needs it. Each later PR installs as stage 6's did. The cost if wrong: none to the code; a day's wait at worst.

## Global Constraints

- **No user-visible change except Decision 40's.** Everything else prints the same, byte for byte, with the same exit code.
  - `exits.golden` changes only in Task 7b.13 (`usage: title as the user`), Task 7b.31 (the three `_run` cases go) Task 7b.35 (`_watch-agent bad args` goes, as `_watch-agent` does, F21) and Task 7b.36 (`usage: another worktree's setup run` runs `wisp _setup` with a qid). Each of those commits changes only those cases, and its message names them.
  - `reads.golden` doesn't change in 7b.
- **Tests never touch the owner's state, launchd, the default tmux server or real Claude.**
  - Every test that resolves a default path sets `HOME` and `XDG_STATE_HOME` to its own folder first. `TestMain` points `WISP_TMUX_SOCKET` at an empty folder, as now.
  - wispd in tests is a process the test starts (`startDaemon`, `testDaemon`) or `wispd.Run` in-process with `clienttest.Paths`. launchd is only ever `launchdtest.Fake`.
  - Claude is only ever recorded hook payloads and transcripts in `testdata`.
  - Binaries are built into test folders or the scratchpad, never into `~/.local/bin`.
- **Signal only your own children, by pid** (`cmd.Process.Signal`). Never `pkill`, `killall` or `kill` by pattern. `waitForDetached` only waits. A test's wispd is stopped by SIGTERM to the pid it started.
- **Neutral fixture names** (`acme/backend`, `feat-x`, `t@t`). No employer, work email, ticket ids or internal database names, in code, tests, docs or commit messages.
- **Every commit builds**, and these pass at every commit:
  - `go run ./tools/deplint lint`, and `diagram` with no tracked change beyond what a task regenerates;
  - `env -u TMUX -u TMUX_PANE -u CLAUDECODE -u AI_AGENT -u WISP_AGENT go test ./... -count=1`;
  - `GOOS=linux go vet ./...` and `GOOS=linux go vet -tags wisptest ./...`;
  - `mise exec golangci-lint@2.15.0 -- golangci-lint run ./...`, also with `--build-tags wisptest`;
  - `mise exec sqlc@1.31.1 -- sqlc diff`.

  CI runs the suite on Linux too, where there is no `launchctl`: nothing in a test may need one beyond the fake.
- **Migrations** (21, 22, 23) each take the automatic `backups/wisp-before-<N>.db` copy, in wispd. A test checks the file is there. There are no down-migrations.
- **Rollback** for each PR is installing the previous build. A PR with a migration also needs `wisp db restore ~/.local/state/wisp/backups/wisp-before-<N>.db` (`wisp db restore` takes the backup's path), run before the old build's wispd starts: `wisp daemon uninstall`, install the old build, restore, `wisp install-hooks`. Each PR body says which.
- **deplint.** `apps/wispd` already may import `domain-*`, `gateway/*`, `wire`, `client` and `common/*`. Folder rules change only where a task says. Run `go run ./tools/deplint diagram` and commit the regenerated `DEPENDENCIES.md` and READMEs in the task that changes a rule.
- **sqlc for queries.** After a migration: `go test ./lib/gateway/sqlite -run TestSchemaFileIsCurrent -update`, then `mise exec sqlc@1.31.1 -- sqlc generate`. Never hand-edit generated code.
- **Errors are typed codes from `lib/common/errs`; only `main.go` exits** (`TestOnlyMainExits`). A handler returns an error; `api.write` turns it into `wire.Error`.
- **TDD.** Each task's tests come first and fail. A test that doesn't compile yet counts as failing.
- **Test-only seams** live in `_wisptest.go` files, built only with `-tags wisptest`, as `failpoint_wisptest.go` is. New: `lib/gateway/sqlite/forbid_wisptest.go`, which makes `Open` and `OpenCurrent` fail in a process whose environment has `WISP_FORBID_STORE=1`, so an e2e test can show a command never opened the store.
- **The real machine:** the implementer never reads or writes `~/.local/state/wisp`, `~/.config/wisp`, `~/.claude*`, `~/Library/LaunchAgents` or `~/.local/bin/wisp`, and never runs `launchctl`. The rehearsals use a copy the controller makes (each PR's last task).
- **Installing 7b-1** runs `install-hooks`, which loads wispd under launchd for the first time. The controller asks the owner before that install.
- **Docs:** each touched domain's `README.md` and `doc.go` say what changed, in present tense.

## Files wispd keeps

7a's table, plus:

| File | Written by | Purpose |
|---|---|---|
| `wisp.db`, `-wal`, `-shm` | wispd (migrations, and every write from 7b-5); the CLI until 7b-5 | The store |
| `backups/wisp-before-<N>.db` | wispd, before migrating to N | Rollback, kept for good |
| `backups/wisp-<date>.db` | `openStore` until 7b-5, then wispd's chore | The daily backup, kept 7 days |
| `spool/kicked` | hooks | Its mtime spaces kicks 2 s apart |
| `logs/wispd.log.1` | wispd's log chore (7b-5) | The log before the last rotation |
| `logs/purge.log` | wispd's purge chore (7b-5) | As `_purge` writes it today |

`runs.log` goes in 7b-4. wispd reads `~/.config/wisp/config.toml`, and from 7b-5 watches it.

## Review Focus

1. **wispd down during a hook.** With no daemon, every hook exits 0 within its budget and leaves one file in `spool/new`; the kick is recorded once per 2 s. Once wispd starts, it applies them in id order before it serves, and a second apply of the same envelope changes nothing. `PreToolUse` answers "ask", never "allow". (`TestAHookWithWispdDownSpoolsAndExitsZero`, `TestTheRouterAsksWhenWispdIsDown`, Task 7b.19 and 7b.21; `TestSpooledHooksApplyOnceAtStart`, Task 7b.18)
2. **An upgrade mid-run.** Replacing the binary while `wisp remove` runs: wispd lets the current activity finish, releases the run and exits 75; the new wispd resumes it from the next activity without running teardown twice; the CLI's watch reconnects and ends with the run's end. (`TestAnUpgradeMidRunFinishesInTheNextWispd`, Task 7b.27)
3. **A stale spool replaying an old status.** A spooled `Stop` (done) from before a live `UserPromptSubmit` (working) is applied after it and changes nothing: the newer status stays, and no notification is scheduled. (`TestAnOlderHookNeverOverwritesANewerStatus`, Task 7b.17)
4. **A token leaking into a pane's shell.** After `wisp agent claude -- sh -c 'echo $WISP_AGENT'`, the pane's shell has no `WISP_AGENT`, tmux's environment has none, the plist has none, and no log line holds a secret. A token with a known agent id and the wrong secret makes the caller an agent with no task and an empty scope, never the named agent. (`TestTheTokenStaysOutOfThePanesShell`, `TestAStolenAgentIDWithoutItsSecretHasNoScope`, Tasks 7b.11–7b.12)
5. **Two clients racing one task.** Two `wisp add` of one new name, and `wisp remove` against a running `wisp archive` of the same task, through wispd: one run each at most holds the task's lock, the loser gets `conflict: <task> is busy` or today's name conflict, and nothing is undone that the winner made. (`TestTwoClientsRacingOneTaskThroughWispd`, Task 7b.29)

---

## 7b-1: wispd owns the database and serves reads (PR `arch/7b-1-daemon-reads`)

### Task 7b.1: Wire types for reads; errors keep their codes; the caller's folder

**Files:**
- Create: `lib/wire/task.go`, `lib/wire/run.go`
- Modify: `lib/wire/wire.go` (paths, `HeaderCwd`), `lib/client/client.go` (`WithCwd`; every request sends `Wisp-Cwd`)
- Create: `apps/wispd/internal/api/convert.go`, `command/wireview.go`
- Test: `lib/wire/task_test.go`, `lib/client/client_test.go`, `apps/wispd/internal/api/convert_test.go`, `command/wireview_test.go`

**Interfaces:**
- Produces, in `wire`:
  ```go
  const (
      HeaderCwd   = "Wisp-Cwd"
      PathTasks   = "/v1/tasks"   // GET: Tasks
      PathTask    = "/v1/tasks/"  // GET /v1/tasks/{ref}: TaskInfo; ref is what `wisp info` takes, "" for the caller's own
      PathRuns    = "/v1/runs"    // GET ?all=1: Runs
      PathRun     = "/v1/runs/"   // GET /v1/runs/{id}: Run; id is a qid or display id
      PathRestart = "/v1/restart" // POST: 202, then wispd exits 75
  )
  // Task is view.Item on the wire: the same fields, the same JSON names.
  type Task struct { /* view.Item's 27 fields */ }
  type TaskWindow struct{ /* view.WindowRow */ }
  type TaskRepo struct{ /* view.RepoRow */ }
  type TaskSetup struct{ /* view.SetupRow */ }
  type TaskAgent struct{ /* view.AgentRow */ }
  type TaskRun struct{ /* view.RunRow */ }
  type Tasks struct{ Tasks []Task `json:"tasks"` }
  type TaskInfo struct {
      Task     Task   `json:"task"`
      Worktree string `json:"worktree,omitempty"` // the one worktree's qid, for `wisp info <task>/<repo>`
  }
  type Caller struct{ Kind, Task, TaskID, Pane, AgentID string } // json: kind, task, task_id, pane, agent_id; omitempty but kind
  type Activity struct {
      Seq      int    `json:"seq"`
      Name     string `json:"name"`
      Kind     string `json:"kind"`
      State    string `json:"state"`
      Attempts int    `json:"attempts"`
      Error    string `json:"error,omitempty"`
  }
  // Run is what `wisp workflow list|show` prints. Never its input or environment.
  type Run struct {
      ID, DisplayID, Workflow string; Version int
      TaskID, Task string
      State string // running, undoing, parked, completed, cancelled, failed, or interrupted (wispd decides it)
      Reason, Error, At string
      OwnerPID int
      Caller Caller
      StartedAt, UpdatedAt, EndedAt time.Time
      Activities []Activity
  }
  type Runs struct{ Runs []Run `json:"runs"` }
  ```
- Produces, in `client`: `func WithCwd(cwd string) Option` (default `os.Getwd()`; `""` sends no header).
- Produces, in `api` (wispd): `func TaskOf(it view.Item) wire.Task`, `func RunOf(r run.Run, interrupted bool) wire.Run`.
- Produces, in `command`: `func itemOf(t wire.Task) view.Item` and `func fromWire(err error) error`: a `*wire.Error` whose code is one of `errs.Codes()` becomes `errs.New(code, "%s", message)`; `not_owner`, `api_mismatch` and anything else become `internal` with `wispd: <message>`.

- [ ] **Step 1: Write the failing tests:**
  - `TestWireTaskMatchesViewItem`: fill every field of a `view.Item`, its rows included, by reflection with distinct values; `json.Marshal(TaskOf(it))` equals `json.Marshal(it)`; a field added to `view.Item` without `wire.Task` fails it.
  - `TestItemOfUndoesTaskOf`: `itemOf(TaskOf(it))` is `reflect.DeepEqual` to `it`.
  - `TestRunOfLeavesOutInputAndEnv`: a run whose input and env hold `sentinel-secret`; the JSON of `RunOf` doesn't contain it.
  - `TestRunOfSaysInterrupted`: `RunOf(r, true).State == "interrupted"`. (There is no `runOf` in `command`: `workflow list|show` print from `wire.Run`, R4.)
  - `TestFromWireKeepsTheCode`: a table over `errs.Codes()`: `errs.CodeOf(fromWire(&wire.Error{Code: c, Message: "m"})) == c` and the text is `m`; `api_mismatch` gives `internal`.
  - `TestEveryRequestCarriesTheCwd`: the stub records `Wisp-Cwd`; `WithCwd("")` sends none.
- [ ] **Step 2:** Run `go test ./lib/wire ./lib/client ./apps/wispd/... ./command -run 'Wire|ItemOf|RunOf|FromWire|Cwd' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the full suite, deplint, `GOOS=linux go vet ./...` and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `wire: tasks and runs for reads; errors keep their codes`.

### Task 7b.2: Kick launchd, wait, restart on skew

**Files:**
- Create: `lib/gateway/launchd/kick.go`; modify `lib/gateway/launchd/launchdtest/fake.go` (nothing: `Answer("kickstart", …)` works already; add `Kicked() int`)
- Create: `lib/client/ensure.go`
- Modify: `apps/wispd/wispd.go` (the restart route), `apps/wispd/internal/server/server.go` (`Config.Restart func()`)
- Create: `command/daemon_client.go`
- Test: `lib/gateway/launchd/kick_test.go`, `lib/client/ensure_test.go`, `apps/wispd/wispd_test.go`, `command/daemon_client_test.go`

**Interfaces:**
- Produces, in `launchd`:
  ```go
  var ErrNotInstalled = errors.New("wispd's launch agent isn't loaded")
  // Kickstart runs launchctl kickstart gui/<uid>/<label> and waits for it.
  // Exit 113 is ErrNotInstalled; no launchctl is ErrNoLaunchctl.
  func Kickstart(uid int, label string) error
  // KickDetached starts the same command and doesn't wait.
  func KickDetached(uid int, label string) error
  ```
- Produces, in `client`:
  ```go
  // Ensure returns the version of a wispd that answers with this client's
  // build. With none answering it calls kick once, then asks every 50 ms
  // until wait has passed. One answering with another build is asked to
  // restart (POST /v1/restart), then waited for the same way. kick's error
  // ends it at once. The error Is ErrUnavailable, or is kick's.
  func (c *Client) Ensure(ctx context.Context, kick func() error, wait time.Duration) (wire.Version, error)
  ```
- Produces, in `command`:
  ```go
  // daemon returns a client of a wispd running this build: Ensure with
  // launchd.Kickstart and 2 s; on failure, the error of Decision 1.
  func daemon(ctx context.Context) (*client.Client, error)
  // kickQuietly is the hooks' kick: KickDetached, at most once per 2 s by
  // spool/kicked's mtime; errors are logged to hook.log.
  func kickQuietly(p client.Paths)
  var (
      kickWispd   = func() error { return launchd.Kickstart(os.Getuid(), launchd.Label) } // tests replace
      daemonPaths = client.DefaultPaths
  )
  ```
- wispd: `POST /v1/restart` answers 202 `{}` and makes `Run` return `ErrRestart`, logging `wispd stopped to restart: asked by pid <peer pid>`.

- [ ] **Step 1: Write the failing tests:**
  - launchd, with `launchdtest.Fake`: `TestKickstartRunsLaunchctlKickstart` (the call is `kickstart gui/<uid>/dev.wisp.daemon`); `TestKickstartOfAnUnloadedAgentIsErrNotInstalled` (exit 113); `TestKickDetachedDoesntWait` (the fake's `kickstart` sleeps 1 s; it returns in under 200 ms).
  - client, against `clienttest.Stub` and in-process daemons: `TestEnsureReturnsAtOnceWhenUp` (kick never called); `TestEnsureKicksThenWaits` (kick starts a stub after 300 ms; it returns within 1 s, kick called once); `TestEnsureGivesUpAfterTheWait` (kick does nothing; returns after about `wait`, `Is ErrUnavailable`); `TestEnsureEndsOnKicksError`; `TestEnsureRestartsADaemonOfAnotherBuild` (the stub answers build `old` until it gets `POST /v1/restart`, then `new`).
  - wispd: `TestRestartMakesRunReturnErrRestart`.
  - command: `TestDaemonDownFailsWithTheLogTail`: no daemon, `kickWispd` does nothing, a `wispd.log` of 30 lines; the error is code `internal`, names the log, and holds its last 20 lines; `TestDaemonNotInstalledSaysInstallHooks`; `TestKickQuietlyKicksOncePerTwoSeconds` (three calls in 100 ms: one kick).
- [ ] **Step 2:** Run `go test ./lib/gateway/launchd/... ./lib/client/... ./apps/wispd/... ./command -run 'Kick|Ensure|Restart|DaemonDown|NotInstalled' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement. `git grep -n 'launchctl' -- '*.go' ':!lib/gateway/launchd'` prints only test fixtures and comments.
- [ ] **Step 4:** Run the full suite, deplint, `GOOS=linux go vet ./...` and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `client: kick launchd and wait for wispd; restart one of another build`.

### Task 7b.3: wispd opens the store; clients never migrate; tests bring their own wispd

**Files:**
- Modify: `lib/gateway/sqlite/store.go` (`OpenCurrent`, `Schema`), create `lib/gateway/sqlite/forbid.go` and `forbid_wisptest.go`
- Create: `apps/wispd/internal/compose/compose.go`
- Modify: `apps/wispd/wispd.go` (`Options.DBPath`, `Options.ConfigPath`, `Options.Home`; the store opens before `Listen`; `daemon.st`), `main.go` (nothing: `DefaultOptions` fills the new fields)
- Modify: `command/store.go` (`openStore`: `daemon(ctx)`, then `OpenCurrent`, then today's legacy import and daily backup), `command/status.go` (`quietStore`: `OpenCurrent`; behind → `kickQuietly`, and the caller stops as it does on any open error)
- Modify: `command/sandbox_test.go` (`newSandbox` starts wispd and the fake `launchctl`), `command/daemon_e2e_test.go` (`startDaemon` takes an env), create `command/daemon_helpers_test.go` (`testDaemon`)
- Test: `lib/gateway/sqlite/store_test.go`, `apps/wispd/wispd_test.go`, `command/store_test.go`, `command/daemon_e2e_test.go`

**Interfaces:**
- Produces, in `sqlite`:
  ```go
  // OpenCurrent opens the database at path without migrating: a database
  // behind this build fails with code conflict, "wisp.db is at schema <n>;
  // this wisp needs <m>: wisp daemon status"; one ahead fails as Open does.
  func OpenCurrent(path string) (*Store, error)
  // Schema is the newest migration this build has.
  func Schema() int
  ```
  and, in `lib/gateway/sqlite/openat_wisptest.go`, `func OpenAt(path string, n int) (*Store, error)`: `openAtPath` exported for other packages' tests, built only with `-tags wisptest`. Tests that use it carry that tag.
- Produces, in `compose`:
  ```go
  // Config is each domain's section of config.toml, decoded as the root
  // config package decodes them, warnings to logf.
  type Config struct {
      Task    taskconfig.Section
      Worktree worktreeconfig.Section
      Repo    repoconfig.Section
      Setup   setupconfig.Section
      Session sessionconfig.Section
      Agent   agentconfig.Section
  }
  func LoadConfig(path, home string, logf func(string, ...any)) (Config, error)
  // Open opens the store at path, migrating, and checks it (quick_check).
  func Open(path string, logf func(string, ...any)) (*sqlite.Store, error)
  ```
- `wispd.Run` order: `Paths.Check`, the folder, `Acquire`, **`compose.Open` and `compose.LoadConfig`**, the spool, `Listen`, serve. A store that won't open is `Run`'s error, logged, exit 1, so launchd starts it again after its throttle.
- Test helpers, in `command`:
  ```go
  // startDaemon runs the test-built wisp _daemon with env; it stops it by
  // SIGTERM to its pid in Cleanup, then SIGKILL after 5 s.
  func startDaemon(t *testing.T, env []string) *daemon
  // testDaemon sets HOME, XDG_STATE_HOME and a fake launchctl for this
  // test, starts wispd there, and waits for health.
  func testDaemon(t *testing.T) client.Paths
  ```

- [ ] **Step 1: Write the failing tests:**
  - `TestOpenCurrentRefusesADatabaseBehind`: a store at 19 (`openAtPath(path, 19)`, the package's test helper); `OpenCurrent` fails with code `conflict` and the text above; the file is unchanged (same schema, no `wisp-before-20.db`).
  - `TestOpenCurrentOpensACurrentDatabase`.
  - `TestForbidStoreFailsEveryOpen` (wisptest build): with `WISP_FORBID_STORE=1`, `Open` and `OpenCurrent` fail with `wisp test: this process may not open the store`.
  - `TestRunMigratesBeforeItServes`: a state folder whose `wisp.db` is at 19 (made with `sqlite.OpenAt`, below); after `Ready`, the database is at 20 and `backups/wisp-before-20.db` exists.
  - `TestRunWithADamagedStoreFails`: `Run` returns the damaged-database error and never listens.
  - `TestACommandWaitsForWispdThenOpens`: `testDaemon`; `openStore` succeeds; the fake recorded no kick.
  - `TestACommandWithWispdDownKicksAndFails`: no daemon; `openStore` fails (Decision 1); the fake recorded one `kickstart`.
  - `TestAHookWithADatabaseBehindStopsQuietly`: `wisp hook claude Stop` with a store at 19 and no daemon exits 0, writes nothing, and kicks.
  - `TestSandboxHasItsOwnWispd`: in a sandbox, `client.New(<sandbox socket>).Up` is true, and the sandbox's cleanup leaves no `wisp _daemon` of its own pid running.
- [ ] **Step 2:** Run `go test ./lib/gateway/sqlite ./apps/wispd/... ./command -run 'OpenCurrent|Forbid|RunMigrates|DamagedStore|WaitsForWispd|WispdDown|DatabaseBehind|OwnWispd' -count=1` (and `-tags wisptest` for the forbid test). Expected: FAIL.
- [ ] **Step 3:** Implement. Then run the whole `command` suite: every e2e test now runs against its sandbox's wispd.
- [ ] **Step 4:** Run the full suite (both golden files unchanged), deplint, `GOOS=linux go vet ./...` and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `wispd opens the store and migrates it; commands wait for it and never migrate`.

### Task 7b.4: wispd serves reads

**Files:**
- Create: `apps/wispd/internal/api/api.go`, `apps/wispd/internal/api/reads.go`
- Create: `lib/domain-task/task/target.go` (from `command/target.go`: `resolveTarget`, `taskTarget`, `isOldLayout`, `refuseOldLayout`)
- Modify: `command/target.go` (calls `task.Resolve`), `apps/wispd/wispd.go` (`api.Register` after the store opens)
- Test: `apps/wispd/internal/api/reads_test.go`, `lib/domain-task/task/target_test.go` (moved from `command/target_test.go`)

**Interfaces:**
- Produces, in `task`:
  ```go
  type Target struct {
      Task     *Task
      Members  []*Worktree
      Worktree *Worktree // when the argument named one
  }
  // Resolve resolves a command's argument as lookupTarget does today: a
  // name, <task>/<repo>, or "" for the task whose folder holds cwd, else
  // the task whose session is session.
  func Resolve(q sqlite.Tx, tasksDir, arg, cwd, session string) (Target, error)
  func (t Target) OldLayout(tasksDir string) bool
  ```
- Produces, in `api`:
  ```go
  type Deps struct {
      Store    *sqlite.Store
      Config   func() compose.Config // the config in force (reloads come in 7b-5)
      Composer *view.Composer        // one for wispd's life
      Now      func() time.Time
      Alive    func(run.Owner) (bool, error)
      Session  func(tmuxPane string) string // the pane's session; "" when none
  }
  func Register(s *server.Server, d Deps)
  // write answers err as wire.Error with its errs code: usage and
  // not_found 404/400, refused_for_agent 403, conflict and parked 409,
  // internal 500.
  func write(w http.ResponseWriter, v any, err error)
  ```
- Handlers: `GET /v1/tasks` (`Gather`, `Assemble` at `Now()`, every item: `list` filters as today); `GET /v1/tasks/{ref}` (`task.Resolve` with `Wisp-Cwd` and the session of `Wisp-Tmux-Pane`, then `infoItem`'s check, moved here); `GET /v1/runs` and `?all=1` (`run.List`); `GET /v1/runs/{id}` (`run.Find`).

- [ ] **Step 1: Write the failing tests** (an in-process `wispd.Run` on `clienttest.Paths`, a store seeded with `tasktest` fixtures, a stub tmux session lookup):
  - `TestTasksListsEveryItem`: the same items, in the same order, as `view.Assemble(Gather)` in-process.
  - `TestTaskResolvesByNameAddressAndCwd`: `feat-x`, `feat-x/backend`, and `""` with `Wisp-Cwd` inside `feat-x`'s folder; and `""` from a pane in `feat-x`'s session.
  - `TestTaskNotFoundKeepsItsText`: `no task called nope`, code `not_found`, 404.
  - `TestRunsListsUnfinishedAndAll`, `TestRunByDisplayIDAndQid`, `TestRunNotFound`.
  - `TestARunWithADeadOwnerReadsInterrupted`.
  - `target_test.go`'s cases pass unchanged in their new home.
- [ ] **Step 2:** Run `go test ./apps/wispd/... ./lib/domain-task/... -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement. Change `apps/wispd`'s imports only through `compose` and `api`; `grep -rn '"wisp/config"\|"wisp/command"' apps` prints nothing.
- [ ] **Step 4:** Run the full suite, deplint (`diagram`: `apps/wispd` gains its domain edges), `GOOS=linux go vet ./...` and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `wispd: serve tasks and runs`.

### Task 7b.5: `list`, `info`, `workflow list|show` and the picker read through wispd

**Files:**
- Modify: `command/list.go`, `command/info.go`, `command/workflow.go` (`list`, `show`; `watchRun` polls `GET /v1/runs/{id}` every 250 ms), `command/pick.go` (`newPicker`'s `Load` and `Restart`; no store), `command/complete.go` (task names from `GET /v1/tasks` within `ProbeBudget`, kicking without waiting on a miss)
- Test: `command/reads_e2e_test.go`, `command/pick_test.go`, `command/workflow_test.go`, `command/complete_test.go`

**Interfaces:**
- Produces, in `command`:
  ```go
  // items is every task's Item, read through wispd.
  func items(ctx context.Context) ([]view.Item, error)
  // pickerLoad is the picker's Load: GET /v1/tasks within ProbeBudget; on
  // ErrDown it kicks quietly and returns "wispd isn't answering".
  func pickerLoad(c *client.Client) func() ([]view.Item, error)
  ```
- `RunList`, `RunInfo` and `wisp workflow list|show` open no store. `resume` and `cancel` still do, until 7b-4.

- [ ] **Step 1: Write the failing tests:**
  - `reads.golden` passes unchanged, with every case run under `WISP_FORBID_STORE=1` for the CLI and not for its sandbox's wispd.
  - `TestListJSONIsUnchanged`: `list --json` of the reads fixture, byte for byte against stage 6's output, kept in `testdata/list-json.golden`.
  - `TestWorkflowShowWatchesThroughWispd`: a run paused at a checked activity (`WISP_FAIL_ACTIVITY=…=pause`) shows `running`, then `completed` once the pause file goes, under `WISP_FORBID_STORE=1`.
  - `TestPickerLoadsThroughWispd`: `pickerLoad` against an in-process daemon gives the same items as `view.Assemble`.
  - `TestPickerShowsWispdDownAndKeepsItsRows`: the daemon stops; the next reload says `reload: wispd isn't answering` and keeps the rows; the fake records one kick.
  - `TestPickerRestartsOnAnotherBuild`: `Restart()` is true once `/v1/version` answers another build.
  - `TestCompletionNamesTasksThroughWispd`, and `TestCompletionWithWispdDownOffersCommandsOnly`.
- [ ] **Step 2:** Run `go test ./command ./pick -run 'Reads|ListJSON|WorkflowShow|Picker|Completion' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the full suite (both golden files unchanged), deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `list, info, workflow list and show, the picker and completion read through wispd`.

### Task 7b.6: `wisp install-hooks` installs wispd

**Files:**
- Modify: `command/hooks.go` (`RunInstallHooks` calls `installDaemon` after the skill), `command/daemon.go` (`installDaemon(ctx, stdout, stderr) error`, taken out of `daemonMain`'s `install`)
- Test: `command/hooks_test.go`, `command/daemon_test.go`

**Interfaces:**
- `installDaemon` is today's `install` without the agent refusal (the callers check): it writes the plist, runs `launchd.Install`, waits up to 2 s for `daemonUp`, and prints the build. Its failure fails `install-hooks` with today's daemon message, after the hooks are written.

- [ ] **Step 1: Write the failing tests**, each with `launchdtest.Fake`, its own `HOME` and `XDG_STATE_HOME`, and `daemonUp` stubbed:
  - `TestInstallHooksInstallsTheDaemon`: the plist is written, the fake saw `bootstrap`, and stdout ends `wisp: wispd <build> is running (launchd: dev.wisp.daemon)`.
  - `TestInstallHooksReplacesALoadedDaemon`: `bootout` then `bootstrap`.
  - `TestInstallHooksRemoveLeavesTheDaemon`: `--remove` makes no launchctl call but none.
  - `TestInstallHooksFailsWhenWispdWontAnswer`: exit 1 with the log tail; the hooks are still written.
- [ ] **Step 2:** Run `go test ./command -run 'InstallHooks' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the full suite (`install-hooks fails after trusting` in `exits.golden` unchanged), deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `install-hooks installs or updates wispd's launch agent`.

### Task 7b.7: A first `wisp doctor`

**Files:**
- Create: `command/doctor.go`; modify `main.go` (`case "doctor"`, usage), `command/complete.go`
- Modify: `apps/wispd/internal/api` (`GET /v1/doctor`), `lib/wire/doctor.go`
- Test: `command/doctor_test.go`, `apps/wispd/internal/api/doctor_test.go`, `main_test.go` (`TestUsageMatchesTheCommands`)

**Interfaces:**
- Produces, in `wire`:
  ```go
  const PathDoctor = "/v1/doctor"
  type Doctor struct {
      Version  Version
      Schema   int   `json:"schema"`
      Parked   []Run `json:"parked"`
      Interrupted []Run `json:"interrupted"`
      // 7b-5 adds: Consumers []Consumer, Config *ConfigError
  }
  ```
- `wisp doctor` prints, one section per line group: `wispd <build>, pid <n>, up <d>` (and `wisp is <build>` when they differ); launchd's state from `launchd.Status`; the spool's counts; `parked: <display id> <workflow> <task>: <reason>; wisp workflow show <id>` per run; `interrupted: …` likewise; `all good` when there is nothing to report. It uses `client.Check` within `ProbeBudget`, without kicking: it reports a daemon that is down. Exit 1 when wispd doesn't answer.

- [ ] **Step 1: Write the failing tests:** `TestDoctorReportsAHealthyDaemon` (`all good`, exit 0); `TestDoctorListsParkedRuns`; `TestDoctorReportsADownDaemonWithTheLogTail` (exit 1, no kick recorded); `TestDoctorCountsTheSpool`; usage and completion gain `doctor`.
- [ ] **Step 2:** Run `go test . ./command ./apps/wispd/... -run 'Doctor|Usage|Complete' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `wisp doctor: wispd, launchd, the spool and parked runs`.

### Task 7b.8: Docs and a rehearsal on a copy of the owner's database

**Files:**
- Modify: `README.md` ("Daemon": wispd is required, `install-hooks` installs it, `wisp doctor`; "State": migrations run in wispd), `apps/wispd/doc.go`, `lib/wire/doc.go`, `lib/client/doc.go`, `lib/gateway/sqlite` package comment ("Every wisp process opens the database itself" changes)

- [ ] **Step 1:** Write the docs. `grep -rn 'Hooks don.t use it yet\|installing it is optional' README.md` prints nothing.
- [ ] **Step 2: The controller copies**, never the implementer: `sqlite3 -readonly ~/.local/state/wisp/wisp.db "VACUUM INTO '<scratchpad>/r7b1/state/wisp/wisp.db'"`. The implementer gets only that folder.
- [ ] **Step 3: Rehearse.** Build `origin/main` and this branch into the scratchpad. With `HOME` and `XDG_STATE_HOME` in the scratchpad, `WISP_TMUX_SOCKET` a private `-L` server, and no launchd (start `wisp _daemon` by hand, keep its pid, SIGTERM it at the end), run `wisp list --all`, `wisp list --all --json`, `wisp info <task>` for every task, `wisp workflow list --all` and `wisp doctor`, with the old build in-process and the new through its wispd, `TZ=UTC`. Expected: the `diff` is empty but `doctor`, which is new. Time `wisp list --all` five times each way and report the medians.
- [ ] **Step 4:** Commit: `docs: wispd owns the database and serves reads`. The PR body says:
  - what 7b-1 does, and that wispd is now required;
  - **before installing**, the controller asks the owner: installing runs `install-hooks`, which loads wispd under launchd for the first time;
  - after installing: `wisp install-hooks`, then `wisp doctor`;
  - the rehearsal's diff and timings;
  - there is no migration, so rolling back is installing the previous build (`wisp daemon uninstall` first, if the previous build is from before 7b-1 and you want no daemon).

---

## 7b-2: Caller identity (PR `arch/7b-2-caller`)

### Task 7b.9: Migration 21 (`agent.token_hash`); tokens move to `domain-agent/caller`

**Files:**
- Modify: `lib/gateway/sqlite/schema.go` (`{21, "agent-token-hash", …}`), `schema.sql`, `lib/domain-agent/agent/queries.sql` and its generated `internal/db`
- Move: `apps/wispd/internal/caller/token.go` and its test → `lib/domain-agent/caller/token.go`; `caller/doc.go` loses "stub"
- Modify: `lib/domain-agent/agent` (`SetTokenHash`, `ByTokenHash`)
- Test: `lib/gateway/sqlite/store_test.go`, `lib/domain-agent/caller/token_test.go`, `lib/domain-agent/agent/agent_test.go`

**Interfaces:**
- Migration 21: `ALTER TABLE agent ADD COLUMN token_hash TEXT` and `CREATE UNIQUE INDEX agent_token_hash ON agent(token_hash) WHERE token_hash IS NOT NULL`.
- Produces, in `agent`:
  ```go
  // SetTokenHash stores the hash of the agent's newest secret; the old one stops matching.
  func SetTokenHash(q sqlite.Execer, id ID, hash string) error
  ```
- `caller.Issue(agentID string, rand io.Reader) (token, hash string, err error)` and `caller.TokenClaim` keep 7a's shapes. `TokenClaim.Matches(stored string) bool` stays a constant-time compare.

- [ ] **Step 1: Write the failing tests:** `TestMigration21AddsTokenHash` (a database at 20 migrates; `backups/wisp-before-21.db` exists; existing agents have `NULL`); `TestTwoAgentsCantShareAHash` (the unique index); `TestSetTokenHashReplacesTheOldSecret`; 7a's token tests, moved, unchanged.
- [ ] **Step 2:** Run `go test ./lib/gateway/sqlite ./lib/domain-agent/... -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement; regenerate the schema file and sqlc.
- [ ] **Step 4:** Run the full suite, deplint (`apps/wispd/internal/caller` keeps `evidence.go` only), `sqlc diff` and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `agent.token_hash; tokens live in domain-agent/caller`.

### Task 7b.10: `caller.Decide`: who is calling, decided once

**Files:**
- Create: `lib/domain-agent/caller/decide.go`, `lib/domain-agent/harness/harness.go` (the adapter interface), `lib/domain-agent/harness/claude/adapter.go`
- Modify: `lib/common/actor/actor.go` (`AgentID`, `System`)
- Modify: `command/actor.go` (`isAgent`, `currentActor` and `agentActor` call `caller.Decide` with this process's evidence), `command/pick.go`, `command/task.go` (`keepAgentOut`), `command/status.go` (`RunTmuxInit`'s jump binding) — the `CLAUDECODE` uses that remain say why in a comment
- Modify: every test that sets `CLAUDECODE=1` to act as an agent sets `AI_AGENT=claude-code` (`command/agent_env_test.go`: `asAgent(env []string) []string`)
- Test: `lib/domain-agent/caller/decide_test.go`, `command/actor_test.go`

**Interfaces:**
- Produces, in `harness`:
  ```go
  // Adapter is what wisp knows about one agent harness.
  type Adapter interface {
      Name() string                // "claude"
      Recognises(args []string) bool // the process is this harness's agent
  }
  func Adapters() []Adapter      // claude only
  ```
- Produces, in `caller`:
  ```go
  type Evidence struct {
      Self     int                 // the calling process
      Procs    []snapshot.Proc     // the process table, with args
      Panes    []tmux.Pane         // every pane, with #{pane_pid} and wisp's tags
      Token    TokenClaim
      AIAgent  bool                // AI_AGENT was set
      TmuxPane string              // a hint only
  }
  // Lookups are the store reads Decide needs; wispd and the CLI pass the same ones.
  type Lookups struct {
      AgentByHash func(hash string) (agent.Agent, bool, error)
      AgentInPane func(paneID string) (agent.Agent, bool, error)
      TaskOfPane  func(tmuxPane, wsPane, wsSession string) (task, taskID string, err error)
  }
  // Decide returns the caller with no scope; the edge adds subtasks.Scope.
  func Decide(e Evidence, l Lookups) (actor.Actor, error)
  ```
- Order inside `Decide`: a matching token gives that agent, its pane and task. Otherwise the caller is an agent if a token was sent, a parent is `Recognises`d, or `AIAgent`. An agent's pane is the nearest parent that is some pane's `pane_pid`, as `actingPane` finds it today. Not an agent: the user, with `Task`, `TaskID` and `Pane` from `TmuxPane`'s tags, as today.

- [ ] **Step 1: Write the failing tests** (`decide_test.go`, all table-driven on built `Evidence`; no `ps`, no tmux):
  - `TestATokenThatMatchesNamesItsAgent`.
  - `TestATokenThatDoesntMatchIsAnAgentWithNoTask`.
  - `TestAClaudeParentIsAnAgent`: parents `zsh → claude → bash → wisp`, a pane whose `pane_pid` is `zsh`; the actor is that pane's agent and task.
  - `TestAIAgentIsAnAgent`.
  - `TestClaudecodeAloneIsTheUser`: no token, no claude parent, `AI_AGENT` unset; `CLAUDECODE=1` is not evidence and the actor is `user`.
  - `TestAnAgentOutsideAnyPaneHasNoTask`.
  - `TestTheTmuxPaneHintCantWidenAnAgent`: an agent's process in pane A sends `TmuxPane` of pane B; the actor is pane A's.
  - `command/actor_test.go`: `currentActor` with `AI_AGENT` in a sandbox pane gives the pane's task and scope, as `CLAUDECODE` did.
- [ ] **Step 2:** Run `go test ./lib/domain-agent/... ./command -run 'Token|Parent|AIAgent|Claudecode|OutsideAnyPane|PaneHint|Actor' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement. `git grep -n CLAUDECODE -- '*.go' ':!*_test.go'` prints only the three uses above, each with its comment.
- [ ] **Step 4:** Run the full suite, with `-u AI_AGENT` in the env, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `caller.Decide: tokens, harness parents and AI_AGENT; CLAUDECODE alone is the user`.

### Task 7b.11: `wisp agent claude --` and `POST /v1/agents`

**Files:**
- Create: `command/agent.go` (`RunAgent`), modify `main.go` (`case "agent"`), `command/complete.go`
- Modify: `apps/wispd/internal/api` (`agents.go`), `lib/wire/agent.go`
- Modify: `lib/domain-agent/harness/claude/claude.go` (`StartCommand(sessionID string) string`, `ResumeCommand(sessionID string) string`: both now begin `wisp agent claude --`), `command/restore.go` (`startAgents`), `command/task.go` (`openWindows` types a configured agent command through `wisp agent claude --` when `isAgentCommand` says it is one)
- Test: `command/agent_test.go`, `apps/wispd/internal/api/agents_test.go`, `command/restore_test.go`, `command/agent_e2e_test.go`

**Interfaces:**
- Produces, in `wire`:
  ```go
  const PathAgents = "/v1/agents"
  type AgentStart struct {
      Harness  string `json:"harness"`   // "claude"
      Pane     string `json:"pane"`      // $TMUX_PANE
      Session  string `json:"session,omitempty"` // the conversation, when resuming
  }
  type AgentToken struct {
      AgentID string `json:"agent_id"`
      Token   string `json:"token"`
  }
  ```
- `POST /v1/agents`: refused to an agent caller (policy key `agent/start`, "start an agent in a pane", "an agent's token is for the process wisp starts"); starts or reopens the pane's agent row as `agent.Start` does, issues a token, stores its hash, answers `AgentToken`. Never logs the token.
- `wisp agent claude -- <cmd…>`: with `$TMUX_PANE` set and wispd answering, sets `WISP_AGENT` and execs `<cmd…>` (`syscall.Exec`, through `lib/gateway/process.Exec`); with no pane, or wispd not answering after `daemon(ctx)`, prints `wisp: starting without a wisp token: <why>` to stderr and execs it without one. It never fails to start the agent.

- [ ] **Step 1: Write the failing tests:**
  - `TestAgentStartIssuesATokenAndStoresItsHash`.
  - `TestAnAgentCantStartAnAgent`: an `AI_AGENT` caller gets 403 and the policy text.
  - `TestAgentExecsWithTheToken`: in a sandbox pane, `wisp agent claude -- sh -c 'printf %s "$WISP_AGENT" > out'`; `out` holds a token that matches the pane's agent's hash.
  - `TestTheTokenStaysOutOfThePanesShell`: then `tmux show-environment` and the pane's shell (`printf %s "${WISP_AGENT-unset}"` typed into the pane after the command exits) say `unset`; `wispd.log` doesn't contain the token.
  - `TestAgentWithoutWispdStillStarts`: no daemon, the fake kick does nothing; the command runs, stderr says `starting without a wisp token`.
  - `TestStartAgentsTypesWispAgentClaude`: `startAgents`' typed lines begin `wisp agent claude -- claude`.
- [ ] **Step 2:** Run `go test ./command ./apps/wispd/... -run 'AgentStart|CantStartAnAgent|AgentExecs|StaysOutOfThePanesShell|WithoutWispd|StartAgentsTypes' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement. Add `agent/start` to `policy.yaml` and its golden.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `wisp agent claude --: every agent wisp starts gets a token`.

### Task 7b.12: wispd decides at its edge; `SessionStart` hands the token to Claudes you start

**Files:**
- Modify: `apps/wispd/internal/caller/evidence.go` (`FromRequest` reads `Wisp-AI-Agent`), `apps/wispd/internal/api/api.go` (`edge`: `caller.Decide`, then `subtasks.Scope`, then `actor.With` on the request's context)
- Modify: `lib/client/client.go` (sends `Wisp-AI-Agent: 1` when `AI_AGENT` is set, and `Wisp-Agent` from `WISP_AGENT`), `lib/wire/wire.go` (`HeaderAIAgent`)
- Modify: `command/status.go` (`RunHook`'s `SessionStart`: when `WISP_AGENT` is unset and `CLAUDE_ENV_FILE` is set, `POST /v1/agents` within `HookBudget` and append `export WISP_AGENT=<token>` to the file)
- Test: `apps/wispd/internal/api/edge_test.go`, `command/status_test.go`, `command/agent_e2e_test.go`

**Interfaces:**
- Produces, in `api`:
  ```go
  // edge decides the caller once per request and puts the actor, with its
  // scope, on the request's context. Handlers read actor.From(ctx) only.
  func edge(d Deps, next http.Handler) http.Handler
  ```
- wispd reads the process table and panes for a request only when it has no matching token; it caches the panes for 500 ms.

- [ ] **Step 1: Write the failing tests:**
  - `TestEveryHandlerSeesTheEdgesActor`: a test handler registered through `edge` records `actor.From`; a request with a valid token gets that agent with its scope.
  - `TestAStolenAgentIDWithoutItsSecretHasNoScope`.
  - `TestTheAIAgentHeaderOnlyRestricts`: a request from your shell with `Wisp-AI-Agent: 1` is an agent with no task.
  - `TestSessionStartWritesTheTokenToClaudesEnvFile`: `WISP_AGENT` unset, `CLAUDE_ENV_FILE` a temp file; after the hook the file holds one `export WISP_AGENT=` line that matches the pane's agent; a second `SessionStart` (a `/clear`) replaces nothing and adds nothing when `WISP_AGENT` is now set.
  - `TestSessionStartWithWispdDownWritesNoToken` (and exits 0 within its budget).
- [ ] **Step 2:** Run `go test ./apps/wispd/... ./command -run 'EdgesActor|StolenAgentID|AIAgentHeader|SessionStart' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `wispd decides the caller at its edge; SessionStart gives your Claude its token`.

### Task 7b.13: `daemon/install` joins the policy file; `wisp title` stops refusing you

**Files:**
- Modify: `lib/domain-platform-policy/policy/policy.yaml` (`daemon/install`), its golden; `command/daemon.go` (`refuseAgentDaemon` goes; `install` and `uninstall` call `refuseAgent(caller(), "daemon", "install", …)`); `command/hooks.go` (calls `installDaemon` after its own check)
- Modify: `command/title.go`, `command/testdata/exits.golden` (`usage: title as the user` becomes `not found: title outside an agent's pane`)
- Modify: `command/commands_test.go` (the `refuse_agent` guard counts direct `check.CheckActor` calls too; ledger line 87)
- Test: `command/daemon_test.go`, `command/title_test.go`

**Interfaces:**
- `policy.yaml`:
  ```yaml
  daemon/install:
    what: install or remove wispd's launch agent
    deny:
      - roles: [agent]
        reason: it changes what runs at the user's login
  ```
- `wisp title <name>`: the pane is the caller's pane (an agent's, or `$TMUX_PANE` for you); its open agent's conversation is named. No such agent: `not found: wisp title names the conversation of an agent in a wisp task's pane; this isn't one`.

- [ ] **Step 1: Write the failing tests:** `TestDaemonInstallRefusesAnAgentThroughThePolicy` (the text is the policy's); `TestEveryRefusalGoesThroughThePolicy` (an AST check: no `isAgent()` outside `command/actor.go`); `TestTitleNamesYourConversation` (you, in a pane with an open agent: the title is set); `TestTitleOutsideAnAgentsPane`; the new `exits.golden` case.
- [ ] **Step 2:** Run `go test ./command ./lib/domain-platform-policy/... -run 'DaemonInstall|EveryRefusal|Title|Exits' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement. Only that one `exits.golden` case changes; the commit message names it.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `daemon/install is a policy rule; wisp title names your conversation too`.

### Task 7b.14: Docs and a rehearsal

**Files:** `README.md` ("Agents": `wisp agent claude --`, tokens, `AI_AGENT`), `lib/domain-agent/caller/README.md`, `lib/domain-agent/harness/README.md`, `skill/SKILL.md` (nothing changes for agents but the `wisp title` line).

- [ ] **Step 1:** Write the docs.
- [ ] **Step 2: The controller copies** the owner's database with `VACUUM INTO`, as in Task 7b.8.
- [ ] **Step 3: Rehearse** with this branch's wispd on the copy: the copy migrates to 21, and `backups/wisp-before-21.db` opens at 20 with the copy's row counts; `wisp list --all --json` is unchanged; in a private `-L` tmux server, `wisp agent claude -- sh -c 'env | grep -c WISP_AGENT'` prints 1, and the pane's shell has none.
- [ ] **Step 4:** Commit: `docs: caller identity`. The PR body says:
  - what changes for you: `CLAUDECODE` alone no longer marks a command as an agent's; `wisp title` works for you; agent windows type `wisp agent claude -- claude`;
  - Claudes already running keep working, without a token: the parent check finds them;
  - after installing: `wisp daemon status` (wispd migrates to 21), then `wisp doctor`;
  - rollback: `wisp daemon uninstall`, install the previous build, `wisp db restore ~/.local/state/wisp/backups/wisp-before-21.db`, `wisp install-hooks`.

---

## 7b-3: Hooks, the router, status, notifications and events (PR `arch/7b-3-hooks-events`)

### Task 7b.15: Migration 22: the event envelope, `event_consumer`, `hook_inbox`

**Files:**
- Modify: `lib/gateway/sqlite/schema.go` (`{22, "event-envelope", …}`), `schema.sql`, `lib/domain-platform-events/log/queries.sql`; new `lib/domain-platform-events/consumer/queries.sql` and `lib/domain-agent/turn/queries.sql`, each with a `sqlc.yaml` entry like the others; generated code
- Modify: `lib/common/qid/entity.go` (`Event`, named `event`), `lib/domain-platform-events/log/log.go` (`Event` gains `ID`, `Seq`, `Type`, `Payload`, `Source`; `Record`, `RecordIn` and `Find` keep their signatures; `Register`), `lib/domain-agent/turn` (`hook_inbox` queries)
- Test: `lib/gateway/sqlite/store_test.go`, `lib/domain-platform-events/log/log_test.go`

**Interfaces:**
- Migration 22, in one transaction:
  ```sql
  CREATE TABLE event_new (
    id            TEXT PRIMARY KEY,        -- qid::event:<uuidv7>
    seq           INTEGER NOT NULL UNIQUE, -- commit order
    type          TEXT NOT NULL,
    schema        INTEGER NOT NULL DEFAULT 1,
    partition_key TEXT NOT NULL DEFAULT '',
    payload       TEXT NOT NULL DEFAULT '{}',
    produced_at   TEXT NOT NULL,
    source        TEXT NOT NULL DEFAULT '{}'
  );
  INSERT INTO event_new SELECT wisp_legacy_qid('event', CAST(id AS TEXT), at), id, kind, 1, coalesce(task_id, ''),
    json_patch(coalesce(detail, '{}'), json_object('task', task, 'task_id', task_id, 'repo', repo)),
    at, json_object('kind', actor, 'task', actor_task, 'pane', actor_pane, 'run_id', run_id, 'agent_id', (SELECT id FROM agent WHERE pane_id = actor_pane ORDER BY started_at DESC LIMIT 1))
    FROM event;
  -- json_patch drops null members, so absent keys stay absent.
  DROP TABLE event; ALTER TABLE event_new RENAME TO event;
  CREATE INDEX event_type ON event(type, seq); CREATE INDEX event_partition ON event(partition_key, seq);
  CREATE TABLE event_consumer (consumer TEXT PRIMARY KEY, last_event_id TEXT, last_seq INTEGER NOT NULL DEFAULT 0, failing_since TEXT, error TEXT);
  CREATE TABLE hook_inbox (id TEXT PRIMARY KEY, harness TEXT NOT NULL, applied_at TEXT NOT NULL);
  ```
  `detail` that isn't a JSON object is kept as `{"detail": <text>}`. Verify `detail`'s stored shape on the rehearsal copy before writing this; adjust the conversion to what is there, and say so in the commit.
- Produces, in `log`:
  ```go
  type Source struct{ Kind, AgentID, TaskID, Task, Pane, RunID, RequestID string } // json, omitempty
  // Register names a type and how its partition key comes from its payload.
  func Register(typ string, key func(payload json.RawMessage) string)
  // Append writes one event in tx with the next seq. Record and RecordIn call it.
  func Append(tx sqlite.Execer, typ string, payload any, src Source, at time.Time) (ID, error)
  // After returns up to limit events with seq > after, in seq order.
  func After(q sqlite.Tx, after int64, limit int) ([]Envelope, error)
  ```
  `log.Event` keeps its fields so the 14 kinds' callers don't change; `Record` builds the payload and source from them.

- [ ] **Step 1: Write the failing tests:**
  - `TestMigration22ConvertsEveryEvent`: a database at 21 seeded with one event of each of the 14 kinds, with and without actor, task and run; after migrating, each row's `type`, `payload` fields, `source` and `seq` are as above, `id` matches the qid pattern, and `seq` order is the old `id` order.
  - `TestMigration22KeepsAPlainTextDetail`.
  - `TestAppendTakesTheNextSeqInCommitOrder`: two connections append in interleaved `BEGIN IMMEDIATE` transactions; `seq` follows commit order.
  - `TestRecordStillWritesTheOldKinds`, and `eventlog.Find`'s callers' tests pass unchanged.
  - `TestAnUnregisteredTypeIsRefused`.
- [ ] **Step 2:** Run `go test ./lib/gateway/sqlite ./lib/domain-platform-events/... -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement; regenerate the schema file and sqlc.
- [ ] **Step 4:** Run the full suite (`wisp explain` and `reads.golden` unchanged), `sqlc diff`, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `events: the design's envelope, consumers' places and the hook inbox`.

### Task 7b.16: The consumer dispatcher

**Files:**
- Create: `lib/domain-platform-events/consumer/consumer.go`; `doc.go` loses "stub"
- Modify: `apps/wispd/wispd.go` (starts the dispatcher after the store opens)
- Test: `lib/domain-platform-events/consumer/consumer_test.go`

**Interfaces:**
```go
type Handler func(ctx context.Context, tx sqlite.Tx, e log.Envelope) error
type Consumer struct {
    Name  string   // "status/notify", "desktop"
    Types []string // the types it reads; others move its place without calling it
    Handle Handler
}
type Dispatcher struct{ /* store, consumers, now, logf */ }
func NewDispatcher(st *sqlite.Store, cs []Consumer, now func() time.Time, logf func(string, ...any)) *Dispatcher
// Wake asks for a pass soon; wispd calls it after each of its commits.
func (d *Dispatcher) Wake()
// Run passes every 1 s and on Wake until ctx ends.
func (d *Dispatcher) Run(ctx context.Context)
// Failing lists consumers whose last pass failed, for wisp doctor.
func (d *Dispatcher) Failing() []Failure
```
Each event is handled in its own `BEGIN IMMEDIATE` transaction with the consumer's `last_seq` update. Retry after 1 s, 5 s, then every 30 s.

- [ ] **Step 1: Write the failing tests:** `TestAConsumerSeesEachEventOnceInOrder`; `TestAFailingConsumerBlocksOnlyItself` (another consumer moves on); `TestAFailingConsumerRetriesAndRecovers` (fake clock); `TestAConsumersPlaceMovesWithItsWrites` (its write and `last_seq` roll back together on error); `TestANewConsumerStartsAtTheEnd` (a consumer first seen starts at the current `MAX(seq)`, so history isn't replayed into notifications).
- [ ] **Step 2:** Run `go test ./lib/domain-platform-events/... -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `events: consumers with their own places, run by wispd`.

### Task 7b.17: Status changes are events, and never go backwards

**Files:**
- Modify: `lib/domain-status/status/status.go` (`Change.At`; `Set` ignores an older change; `Set` records `status.changed`), `lib/domain-status/status` (`Retention` stays 90 days until 7b-5)
- Test: `lib/domain-status/status/status_test.go`

**Interfaces:**
- `status.Change` gains `At time.Time` (zero means now). `Set` returns `(applied bool, err error)` in place of `error`; callers that ignore it use `_`.
- `status.changed` payload: `{pane_id, agent_id, setup_run_id, from, to, reason, source, notify}`; partition key `agent_id`, else `setup_run_id`.

- [ ] **Step 1: Write the failing tests:** `TestAnOlderHookNeverOverwritesANewerStatus` (set working at `t`, then done at `t-1s`: applied false, status working, no `status.changed`, no `pending_notification`); `TestAChangeRecordsStatusChanged`; `TestSinceIsTheChangesTime`; `TestASameTimeChangeApplies` (equal `At` applies, so two hooks in one millisecond keep their order of arrival).
- [ ] **Step 2:** Run `go test ./lib/domain-status/... -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `status: changes carry their time and are recorded as events`.

### Task 7b.18: `POST /v1/hooks/{harness}` and the applier

**Files:**
- Create: `apps/wispd/internal/hooks/apply.go` (the body of `RunHook`'s switch, moved from `command/status.go`: `report`, `reportFrom`, `startClaude`, `recordClaude`, `applyTitle`'s decision, the conversation's New and SaveTranscript)
- Create: `lib/domain-agent/turn/turn.go` (`turn.started`, `turn.ended`, the inbox)
- Modify: `apps/wispd/wispd.go` (`Options.Apply = hooks.Apply`), `apps/wispd/internal/api` (`hooks.go`), `lib/wire/hooks.go`
- Test: `apps/wispd/internal/hooks/apply_test.go`, `apps/wispd/wispd_test.go`

**Interfaces:**
- Produces, in `wire`:
  ```go
  const PathHooks = "/v1/hooks/" // + harness
  type HookAnswer struct {
      Stdout string `json:"stdout,omitempty"` // what the hook prints, e.g. the title reminder
      Token  string `json:"token,omitempty"`  // SessionStart only (Decision 13)
  }
  ```
- Produces, in `hooks`:
  ```go
  // Apply applies one envelope: drops it if its id is in hook_inbox, else
  // applies it and writes the id in the same transaction.
  func Apply(ctx context.Context, d Deps, env wire.HookEnvelope) (wire.HookAnswer, error)
  // ApplyAll is wispd.Options.Apply: the spool's batch, in id order.
  func ApplyAll(ctx context.Context, d Deps, envs []wire.HookEnvelope) error
  ```
- `wispd.Run` drains the spool once before it serves; envelopes posted while it drains are applied in arrival order, and the `At` guard keeps status right either way.

- [ ] **Step 1: Write the failing tests** (hook payloads recorded into a new `apps/wispd/internal/hooks/testdata/`, from the payloads today's `RunHook` tests build):
  - Every case of today's `RunHook` tests, moved, passes through `Apply`.
  - `TestTheSameEnvelopeAppliesOnce`.
  - `TestSpooledHooksApplyOnceAtStart`: three envelopes in `spool/new`, one also in `hook_inbox`; after `Ready`, two are applied, `spool/new` is empty, `spool/done` has three.
  - `TestUserPromptSubmitAnswersWithTheTitleReminder`.
  - `TestStopRecordsTurnEnded`, `TestUserPromptSubmitRecordsTurnStarted`.
  - `TestASpooledHookWhoseProcessesAreGoneApplies` (as if no `claude -p` were running).
- [ ] **Step 2:** Run `go test ./apps/wispd/... ./lib/domain-agent/... -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `wispd applies hooks, posted or spooled, once each`.

### Task 7b.19: `wisp hook` and `wisp pane` post, and spool on a miss

**Files:**
- Modify: `command/status.go` (`RunHook` builds the envelope, posts within `HookBudget`, prints `HookAnswer.Stdout`, writes the token; on a miss `spool.Put` and `kickQuietly`), `RunPane` in the same file (`register`, `seen`, `status`, `set-resume` likewise, with `Harness: "wisp"`)
- Test: `command/status_test.go`, `command/hook_e2e_test.go`

**Interfaces:**
- `func postHook(ctx context.Context, env wire.HookEnvelope) (wire.HookAnswer, bool)`: false on any miss, after spooling. Neither command opens the store any more.

- [ ] **Step 1: Write the failing tests:**
  - `TestAHookWithWispdDownSpoolsAndExitsZero`: no daemon; `wisp hook claude Stop` exits 0 in under 200 ms, leaves one file in `spool/new`, and the fake records one kick; a second hook within 2 s records no second kick.
  - `TestAHookThroughWispdSetsStatus` under `WISP_FORBID_STORE=1`.
  - `TestPaneRegisterSpoolsWhenWispdIsDown`.
  - `TestAHookOfAnotherBuildSpools`: a daemon answering another build: the hook spools rather than posting.
  - `exits.golden`'s `hook: no pane` and `pane register: no pane` unchanged.
- [ ] **Step 2:** Run `go test ./command -run 'Hook|PaneRegister|Exits' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `hooks post to wispd and spool when it doesn't answer`.

### Task 7b.20: Notifications through events; the status chore; the status line reads

**Files:**
- Create: `apps/wispd/internal/chores/status.go` (`check`, `clearExitedOwners`, `captureSnapshots`, every 5 s), `apps/wispd/internal/chores/notify.go` (every 250 ms)
- Modify: `lib/domain-status/notify` (the `status/notify` consumer; `Deliver` records `notification.requested` in place of sending), `lib/domain-platform-notification/desktop` (the `desktop` consumer)
- Modify: `command/status.go` (`RunStatusLine` and `RunJump` read `GET /v1/queue`; `RunNotify`, `spawnNotify` and `_notify` go), `main.go`, `apps/wispd/internal/api` (`queue.go`), `lib/wire/queue.go`
- Test: `apps/wispd/internal/chores/*_test.go`, `lib/domain-status/notify/notify_test.go`, `command/status_test.go`

**Interfaces:**
- Produces, in `wire`: `const PathQueue = "/v1/queue"`; `type Queue struct{ Line string; Waiting []QueueItem }` with `QueueItem{Pane, Task, Status string; Since time.Time}`, the status line's text built by wispd with `status.Queue` as today.
- `notification.requested` payload: `channel.Note` (`title`, `message`, `mood`, `pane`); partition key the pane.

- [ ] **Step 1: Write the failing tests:**
  - `TestANeedsYouChangeIsDeliveredAfterTheDelay` (fake clock, a recording notifier: nothing at 1.9 s, one note at 2 s).
  - `TestAChangeBackWithinTheDelayDeliversNothing` (as `notify.Drop` today).
  - `TestADesktopFailureRetriesWithoutBlockingStatus`.
  - `TestTheStatusChoreRunsOncePerFiveSeconds`, whatever the number of status lines.
  - `TestTheStatusLineOnlyReads`: under `WISP_FORBID_STORE=1`, the line is the queue's; with wispd down it prints nothing, exits 0, kicks once.
  - `exits.golden`'s `status-line` unchanged.
- [ ] **Step 2:** Run `go test ./apps/wispd/... ./lib/domain-status/... ./lib/domain-platform-notification/... ./command -run 'Delivered|ChangeBack|Desktop|StatusChore|StatusLine|Jump|Exits' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `notifications are events; wispd checks status; the status line only reads`.

### Task 7b.21: The router asks wispd

**Files:**
- Move: the deciding half of `taskhook` (`permissions.go`, `Targets`, `MayTarget`, `ReadSettings`) → `lib/domain-repo/permissions`; `taskhook.Route` becomes `taskhook.Run(answer wire.RouterAnswer, input []byte, run Runner) Result`
- Modify: `command/hook_router.go` (posts `wire.RouterCall` within `RouterBudget`; no store), `apps/wispd/internal/api` (`router.go`), `lib/wire/router.go`
- Test: `lib/domain-repo/permissions/*_test.go` (moved), `taskhook/route_test.go`, `command/hook_router_test.go`, `apps/wispd/internal/api/router_test.go`

**Interfaces:**
- Produces, in `wire`:
  ```go
  const PathRouter = "/v1/router"
  type RouterCall struct {
      Event string          `json:"event"` // PreToolUse | PostToolUse
      Cwd   string          `json:"cwd"`
      Input json.RawMessage `json:"input"`
  }
  type RouterRepo struct {
      Name, Dir string
      Hooks     json.RawMessage `json:"hooks"`     // the repo's matching hooks, as settings.json has them
      Error     string          `json:"error,omitempty"` // its settings couldn't be read
  }
  type RouterAnswer struct {
      Repos    []RouterRepo    `json:"repos"`
      Decision json.RawMessage `json:"decision,omitempty"` // PreToolUse's permission answer, when a rule decided
  }
  ```
- With no answer, `PreToolUse` prints Decision 22's "ask" JSON; `PostToolUse` spools a `wire.HookEnvelope{Harness: "router", Event: "PostToolUse"}` and exits 0. Blocks are posted, or spooled, as `Harness: "router", Event: "blocked"`; wispd records `hook_blocked` and `router_error` from them.

- [ ] **Step 1: Write the failing tests:**
  - Every `taskhook` routing test passes against `permissions` plus `taskhook.Run`.
  - `TestTheRouterRunsTheReposHooksFromWispdsAnswer`, under `WISP_FORBID_STORE=1`.
  - `TestTheRouterAsksWhenWispdIsDown`: stdout is exactly the "ask" JSON, exit 0, under 300 ms.
  - `TestPostToolUseSpoolsWhenWispdIsDown`, and its repo hook didn't run.
  - `TestABlockIsRecordedThroughWispd`.
  - `exits.golden`'s `router: not JSON` unchanged.
- [ ] **Step 2:** Run `go test ./taskhook ./lib/domain-repo/... ./command ./apps/wispd/... -run 'Route|Router|PostToolUse|Block|Exits|Permission' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement; deplint folder rule `domain-repo: permissions: [repo]` if it needs one.
- [ ] **Step 4:** Run the full suite, deplint (`diagram`), and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `the router asks wispd for its decision and runs the repos' hooks itself`.

### Task 7b.22: Event pruning; docs; a rehearsal

**Files:**
- Create: `apps/wispd/internal/chores/events.go` (hourly; Decision 24)
- Modify: `README.md` ("Hooks", "Notifications"), `lib/domain-platform-events/README.md`, `lib/domain-agent/turn/README.md`, `taskhook/doc.go`
- Test: `apps/wispd/internal/chores/events_test.go`

- [ ] **Step 1: Write the failing tests:** `TestAgentActivityEventsArePrunedOnceConsumedAndAWeekOld`; `TestAnUnconsumedEventIsKept`; `TestOtherEventsAreKeptForGood`.
- [ ] **Step 2:** Run them. Expected: FAIL. **Step 3:** Implement and write the docs. **Step 4:** Full suite, deplint, lint: PASS.
- [ ] **Step 5: The controller copies** the owner's database with `VACUUM INTO`. **Rehearse:** wispd migrates the copy to 22; every old event converts (`SELECT count(*)` before and after match; `wisp explain` of three tasks with history prints the same as `origin/main`); replay 50 recorded hook payloads through `wisp hook` with wispd up, then 50 with it down and started after: the statuses at the end are the same.
- [ ] **Step 6:** Commit: `events: agent activity is pruned once consumed; docs`. The PR body says:
  - hooks, the router, notifications and the status line now go through wispd; `_notify` is gone;
  - with wispd down, hooks spool, `PreToolUse` asks you, and the repos' `PostToolUse` hooks don't run;
  - the rehearsal's counts;
  - after installing: `wisp daemon status`, then `wisp doctor`;
  - rollback: `wisp daemon uninstall`, install the previous build, `wisp db restore ~/.local/state/wisp/backups/wisp-before-22.db`, `wisp install-hooks`. Events and statuses from after the install are lost.

---

## 7b-4: Workflows run in wispd (PR `arch/7b-4-workflows`)

Tasks 7b.23–7b.25 build the runner and the client. Tasks 7b.26–7b.29 move one workflow each, deleting its `Steps` seam in the same task. Each of those tasks ends with the command's e2e tests passing under `WISP_FORBID_STORE=1` for the CLI.

### Task 7b.23: wispd's runner and the watch stream

**Files:**
- Create: `apps/wispd/internal/runner/runner.go`, `apps/wispd/internal/runner/broadcast.go`
- Create: `apps/wispd/internal/compose/registry.go` (`workflows(st, cfg)` moved from `command/workflow_run.go`; it still takes today's `Steps` from `command` through a `compose.Steps` hook until 7b.26–7b.29 delete them)
- Modify: `apps/wispd/internal/api` (`GET /v1/runs/{id}?watch`), `lib/wire/run.go` (`RunUpdate`), `command/daemon.go` (`daemonEnv` carrying `TMUX_TMPDIR` when set moved to 7b-1's final fix wave: wispd reads tmux from 7b-1)
- Test: `apps/wispd/internal/runner/runner_test.go`, `apps/wispd/internal/api/watch_test.go`

**Interfaces:**
- Produces, in `wire`:
  ```go
  type RunUpdate struct {
      Line  string `json:"line,omitempty"`  // one line the engine wrote
      State *Run   `json:"state,omitempty"` // the run at a checkpoint
      End   *End   `json:"end,omitempty"`   // the last update
  }
  type End struct {
      Error *Error `json:"error,omitempty"` // nil: completed
  }
  ```
- Produces, in `runner`:
  ```go
  type Runner struct{ /* store, registry, engine options, live runs */ }
  func New(d Deps) *Runner
  // Start checks, plans and starts a run as the context's actor with env,
  // then executes it in a goroutine. It returns once the run is stored.
  func (r *Runner) Start(ctx context.Context, b run.Begin, env []string) (run.ID, error)
  // Watch streams a run's updates: lines written since the run's
  // execution in this wispd began, then each new one, then its end.
  func (r *Runner) Watch(ctx context.Context, id run.ID) (<-chan wire.RunUpdate, error)
  // Signal sends Cancel or Release to a run this wispd executes.
  func (r *Runner) Signal(id run.ID, s run.Signal) error
  // ReleaseAll releases every run and waits until each has stopped.
  func (r *Runner) ReleaseAll(ctx context.Context)
  ```
- `Options.Self` is wispd's own pid and start time; `Options.Out` is the run's broadcast; `Options.Verbose` is the client's `-v`, sent with the command.
- A watch of a run that has ended answers its state and end at once. A watch of a run no wispd executes (parked, or interrupted) answers its state, then polls every 250 ms until it ends or the client goes.

- [ ] **Step 1: Write the failing tests** (a test workflow registered with two checked activities and a pivot; `WISP_FAIL_ACTIVITY` for pauses):
  - `TestStartReturnsOnceTheRunIsStored`.
  - `TestWatchStreamsLinesThenTheEnd`.
  - `TestWatchOfAnEndedRun`.
  - `TestTwoWatchersSeeTheSameLines`.
  - `TestAWatcherLeavingDoesntStopTheRun`.
  - `TestReleaseAllStopsEachRunAfterItsActivity`: both runs are `running` with no owner and their next activity not begun.
- [ ] **Step 2:** Run `go test ./apps/wispd/... -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `wispd: execute runs and stream their progress`.

### Task 7b.24: wispd resumes runs when it starts, and releases them when it stops

**Files:**
- Modify: `apps/wispd/wispd.go` (after the spool drain and before serving: `runner.ResumeUnfinished`; on executable change or `POST /v1/restart`: `ReleaseAll`, then exit 75)
- Modify: `apps/wispd/internal/runner/runner.go`
- Test: `apps/wispd/internal/runner/resume_test.go`, `apps/wispd/wispd_test.go`

**Interfaces:**
- `func (r *Runner) ResumeUnfinished(ctx context.Context) (int, error)`: every run `run.Claimable` with an owner that isn't alive, `running` or `undoing`, is claimed and executed as its stored caller (`actor` from `workflow_run.caller`, scope from `subtasks.Scope` now) with its stored environment. Parked runs are left. Logs `wispd: resuming <display id> (<workflow> of <task>)` per run.

- [ ] **Step 1: Write the failing tests:**
  - `TestARunInterruptedBeforeWispdStartedIsFinished`: a run stored with a dead owner at its second activity completes; its first activity isn't repeated.
  - `TestAnUndoingRunIsUndoneToTheEnd`.
  - `TestAParkedRunWaits`.
  - `TestAResumedRunActsAsItsCaller`: an agent's run resumed by wispd is checked against the agent's scope as it is now; a task that left the scope parks it.
  - `TestARestartReleasesRunsThenExits75` (`Run` returns `ErrRestart` only after `ReleaseAll`).
- [ ] **Step 2:** Run `go test ./apps/wispd/... -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `wispd resumes unfinished runs and lets them finish their activity before it restarts`.

### Task 7b.25: The command client: send, watch, Ctrl-C

**Files:**
- Create: `command/run_client.go`
- Modify: `command/workflow.go` (`show` watches with `watch`; `resume`, `cancel`, `abandon` post `POST /v1/runs/{id}/resume|cancel|abandon`), `apps/wispd/internal/api` (`runs.go`), `lib/wire/run.go` (`RunCommand`)
- Test: `command/run_client_test.go`, `command/workflow_test.go`, `command/workflow_e2e_test.go`

**Interfaces:**
- Produces, in `wire`:
  ```go
  // RunCommand is what every command endpoint takes, beside its own input.
  type RunCommand struct {
      Env     []string `json:"env"`
      Verbose bool     `json:"verbose,omitempty"`
  }
  type Started struct {
      ID        string `json:"id"`
      DisplayID string `json:"display_id"`
      Pivoted   bool   `json:"pivoted"`
  }
  ```
- Produces, in `command`:
  ```go
  // runThroughWispd posts a command, then watches its run, printing lines to
  // stderr, and returns its end as an error. Ctrl-C as Decision 29.
  func runThroughWispd(ctx context.Context, c *client.Client, path string, in any) error
  ```
- `RunUpdate.State.Activities` tells the client whether the pivot has been reached, so the first Ctrl-C knows which line to print.

- [ ] **Step 1: Write the failing tests** (a sandbox, the test workflow from 7b.23, signals sent with `cmd.Process.Signal` to the CLI's own pid):
  - `TestTheFirstCtrlCBeforeThePivotCancels`: exit 1, `wisp: cancelled: …`, the run `cancelled`.
  - `TestTheFirstCtrlCAfterThePivotSaysFinishing`: stderr has `wisp: past the point of no return; finishing`; the run completes; exit 0.
  - `TestASecondCtrlCStopsWatching`: exit 1 with `wisp: stopped watching; the run goes on: wisp workflow show <id>`; the run completes in wispd.
  - `TestWorkflowShowWatchesAgain`.
  - `TestTheStreamReconnectsAcrossARestart`: wispd restarts mid-run; the CLI's output ends with the run's end.
  - `TestTheEnvIsStoredWithoutSecrets`: `SECRET_TOKEN=x` is sent; the stored env lacks it; the script saw it.
  - `TestWorkflowResumeFillsSecretsFromTheResumer`.
- [ ] **Step 2:** Run `go test ./command ./apps/wispd/... -run 'CtrlC|WatchesAgain|Reconnects|EnvIsStored|FillsSecrets' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `commands send their run to wispd and watch it; Ctrl-C stops watching the second time`.

### Task 7b.26: `add` through wispd; session layout and agent starts move into domains

**Files:**
- Create: `lib/domain-session/session/layout.go` (from `command/task.go`: `taskWindows`, `repoWindows`, `waitWrap`, `openWindows`, `keepAgentOut`; from `command/restore.go`: `buildSession`'s layout)
- Modify: `lib/domain-agent/harness/claude` (`writeTaskSettings`, the trust entry from `command/trust.go`, `StartCommand`), `lib/domain-agent/agent` (`Starts`)
- Modify: `lib/domain-orchestration/add` (`Steps` goes; activities call the above; Decision 34's teardown), `apps/wispd/internal/api` (`POST /v1/tasks`), `lib/wire/task.go` (`AddTask`)
- Modify: `command/add.go` (`RunAdd` parses, then `runThroughWispd`; attaching stays client-side, after the run completes), delete `command/add_steps.go`
- Modify: `.deplint.rules.yml` (`domain-orchestration: add: [resume]`, `resume: ['-']`)
- Test: `lib/domain-session/session/layout_test.go`, `lib/domain-orchestration/add/*_test.go`, `command/add_e2e_test.go`

**Interfaces:**
- Produces, in `session`:
  ```go
  type Window struct{ Name, Dir, Command string; Agent bool }
  // Layout is a task's windows in order: the task window, then each repo's.
  func Layout(t Task, repos []Repo, cfg sessionconfig.Section) []Window
  // Open creates the session with its windows and wisp's tags, typing each
  // window's command; an agent window's command starts with wisp agent claude --.
  func Open(name string, ws []Window, tags Tags) error
  ```
- Produces, in `wire`: `type AddTask struct{ RunCommand; Name, Base, About, Brief string; Repos []string; NoAttach bool }`. `Brief` is the brief file's content, read by the client.
- `setup:<repo>`'s undo: when the run's `setup_run` has `started_at`, run `runs.Teardown` first. A teardown that fails parks the run with `teardown failed: <first line>; wisp workflow show <id>`.

- [ ] **Step 1: Write the failing tests:**
  - Every `add` e2e test passes with the CLI under `WISP_FORBID_STORE=1`.
  - `TestLayoutMatchesTodaysWindows`: for the four `add` fixtures, `Layout` gives the names, folders and commands `taskWindows` and `repoWindows` give on `origin/main`, but agent commands begin `wisp agent claude --`.
  - `TestAddsUndoRunsTeardownWhenSetupHadStarted`: setup starts, a later activity fails; the repo's `teardown` script ran once; the run is `cancelled`.
  - `TestAddsUndoParksWhenTeardownFails`.
  - `TestAddsUndoSkipsTeardownWhenSetupHadntStarted`.
  - `TestAddAttachesAfterTheRun` (with `--no-attach`: doesn't).
  - deplint: `add` imports no `command` and no root `config`.
- [ ] **Step 2:** Run `go test ./lib/domain-session/... ./lib/domain-orchestration/add/... ./command -run 'Add|Layout' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the full suite, deplint (`diagram`), and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `add runs in wispd; layout lives in domain-session and agent starts in harness/claude`.

### Task 7b.27: `remove` through wispd; an upgrade mid-run

**Files:**
- Modify: `lib/domain-orchestration/remove` (`Steps` goes: `CaptureSnapshot` → `snapshot.Capture`; `ResumeSession` and `OpenRepoWindows` → `resume.Rebuild`; `Purge` → `trash.Purge` in wispd's goroutine), `lib/domain-session/snapshot` (`Capture`, from `command/restore.go`'s `captureSnapshots`), `lib/domain-orchestration/resume` (`Rebuild`)
- Modify: `apps/wispd/internal/api` (`POST /v1/tasks/{ref}/remove`), `command/remove.go` (client; switches away first when it closes your own window, Decision 31), delete `command/remove_steps.go`
- Test: `lib/domain-orchestration/remove/*_test.go`, `command/remove_e2e_test.go`, `command/upgrade_e2e_test.go`

**Interfaces:**
- Produces, in `wire`: `type RemoveTask struct{ RunCommand; Force, AllowUnpushed, DeleteBranch bool }`.
- Produces, in `snapshot`: `func Capture(st *sqlite.Store, sessions []string, now time.Time) error`.
- Produces, in `resume`: `func Rebuild(ctx context.Context, st *sqlite.Store, t task.ID, cfg Config) error` (the session and its windows, then agents with their resume commands).

- [ ] **Step 1: Write the failing tests:**
  - Every `remove` e2e test passes under `WISP_FORBID_STORE=1`.
  - `TestAFailedRemoveFromInsideTheSessionIsShown` (rewritten): stderr has `wisp: remove goes on in wispd: wisp workflow show <id>` and `wisp workflow show` reports the failure.
  - `TestAnUpgradeMidRunFinishesInTheNextWispd`: `remove` paused after `stop` (`WISP_FAIL_ACTIVITY=remove:stop=pause`); the test replaces wispd's executable with a copy (a new mtime); wispd releases the run and exits 75; the test starts a new wispd (as launchd would); the run completes from the next activity; `stop` ran once (one `task_removed` event, teardown's marker file written once); the CLI's stream ends with the run's end.
- [ ] **Step 2:** Run `go test ./lib/domain-orchestration/... ./lib/domain-session/... ./command -run 'Remove|Upgrade' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `remove runs in wispd and survives an upgrade mid-run`.

### Task 7b.28: `archive` and `rename` through wispd

**Files:**
- Modify: `lib/domain-orchestration/archive` (`Steps` goes: `CaptureSnapshot` → `snapshot.Capture`; `Archived` → `task.SetArchivedIn`), `lib/domain-orchestration/rename` (`Steps` goes: `LinkConversations` → `claude.LinkConversations`; `RunRenameHooks` → `runs.RunRenameHooks`)
- Modify: `lib/domain-agent/harness/claude` (`LinkConversations`, from `command/rename.go`'s `linkClaudeProjects`), `lib/domain-setup/runs` (`RunRenameHooks`)
- Modify: `apps/wispd/internal/api` (`POST /v1/tasks/{ref}/archive`, `POST /v1/tasks/{ref}/rename`), `command/archive.go`, `command/rename.go`; delete `command/archive_steps.go`, `command/rename_steps.go`
- Test: their packages' tests, `command/archive_e2e_test.go`, `command/rename_e2e_test.go`

**Interfaces:**
- Produces, in `claude`: `func LinkConversations(transcripts []string, oldFolder, newFolder string) error` (it returns what `linkClaudeProjects` logs).
- Produces, in `runs`: `func RunRenameHooks(ctx context.Context, w TeardownTarget, oldName, newName string, out io.Writer) error`.
- Produces, in `wire`: `type RenameTask struct{ RunCommand; To string }`; archive takes `RunCommand` only.

- [ ] **Step 1: Write the failing tests:** every `archive` and `rename` e2e test passes under `WISP_FORBID_STORE=1`; `TestArchiveFromInsideItsSessionSwitchesAwayFirst` (a sandbox client attached to the task's session is on another session before the run starts); `TestLinkConversationsMovedUnchanged` (the old tests, moved).
- [ ] **Step 2:** Run `go test ./lib/... ./command -run 'Archive|Rename|LinkConversations' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `archive and rename run in wispd`.

### Task 7b.29: `migrate` through wispd; two clients racing one task

**Files:**
- Modify: `lib/domain-orchestration/migrate` (`Steps` goes: `ClientsOn`, `SwitchAway`, `SwitchBack` → `lib/domain-session/session`; `ResumeSession` → `resume.Rebuild`; `LinkConversations` → `claude.LinkConversations`; `Settings` → `claude.WriteTaskSettings`; `migrate.Config` from `compose.Config`)
- Modify: `apps/wispd/internal/api` (`POST /v1/tasks/{ref}/migrate`), `command/migrate.go` (client; the dry run is a read, `GET /v1/tasks/{ref}/migrate`; the migrate lock file goes: wispd holds a mutex), delete `command/migrate_steps.go`
- Test: `lib/domain-orchestration/migrate/*_test.go`, `command/migrate_e2e_test.go`, `command/race_e2e_test.go`

**Interfaces:**
- Produces, in `session`: `func ClientsOn(name string) ([]string, error)`, `func SwitchAway(clients []string, from string) error`, `func SwitchBack(clients []string, to string) error`, each from `command/migrate_steps.go`.
- Produces, in `wire`: `type MigrateTask struct{ RunCommand; All, DryRun bool }`.

- [ ] **Step 1: Write the failing tests:**
  - Every `migrate` e2e test passes under `WISP_FORBID_STORE=1`.
  - `TestTwoMigratesQueueInWispd` (in place of the lock-wait test that slept 500 ms; ledger line 256).
  - `TestTwoClientsRacingOneTaskThroughWispd`: two `wisp add feat-x` at once: one completes, the other fails with today's name conflict, and nothing the winner made is undone; then `wisp archive feat-x` paused at its first activity and `wisp remove feat-x`: the remove fails with `conflict: feat-x is busy` and the archive completes.
- [ ] **Step 2:** Run `go test ./lib/... ./command -run 'Migrate|Racing' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `migrate runs in wispd; one task, one run, whoever asks`.

### Task 7b.30: `about`, `done` and `title` become clients

**Files:**
- Modify: `apps/wispd/internal/api` (`POST /v1/tasks/{ref}/about`, `/done`, `POST /v1/agents/title`), `command/about.go`, `command/done.go`, `command/title.go`, `lib/wire/task.go`
- Test: their `_test.go` files

**Interfaces:** `wire.About{Text string}`, `wire.Done{Clear bool}`, `wire.Title{Name string}`. wispd checks the policy (`task/about`, `task/done` as today) against the edge's actor. The texts printed don't change.

- [ ] **Step 1: Write the failing tests:** each command's tests pass under `WISP_FORBID_STORE=1`; `TestAboutFromAnAgentOutsideItsScopeIsRefusedByWispd`.
- [ ] **Step 2:** Run them. Expected: FAIL. **Step 3:** Implement. **Step 4:** Full suite, deplint and lint: PASS.
- [ ] **Step 5:** Commit: `about, done and title write through wispd`.

### Task 7b.31: Delete `_run` and the hand-off; only wispd and a shrinking list open the store

**Files:**
- Delete from `command/workflow_run.go`: `handOff`, `detach`, `runInChild`, `resumeInChild`, `RunRunner`, `relaySignals`, `runForeground`, `finishInterrupted`, `finishUndo`, `runsLog`, `waitForMigrateLock`; keep nothing that only they used. Delete `_test-run` from the shipped `main.go` (ledger line 65, item 9). Amended: `_test-run` stays as a hidden command of the test build only (`command/workflow_test_wisptest.go`, built with `-tags wisptest`), which the e2e tests use to start a test workflow; the shipped binary doesn't have it.
- Modify: `main.go` (`_run` goes, and `_test-run` leaves the shipped build; `background` loses them), `command/testdata/exits.golden` (`usage _run`, `refused: _run`, `usage: _run's id` go)
- Create: `main_store_test.go` (`TestOnlyWispdOpensTheStore`)
- Test: as named

**Interfaces:**
- `TestOnlyWispdOpensTheStore` walks the AST of every non-test file outside `apps/wispd`, `lib/gateway/sqlite` and `tools`, and fails on a call to `sqlite.Open`, `sqlite.OpenCurrent`, `openStore` or `quietStore` in a function not on its list. The list, in the test, names each remaining caller with the 7b-5 task that removes it, found transitively (F16): `RunResume`, `resumeAll` (7b.35), `RunSetup`, `rerun`, `runInWindow` (7b.36), `RunPrune` (7b.37), `RunSnapshot`, `RunWatchAgent` (7b.38), `RunImport`, `RunExplain`, `linkEveryTaskSkills` (7b.39). A caller on the list that no longer opens the store also fails it, so the list only shrinks.

- [ ] **Step 1: Write the failing test** `TestOnlyWispdOpensTheStore`, and the `exits.golden` change.
- [ ] **Step 2:** Run `go test . ./command -run 'OnlyWispd|Exits' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Delete. `git grep -n 'runs.log\|handOff\|runInChild\|"_run"' -- '*.go'` prints nothing.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `wispd runs every workflow: _run, the hand-off and runs.log go`. The message names the three `exits.golden` cases.

### Task 7b.32: Root `config` reads move into each domain's config

On `b5fab06` only `command` imports the root `config` package (`git grep -ln '"wisp/config"'`): 17 files take a `*config.Config`, and `loadConfig` (`command/setup.go:375`), `RunInstallHooks`, `RunPurge`, `RunTmuxInit` and `openStore` load it. Tasks 7b.26–7b.29 already pass domain sections inside wispd. This task removes what is left on the CLI side.

**Files:**
- Modify: each of the 17 `command` files that still takes a `*config.Config` and now only builds a request (it stops taking one), or still reads a section itself (it takes that section's type, e.g. `sessionconfig.Section`)
- Create: `command/config_readers_test.go` (`TestRootConfigIsOnlyReadBy`)

**Interfaces:**
- `TestRootConfigIsOnlyReadBy` walks `command`'s AST and allows `config.Load` and `*config.Config` only in `loadConfig`, `RunInstallHooks`, `RunTmuxInit`, `newPicker` (the picker's key binding) and the 7b-5 list of Task 7b.31 (`RunPurge`, `openStore`'s legacy import, `RunSetup`, `RunPrune`, `RunResume`), which 7b-5 empties the same way.

- [ ] **Step 1:** Write the test. **Step 2:** Run it: FAIL, listing today's readers. **Step 3:** Change each reader. **Step 4:** Full suite, deplint and lint: PASS.
- [ ] **Step 5:** Commit: `command reads only the config sections it uses`.

### Task 7b.33: Docs and a rehearsal

**Files:** `README.md` ("Workflows": wispd runs them; Ctrl-C; `wisp workflow show` watches), `lib/domain-orchestration/README.md`, `lib/domain-platform-workflow/README.md`, `apps/wispd/doc.go`.

- [ ] **Step 1:** Write the docs. `grep -rn 'runs.log\|second Ctrl-C parks' README.md lib` prints nothing.
- [ ] **Step 2: The controller copies** the owner's database with `VACUUM INTO`, and copies `~/.config/wisp/config.toml` with its repo paths pointed at scratch clones the controller makes. The implementer gets only the copies.
- [ ] **Step 3: Rehearse** in a private `-L` tmux server: `add`, `rename`, `archive`, `resume`, `migrate` (dry run, then real) and `remove` of a scratch task through wispd; replace the binary while a `remove` is paused, and see it finish in the new wispd; `wisp workflow list --all` shows each.
- [ ] **Step 4:** Commit: `docs: workflows run in wispd`. The PR body says:
  - what changes for you: a second Ctrl-C stops watching; `runs.log` is gone (`wisp workflow show` and `wispd.log` replace it); commands that were handed off say so;
  - runs left unfinished by the old build are finished by wispd when it starts;
  - no migration: rollback is `wisp daemon uninstall`, install the previous build, `wisp install-hooks`. Runs wispd started finish under the old build's `wisp workflow resume`.

---

## 7b-5: The remaining commands and the chores (PR `arch/7b-5-commands-chores`)

### Task 7b.34: Migration 23: `setup_run` gets a qid

**Files:**
- Modify: `lib/gateway/sqlite/schema.go` (`{23, "setup-run-qid", …}`), `schema.sql`, `lib/domain-setup/runs/queries.sql`, `lib/domain-status/status/queries.sql`, `lib/domain-status/notify/queries.sql`, generated code
- Modify: `lib/common/qid/entity.go` (`SetupRun`, named `setup_run`), `lib/domain-setup/runs` (`ID` becomes `qid.Qid`; `Begin`, `SetPane`, `Execute`, `Latest*` take and return it), `status.Change.SetupRunID` becomes `string`
- Test: `lib/gateway/sqlite/store_test.go`, `lib/domain-setup/runs/*_test.go`

**Interfaces:**
- Migration 23 rebuilds `setup_run` with `id TEXT PRIMARY KEY` (`wisp_legacy_qid('setup_run', CAST(id AS TEXT), started_at)`), `display_id`, and `script TEXT` (the commands run, joined by newlines; `NULL` for old rows). It rewrites `status.setup_run_id`, `status_history.setup_run_id` and `pending_notification.setup_run_id` through a temporary map table, and, in each unfinished `add` run's activity outputs, every `setup:<repo>` output's run id. Then `PRAGMA foreign_key_check` must print nothing.

- [ ] **Step 1: Write the failing tests:** `TestMigration23GivesSetupRunsQids` (a database at 22 with three setup runs, a status, a history row and a pending notification pointing at them, and a parked `add` run whose `setup:backend` output names one; after migrating every reference names the same run by its qid); `TestMigration23LeavesNoDanglingReference`; `TestASetupRunsDisplayIDIsShort`.
- [ ] **Step 2:** Run `go test ./lib/gateway/sqlite ./lib/domain-setup/... ./lib/domain-status/... -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement; regenerate.
- [ ] **Step 4:** Run the full suite (`reads.golden` unchanged: setup run ids aren't printed), `sqlc diff`, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `setup runs get qids`.

### Task 7b.35: `resume` and `resume --all` become forward-only workflows

**Files:**
- Modify: `lib/domain-orchestration/resume` (the `resume` workflow: `lock`, `rebuild`, `agents`), `lib/domain-orchestration/restore` (the `restore` workflow: one `rebuild:<task>` activity per restorable task, then `agents`), both forward-only with the pivot at the first activity
- Modify: `lib/domain-agent/harness/claude` (`_watch-agent`'s check: `WatchResumed(pane, sessionID)` run by wispd after typing a resume command)
- Modify: `apps/wispd/internal/api` (`POST /v1/tasks/{ref}/resume`, `POST /v1/restore`), `command/resume.go`, `command/restore.go` (clients; `RunWatchAgent` and `_watch-agent` go), `main.go`
- Test: their packages' tests, `command/resume_e2e_test.go`, `command/restore_e2e_test.go`

**Interfaces:**
- `restore` reads the restorable tasks once, in its plan (ledger line 287). Its `agents` activity starts agents 4 at a time (`agentBatch`) as today.
- `resume` takes the task's lock, so it can't interleave with `archive` (ledger lines 287 and 317); its "worktrees are gone" refusal comes before it waits for a holder.

- [ ] **Step 1: Write the failing tests:** every `resume` and `resume --all` e2e test passes under `WISP_FORBID_STORE=1`; `TestCtrlCDuringResumeAllStopsAfterTheCurrentTask` (the second task isn't rebuilt; running it again rebuilds only that one); `TestResumeAndArchiveOfOneTaskDontInterleave`; `TestAResumedAgentIsWatchedByWispd` (its fallback to a fresh `claude` when the conversation is gone, as `_watch-agent` does).
- [ ] **Step 2:** Run `go test ./lib/domain-orchestration/... ./lib/domain-agent/... ./command -run 'Resume|Restore|Watch' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement. `wisp resume --all` stays something you run.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `resume and resume --all run in wispd and pick up where they stopped`.

### Task 7b.36: `wisp _setup` reports to wispd

**Files:**
- Modify: `command/setup.go` (`RunSetup`'s `--run` path becomes `wisp _setup <setup run qid> <task>/<repo>`: it runs the scripts in the window as `runInWindow` does, after `POST /v1/setup/{id}/started`, then `POST /v1/setup/{id}/finished` with the exit code; `wisp setup` and `wisp setup --wait` post `POST /v1/tasks/{ref}/setup` and read the state), `main.go` (`case "_setup"`; `background` gains it)
- Modify: `lib/domain-setup/runs` (`Started`, `Finished` record `setup.failed` for a non-zero exit), `lib/domain-status/status` (consumes `setup.failed`: the window needs you), `apps/wispd/internal/api` (`setup.go`)
- Modify: `lib/gateway/scripts/scripts.go` (the stdin writer drops only `EPIPE`; ledger line 82)
- Test: `command/setup_e2e_test.go`, `lib/domain-setup/runs/runs_test.go`, `lib/gateway/scripts/scripts_test.go`

**Interfaces:**
- Produces, in `wire`: `type SetupStarted struct{ Pane string; Script []string }`, `type SetupFinished struct{ Exit int; Log string }`.
- With wispd not answering at the start, `_setup` waits as every command does (`daemon(ctx)`) and fails in the window with the log's tail; at the end it retries `finished` for up to 10 s, then spools it as `wire.HookEnvelope{Harness: "wisp", Event: "setup-finished"}`.
- The setup window's command line on screen changes from `wisp setup --run …` to `wisp _setup …`. A setup failure never parks a run (design call 4).

- [ ] **Step 1: Write the failing tests:** every setup e2e test passes with `_setup` under `WISP_FORBID_STORE=1`; `TestAFailedSetupRaisesSetupFailedAndNeedsYou`; `TestSetupFinishedSpoolsWhenWispdIsDown`; `TestASetupFailureDoesntParkTheAdd`; `TestTheStdinWriterReportsAllButEPIPE`; `exits.golden`'s `usage: another worktree's setup run` becomes `$ wisp _setup <qid> P/frontend` with `wisp: setup run <display id> isn't P/frontend's` (the commit names it); `setup: start a run` unchanged.
- [ ] **Step 2:** Run `go test ./command ./lib/domain-setup/... ./lib/gateway/scripts -run 'Setup|Stdin|Exits' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement. `OpenSetupWindow` skips a pane whose agent session is gone, as it did before stage 6 (ledger line 149).
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `setup runs in its window and reports to wispd`.

### Task 7b.37: `prune` asks wispd

**Files:**
- Modify: `command/prune.go` (the candidates come from `GET /v1/prune?older-than=<d>`; each answer posts `POST /v1/tasks/{ref}/archive` or `/remove` through `runThroughWispd` in place of `runWs`), `lib/domain-orchestration/prune` (the candidate query runs in wispd), `apps/wispd/internal/api` (`prune.go`)
- Test: `command/prune_e2e_test.go`

- [ ] **Step 1: Write the failing tests:** every `prune` e2e test passes under `WISP_FORBID_STORE=1`; `TestPruneRunsNoChildWisp` (no `wisp archive` or `wisp remove` process is started); `exits.golden`'s `usage: older-than` unchanged.
- [ ] **Step 2:** Run them. Expected: FAIL. **Step 3:** Implement. wispd never prunes on its own. **Step 4:** Full suite, deplint and lint: PASS.
- [ ] **Step 5:** Commit: `prune asks wispd to archive and remove`.

### Task 7b.38: The chores

**Files:**
- Create: `apps/wispd/internal/chores/{purge,backup,snapshot,history,sweep,config,logs}.go`
- Modify: `apps/wispd/wispd.go` (starts each chore), `lib/domain-status/status` (`Retention = 7 * 24 * time.Hour`), `command/store.go` (the daily backup goes), `command/purge.go` (`_purge` goes; `startPurge`'s callers go: `tmux-init` and `remove`'s `purge` activity now ask wispd, or are wispd), `command/restore.go` (`RunSnapshot` posts `POST /v1/snapshot` with its session, spooling on a miss), `command/status.go` (`RunTmuxInit` opens no store and starts no purge), `main.go`
- Test: `apps/wispd/internal/chores/*_test.go`, `command/tmux_init_test.go`

**Interfaces:**
- Produces, in `chores`:
  ```go
  type Chore struct {
      Name  string
      Every time.Duration
      AtStart bool
      Run   func(ctx context.Context) error
  }
  // Schedule runs each chore on its own timer, one run at a time, logging
  // its errors once per new error; Poke runs one soon (the purge after a remove).
  func Schedule(ctx context.Context, cs []Chore, now func() time.Time, logf func(string, ...any)) *Scheduler
  func (s *Scheduler) Poke(name string)
  ```
- The chores and their times are Decision 38's table. Config reload: a changed `config.toml` that fails to decode keeps the old config, logs once, and is shown by `wisp doctor` until it decodes.
- Log rotation: past 10 MB, copy `wispd.log` to `wispd.log.1` and truncate it, so launchd's open file stays valid.

- [ ] **Step 1: Write the failing tests** (a fake clock for each):
  - `TestTrashIsPurgedAfterARemoveAndHourly`.
  - `TestTheDailyBackupIsTakenOncePerDay`.
  - `TestSnapshotsAreDebouncedPerSession` (five posts in 100 ms: one capture).
  - `TestStatusHistoryIsKeptSevenDays`.
  - `TestEndedRunsAreSweptHourly`.
  - `TestABadConfigKeepsTheOldOne`, `TestAGoodConfigIsPickedUp`.
  - `TestTheLogIsRotatedPastTenMegabytes`.
  - `TestTmuxInitOpensNoStore` under `WISP_FORBID_STORE=1`.
- [ ] **Step 2:** Run `go test ./apps/wispd/... ./command -run 'Purge|Backup|Snapshot|History|Swept|Config|Rotated|TmuxInit' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement. `git grep -n '"_purge"\|"_watch-agent"\|"_notify"' -- '*.go'` prints nothing.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `wispd runs the chores: purge, backups, snapshots, pruning, sweeps, config reload, log rotation`.

### Task 7b.39: The last store openers; `wisp doctor` complete

**Files:**
- Modify: `command/import.go` (`POST /v1/import`), `command/status.go` (`RunExplain` reads `GET /v1/explain/{ref}`), `command/task_skills.go` (`linkEveryTaskSkills`, which install-hooks calls, reads the tasks through wispd; F16), `command/db.go` (Decision 2's restore through wispd, below), `command/store.go` (`openStore` and `quietStore` go; the legacy import runs in wispd's `compose.Open`), `main_store_test.go` (the list is empty)
- Modify: `apps/wispd/internal/api` (`import.go`, `explain.go`, `db.go`, `doctor.go`), `lib/wire/doctor.go` (`Consumers`, `Config`)
- Test: `command/db_test.go`, `command/doctor_test.go`, `main_store_test.go`

**Interfaces:**
- `wisp db restore [backup]`: with wispd answering, posts `POST /v1/db/restore`; wispd refuses with `conflict: a run is executing: <display id>` while one is, otherwise closes the store, calls `sqlite.Restore`, answers, and exits 75 so launchd starts it on the restored file. With wispd not answering (a database too damaged to open), the CLI takes `wispd.lock` itself, so no wispd starts meanwhile, restores in-process as today, and releases it. The printed lines don't change.
- `wisp doctor` adds: `consumer <name> failing since <time>: <error>` per failing consumer, and `config.toml: <error> (the previous config is in use)`. Exit 1 when either is present.

- [ ] **Step 1: Write the failing tests:** `TestOnlyWispdOpensTheStore` with an empty list; `TestDBRestoreThroughWispd`; `TestDBRestoreWhileARunExecutesIsRefused`; `TestDBRestoreWithWispdDownHoldsItsLock`; `TestDoctorReportsAFailingConsumer`; `TestDoctorReportsABadConfig`; `TestExplainReadsThroughWispd`; `exits.golden`'s `refused: db restore`, `refused: import`, `not found: explain` unchanged.
- [ ] **Step 2:** Run `go test . ./command ./apps/wispd/... -run 'OnlyWispd|DBRestore|Doctor|Explain|Import|Exits' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement. `git grep -n 'sqlite.Open\b\|sqlite.OpenCurrent' -- '*.go' ':!*_test.go' ':!apps/wispd' ':!lib/gateway/sqlite'` prints nothing.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `wispd is the database's only writer`.

### Task 7b.40: `!` commands are yours (gated)

**The gate.** Before any code, the controller asks the owner to run the check (Question 2) and records the answer in the ledger:
1. In a throwaway folder, with a project `.claude/settings.json` whose `PreToolUse` (matcher `*`), `PostToolUse` and `PermissionRequest` hooks each append their event name and `tool_name` to `/tmp/bang.log`, start Claude Code.
2. Type `!echo from-the-user`. Then ask Claude to run `echo from-the-agent`.
3. Expected for the gate to pass: `/tmp/bang.log` has a `PreToolUse Bash` line for the agent's call and no line for the `!` command.

If a `!` command does fire `PreToolUse`, this task stops here: no code, and the PR body says `! commands can't be told apart from an agent's tool calls by hooks; a command typed with ! is still treated as the agent's`.

**Files** (only if the gate passes):
- Create: `lib/domain-agent/turn/calls.go` (calls in flight per conversation)
- Modify: `apps/wispd/internal/api/router.go` (a `Bash` `PreToolUse` records a call in flight; its `PostToolUse` ends it; `run_in_background: true` keeps the conversation's calls "in flight" until `SessionEnd`), `apps/wispd/internal/hooks/apply.go` (`PermissionRequest` marks the call in flight as approved), `lib/domain-agent/caller/decide.go` (`Lookups.CallsInFlight`)
- Test: `lib/domain-agent/caller/decide_test.go`, `lib/domain-agent/turn/calls_test.go`, `apps/wispd/internal/api/bang_test.go`

**Interfaces:**
```go
// InFlight is what wispd knows of a conversation's Bash calls now.
type InFlight struct {
    Calls      int  // PreToolUse seen, PostToolUse not, within the call's timeout
    Approved   bool // the newest call in flight had a permission prompt you answered
    Background bool // a background Bash call ran in this conversation
}
func CallsInFlight(q sqlite.Tx, agentID string, now time.Time) (InFlight, error)
```
In `Decide`, after the agent is found: when `!Background` and (`Calls == 0` or `Approved`), the caller is the user, with the pane's task as you have it. Otherwise, an agent as before.

- [ ] **Step 1: Write the failing tests** (recorded hook payloads; no real Claude):
  - `TestABangCommandIsTheUsers`: no `Bash` call in flight; a `wisp` call from the agent's process tree is `user`.
  - `TestAToolCallIsTheAgents`: a `PreToolUse Bash` recorded and no `PostToolUse`.
  - `TestAnApprovedToolCallIsTheUsers`.
  - `TestABackgroundCallKeepsTheConversationTheAgents` until `SessionEnd`.
  - `TestACallInFlightPastItsTimeoutEnds`.
  - `TestSpooledPreToolUseIsAppliedBeforeWispdServes` (wispd down when the call began).
- [ ] **Step 2:** Run `go test ./lib/domain-agent/... ./apps/wispd/... -run 'Bang|ToolCall|Approved|Background|PastItsTimeout|SpooledPreToolUse' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `a command you type with ! in Claude is yours`.

### Task 7b.41: Docs and a rehearsal

**Files:** `README.md` ("Daemon": the chores, `wisp doctor`; "Setup": `_setup`; "Agents": `!` commands, if 7b.40 landed), `apps/wispd/doc.go`, `lib/domain-setup/README.md`, `lib/domain-orchestration/README.md` (ledger lines 96 item 3, 139 item 9, 186), `lib/gateway/scripts` package comment (a deadline kills the script's shell only; its children may outlive it, ledger line 188).

- [ ] **Step 1:** Write the docs.
- [ ] **Step 2: The controller copies** the owner's database with `VACUUM INTO`, and the config as in 7b.33.
- [ ] **Step 3: Rehearse:** wispd migrates the copy to 23 (`PRAGMA foreign_key_check` prints nothing; `wisp list --all --json` unchanged); `wisp resume --all` in a private `-L` tmux server rebuilds every restorable task; a scratch `add` runs its setup through `_setup`; `wisp doctor` says `all good`; no process but wispd has `wisp.db` open (`lsof` on the copy's path).
- [ ] **Step 4:** Commit: `docs: wispd runs everything`. The PR body says:
  - finish or close any setup window before installing: one started by the old build runs `wisp setup --run`, which is gone;
  - what changes for you: `wisp explain` keeps 7 days; `wisp doctor` reports consumers and config errors; `!` commands are yours (or why not);
  - after installing: `wisp daemon status`, `wisp doctor`;
  - rollback: `wisp daemon uninstall`, install the previous build, `wisp db restore ~/.local/state/wisp/backups/wisp-before-23.db`, `wisp install-hooks`.

---

## Where the brief and the code differ

- `hooks/install` is already a policy rule (`policy.yaml`, called from `command/hooks.go:48`). Only `daemon/install` moves (Task 7b.13).
- "The CLI sends its environment, with secret-named variables dropped": stage 6's ruling Q9 (`run.Storable`, `run.ResumeEnv`) drops them only from what is stored, and scripts get them from the caller. Decision 30 keeps the ruling.
- `CLAUDECODE` is read in three places besides `isAgent`: `pick.go` unsets it, `keepAgentOut` and the jump binding strip it from what tmux runs. Those stay (Task 7b.10).
- Only `command` imports the root `config` package; there are no root `config` reads in domains to move. Task 7b.32 narrows `command`'s own reads.
- `wisp resume --all` isn't run by anything today, so it stays manual (Decision 35).
- The brief makes 7b-4 the single-writer end state, but puts `resume`, `setup`, `prune` and the chores, which all write, in 7b-5. Decision 3: 7b-4 adds `TestOnlyWispdOpensTheStore` with a list of those callers, and 7b-5 empties it.
- The `!` gate can't be an automated test: tests may not run real Claude. It is a check the owner runs, then recorded payloads (Task 7b.40).

## Appendix: the stage-6 ledger, 7a's "Left for 7b", and design call 4

Each item placed in a task is part of that task: its test goes in that task's Step 1. "Won't do" says why. Line numbers are the ledger's (`progress.md`).

| Line | Item | Where |
|---|---|---|
| 52 | `RequestCancel` should refuse a parked run | 7b.25: the cancel endpoint sends a parked run to `CancelParked`; `RequestCancel` on one is `conflict` |
| 54 | the pivot has no time limit | Won't do: stage 6's ruling stands; a hung pivot now shows in `wisp doctor` as a long `running` run |
| 55 | drain signals at the start of `between` | 7b.23 |
| 56 | a failed best-effort row's `Undo` | 7b.23: undo skips it; `Def.Undo`'s comment says so |
| 58 | `CancelParked` on an interrupted undoing run; `Abandon` overwrites the error | 7b.25 |
| 59 | 9 shadowed `err`; 11 an unchecked activity's `Undo` comment | 7b.23 |
| 59 | 10 no epoch-checked write before a non-local `Undo` | Won't do: one wispd (`wispd.lock`) executes every run from 7b-4 |
| 64 | SIGTERM while `resumeInChild` waits | Won't do: `resumeInChild` goes (7b.31) |
| 65 | 2, 4, 6, 7: `resumeInChild`, `TestRunSelfAttached…`, `ShowMessageUntilKey`, a second `Open` | Won't do: deleted in 7b.31 |
| 65 | 3 `runScope` swallows `ParseID`'s error | 7b.24 |
| 65 | 5 `self`'s empty start time | 7b.23 |
| 65 | 8 `wantSteps` in `TestAResumedRunKeepsItsCaller` | 7b.24: `TestAResumedRunActsAsItsCaller` replaces it |
| 65 | 9 `_test-run` in production `main.go` | 7b.31: it stays in the test build only (`-tags wisptest`) |
| 69 | data race in `TestRemovingOneRepoOfATaskLeavesTheOthersServersRunning` | 7b.27: cleanup waits on `exited`; `go test -race` of it passes |
| 74 | flake in `TestAnAgentsAddDoesntBringBackATaskArchivedMeanwhile` | 7b.26, with line 139 item 11 |
| 82 | the stdin writer drops every error | 7b.36 |
| 82 | `group_test.go:174`'s sleep isn't redirected | 7b.36 |
| 87 | the `refuse_agent` guard misses direct `CheckActor` calls | 7b.13 |
| 88 | completion flags by subcommand | 7b.7 |
| 89 | a sentinel env value absent from `printRun`/`printRuns` | 7b.1 (`TestRunOfLeavesOutInputAndEnv`, and the printers) |
| 90 | 4 `show` runs `ps` twice per tick | 7b.5: wispd reads owners once per request |
| 90 | 5 the redraw miscounts wrapped lines | 7b.25: the watch prints lines, no redraw |
| 90 | 6 `list --all` with no runs says "No unfinished runs." | 7b.5 |
| 90 | cancel of a live undoing run exits 1; "cut short before it was cancelled" | 7b.25: cancel watches the run to its end |
| 96 | 1 the picker hint is cut at 80 columns | 7b.5 |
| 96 | 3 orchestration README and `TestRunRow`'s comment | 7b.41 |
| 96 | 4 a sessionless task whose only signal is a run is hidden; 6 `runLine` doesn't flatten a reason | Won't do in 7b: each changes `list` or `info` output, which 7b keeps byte for byte. Stage 8 |
| 96 | 5 `ps` errors not reported under `-v`; 7 one `ps` for all owners | 7b.4 |
| 119 | stage-6 plan text | Won't do: a stage-6 doc edit, not code |
| 124 | 3 `ListWindows` prints a line | Won't do: intended |
| 124 | 6 export the repo-window prefix rule | 7b.26 (`session.Layout`) |
| 124 | 8 `TestUncheckoutRefusesAChangedWorktree`; `<-executed` timeout | 7b.26 |
| 124 | 9 `Begin.LockKey` duplicates `TaskID` | 7b.23 |
| 134 | the windows probe after a crash; probes drop tmux's error; half-written settings and brief | 7b.26: probes check `Layout`'s names, return tmux errors as unknown; writes go to a temp file and rename |
| 134 | `SetAddedArchivedIn`'s doc | 7b.26 |
| 134, 149 | resume's undo doesn't re-archive; nothing undoes `task_resumed` | Won't do: stage 6's plan chose it |
| 139 | 1 no e2e for `meetAddOfName`; 4 two adds of one name may flake | 7b.29 (`TestTwoClientsRacingOneTaskThroughWispd`) |
| 139 | 2, 3, 5, 6, 10, 11 | 7b.26 |
| 139 | 7 `ResumeSession` reads `add.Input` | 7b.27 (`resume.Rebuild` takes its arguments) |
| 139 | 8 `about` skips the task lock | Won't do: it writes one column, and stage 6 kept it (Decision 29) |
| 139 | 9 `doc.go` and commit references | 7b.41 |
| 149 | `Resumed` recorded for another add's resume; `Kept && Archived` assertion; `relinkSkills` errors | 7b.26 |
| 149 | `OpenSetupWindow`'s agent-gone skip | 7b.36 |
| 149 | the die failpoint has no unit test | 7b.23 |
| 149 | a crash between the windows' resume and storing its output | Won't do: wispd resumes the run, and the probe sees the windows |
| 173 | `task.Delete` is dead; `DeleteRecords`' text; `RemoveFolder` returns early; `TestGone` as root; `TestParseCwdsOfAProcess`' lost assertion | 7b.27 |
| 182 | the "removed" line before the commit, unpinned | 7b.27: the watch test pins the lines in order |
| 183, 223, 281 | `session.Tagged` swallows tmux errors; `Forgotten` on a git error | 7b.27: `Tagged` returns the error; probes treat it as unknown |
| 184 | `sayEach` copy | 7b.27 |
| 185 | two refusal tests | 7b.23: `errs.CodeOf` |
| 186 | the folder probe in the README | 7b.41 |
| 187 | best-effort steps turn a refusal into a warning | Won't do: safe, recorded |
| 188 | a deadline kills only the shell | 7b.41: documented |
| 189 | `DeleteRecords`' conflict text | Won't do: shows only in park reasons |
| 205 | the hand-off when no session is tagged | 7b.27: switch away only when the session runs |
| 206 | `RunRemove` repeats `startRun` | Won't do: both go (7b.27, 7b.31) |
| 207 | `TestEveryRemoveStepChecksThePolicy` proves only no-caller | 7b.27: each step's key |
| 208 | skills relinked when a kept task's remove is finished later | 7b.27 |
| 209 | stage-6 Decision 19's table | Won't do: a stage-6 doc edit |
| 219 | `trash.EntriesOf` can match an ambiguous label | Won't do: bounded by the port block; the purge chore (7b.38) narrows it to an hour |
| 220 | "windows are open again" when stop never closed them | 7b.27 |
| 221 | two quick Ctrl-Cs print the wrong line | Won't do: the second Ctrl-C now stops watching (7b.25) |
| 222 | add's `discardInto` when `trash.Trash` refuses | 7b.26 |
| 223 | `failed()` returns a `cancelRequested` error unrecorded | 7b.23 |
| 230 | the settings probe skips the skills link | 7b.26 |
| 231 | an empty `tasks/<name>` after a failed move; 232 the relative gitdir move back | 7b.29 |
| 255 | `handOffMigrate` differs | Won't do: it goes (7b.29) |
| 256 | the lock wait proven by a sleep | 7b.29 |
| 259 | `undoable` ignores a failed stop | 7b.29; the plan bullet won't do (doc) |
| 267 | a second Ctrl-C untested; cancel waits on the migrate lock; `members[0]` | 7b.25 and 7b.29 |
| 287, 317 | the window between stop's `Archived` check and `session.Stop`; `resume --all` reads twice; `goneWorktrees` order | 7b.35 |
| 287 | M3's reorder has no test that failed first | 7b.35: `TestResumeAndArchiveOfOneTaskDontInterleave` |
| 298 | an undo's `MoveFolder` skips `otherDisk` | Won't do: an undo moves within one disk |
| 305 | `finishUndo` reopens the db | Won't do: it goes (7b.31) |
| 305 | the migrate dry run doesn't say an undo finishes first | 7b.29 |
| 305 | E3's test is in `pick/model_test.go` | 7b.5 |
| 312 | CARRY: add's undo runs teardown when setup had started | 7b.26 (Decision 34) |

7a's "Left for 7b":

| Item | Where |
|---|---|
| hook, router and command endpoints | 7b.18, 7b.21, 7b.23–7b.30 |
| the spool fallback and the applier | 7b.18, 7b.19 |
| the kick from clients | 7b.2 |
| the caller's actor ("no 7b endpoint may authorize on 7a's evidence alone") | 7b.10, 7b.12: every handler reads the edge's actor |
| `agent.token_hash`, `wisp agent <harness> --`, `SessionStart`, tokens to `domain-agent/caller` | 7b.9, 7b.11, 7b.12 |
| the `daemon install` refusal into the policy file | 7b.13 |
| log rotation | 7b.38 |
| `wispd.json` | Won't do: `/v1/version` and `wisp doctor` answer what it would hold |
| idle exit | Won't do: wispd is required and runs chores, so it stays up |

Design call 4 (setup stays in its window and runs `wisp _setup`, a client): Task 7b.36.

The ledger's workspace can be deleted once this plan is merged (ledger line 325).

## The owner's answers (2026-12-12)

1. **Installing 7b-1:** the controller asks before it, as Decision 43 says.
2. **The `!` gate:** the owner runs it before Task 7b.40 starts; the controller gives the steps and records the result.
3. **A conversation that ran a background Bash call stays the agent's until it ends:** yes.
4. **Decision 40's visible changes:** accepted, all of them.
5. **Runs wispd resumes on its own have no secret-named variables:** accepted.
6. **Hooks dropped between installing 7b-2 and wispd restarting:** accepted.

Execution: subagent-driven, as in stage 6.
