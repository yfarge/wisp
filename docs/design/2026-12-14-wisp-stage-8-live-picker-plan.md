# wisp stage 8: the picker on watch

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** wispd serves `GET /v1/watch`: a full snapshot of every task's `Item`, tagged with wispd's epoch and a sequence number, then whole-row changes as they happen. The picker reads the stream and stops polling. A watcher that falls behind is told to start over from a fresh snapshot. The picker rides a wispd restart without losing its rows or its selection, and shows a `config.toml` that wispd couldn't reload.

**Architecture:** Two PRs, each merged and installed before the next.
- **8-1, wispd serves the watch** (Tasks 8.1–8.4): wire frames and `client.WatchTasks`; a hub in wispd that reads every task again (`Gather`, then `Assemble`) when something changes and sends each watcher the rows that differ; the routes and chores that tell the hub something changed; `GET /v1/watch`. The picker still polls; nothing you see changes.
- **8-2, the picker on watch** (Tasks 8.5–8.7): the picker's model takes a feed instead of a loader, redraws on its own 1 s clock, keeps its selection by task id, and shows wispd's problems and a bad `config.toml`; `wisp pick` streams, reconnects and restarts on another build. Polling goes.

**Tech Stack:** Go 1.26, `net/http` over the Unix socket, newline-delimited JSON (as `GET /v1/runs/{id}?watch`), Bubble Tea, the sandbox (`command/sandbox_test.go`: a private `-L` tmux server and git in a temp folder), `testDaemon`, `launchdtest.Fake`, `tools/deplint`.

**Spec:** `docs/design/2026-12-09-wisp-layered-architecture-design.md`: "Reading: one composer" (no partial gather; one `Item` every UI renders), "The daemon" (the Watch, Reads and Upgrades lines), "Config" (a rejected reload is reported in `wisp doctor` and the picker), and stage 8 in "Getting there, in stages". Research: `docs/research/2026-12-10-daemon-and-clients.md`, "The picker's subscription". The previous plan is `2026-12-12-wisp-stage-7b-daemon-plan.md`, whose shape this one follows; its Decision 8 left the watch and the picker's config report to this stage.

**Starts after:** stage 7b, merged (`fb5559ed`, `Merge pull request #11 from yfarge/arch/7b-5-commands-chores`) and installed. Branches, each from `origin/main` after the previous one merges: `arch/8-1-watch`, `arch/8-2-picker-watch`. A parallel branch, `pick/split-families`, changes how `pick.nest` places rows; 8-2 starts after it merges (Question 5). Paths are from the repo root. The repo has no `CLAUDE.md` or `AGENTS.md`.

## What was measured

| Piece | On `fb5559ed` |
|---|---|
| The picker's loop | `pick.Options.Load` is `pickerLoad` (`command/pick.go`): `GET /v1/tasks`, the first with no cap, then within `pickerBudget` (1 s). `reloadSoon` ticks every 1 s; each tick checks `Restart` (the binary on disk changed, or the last reply's `Wisp-Build` differs), then reloads. An action's `doneMsg` and `startedMsg` reload at once; `reset` (F12, `prefix + s`) reloads. |
| Its errors | A failed reload keeps the rows and toasts `reload: <err>` (4 s, renewed each second while it fails). `ErrDown` kicks launchd through `kickQuietly` (2 s apart) and reads `reload: wispd isn't answering`. |
| Its clock | Ages (`ago`: now, 5m, 3h, 2d), `☾` dormant, `waiting 3m`, `idle 33h`, `ready to remove … · 2d` and the toast's 4 s are drawn with `Options.Now`; the 1 s reload is what redraws them. |
| Its selection | `Model.sel` is the selected row's `Item.Session`; `SetItems` keeps it by that name. `nextWaiting` and `reset` (`From`) set it by session. |
| The right pane | Each `AgentRow` carries `Reason`, `Title`, `Recap`, `RecapAt`, `LastPrompt`, `LastReply` (uncapped: the last assistant text). Nothing else is read for it. |
| What an Item reads | `view.Composer.Gather`: one read-only transaction (tasks, members, worktrees, sessions, ports, setup runs, panes with status, conversations, unfinished workflow runs); `ps` per run owner; tmux once (`session.Running`); per worktree a stat, its branch, its layout, the setup lock and lockfile hashes (3 s cache); last commits for tasks not running (5 min cache). `Assemble(f, now)` uses `now` only for `Dormant`. |
| How wispd hears of a change | `disp.Wake` after its own commits: hook applies (`hooks.Deps.Wake`), the API's writes (`about`, `agents`, `setup`, `start`), the runner's checkpoints, the status chore (every pass, 5 s), the notify chore (when it requests a note). The consumers' own writes (`status/setup` making a failed setup need you, `status/notify` scheduling a note) wake nothing. tmux's window and pane hooks post `POST /v1/snapshot` (`wisp snapshot`). The config chore reloads within 2 s; `Reload.Error()` is the last error. Nothing tells wispd that a session was killed with tmux, a branch checked out, a worktree folder deleted, a setup lock released, a lockfile edited, or a task turned dormant. |
| Streams | `GET /v1/runs/{id}?watch`: NDJSON, headers flushed at once, `client.Watch` with `DisableKeepAlives` and `ResponseHeaderTimeout: CommandBudget`; EOF before the end is `ErrCutShort`. The server's request contexts derive from `serveCtx`, so streams end when wispd stops serving. |
| Epoch | None for wispd. `wire.Version` has `PID` and `Started`. (`workflow_run.epoch` is the run's claim counter, unrelated.) |
| Layering | `pick` may import `domain-orchestration` and `domain-status` (legacy rule). `apps/picker` is an empty package allowed only `wire`, `client`, `common/*`. |
| Carried in | 7b Decision 8: "Stage 8 replaces polling with `GET /v1/watch`. The picker doesn't report a `config.toml` that wispd's config chore couldn't reload: that waits for stage 8 too." 7b appendix, ledger line 96 items 4 and 6 (`wisp list` hides a sessionless task whose only signal is a run; `runLine` doesn't flatten a reason): "Stage 8" (Question 7). |

## Decisions

### How wispd makes changes

1. **wispd reads every task again and diffs; it never rebuilds one row.** The spec rules it: "There is no partial gather. Any cache … lives inside `Gather`, so every UI sees the same staleness." A read is `Composer.Gather` then `view.Assemble(f, now)`, the same as `GET /v1/tasks`, with wispd's one `Composer`. The hub compares each task's row, by its JSON, with what it last sent, and sends only the rows that differ. Rejected: mapping each trigger to the tasks it touches (the research note's plan). Most of an `Item` comes from tmux, git and files, which raise no event, and the mapping would be a second copy of what `Gather` knows.
2. **What makes the hub read** (the hub's `Poke`):
   - wispd's `Wake`, which already follows its commits: every place that calls `disp.Wake` calls a `wake` that also pokes the hub (Task 8.3).
   - a consumer pass that handled an event: `consumer.Dispatcher.AfterHandled(f)`, so a failed setup's needs-you reaches the picker at once.
   - `POST /v1/snapshot`, which tmux's window and pane hooks send: windows came, went or were renamed.
   - the config chore, after each read of a changed `config.toml`, good or bad.
   - a timer, every 2 s while anyone watches (Question 1): what raises nothing (a session killed with tmux, a branch, a deleted folder, setup's lock, a lockfile, a task turning dormant). With nobody watching, the hub reads nothing.
3. **Bursts read once.** A read starts 100 ms after the first poke since the last read began, and at least 250 ms after the last one began; pokes meanwhile join it; a poke during a read asks for one more after it. One read at a time. So a burst of hooks costs one or two reads, and the hub reads at most four times a second. Today the picker costs one read a second while it is open, which is always (Question 2).
4. **The cost.** A read is what a picker reload is today, which 7b measured as acceptable at once a second. The hub logs a read that takes over 500 ms, at most once a minute: `watch: reading the tasks took <d>`. Task 8.4 records a read's time on a 30-task sandbox in the PR body. **Measured (Task 8.4):** a sandbox of 30 tasks of two worktrees each (60 repos), 10 running with two panes (a window per repo) and 20 with no session, no agents, `WISP_TEST_CHORES=manual`; 100 `GET /v1/tasks` with `curl --unix-socket` against its wispd (the hub's read, `Gather` then `Assemble`, plus the HTTP and JSON of a 41 KB reply): median 6.7 ms, 95th percentile 7.3 ms (a second 100: 6.5 ms and 7.0 ms). At four reads a second, the most the hub does, that is about 28 ms in each second. Apple M5, Go 1.27, tmux 3.8, a test build.

### Time

5. **Ages are the picker's.** `Item` holds times, never ages. The picker redraws every 1 s on its own clock (a `tickMsg`, no I/O): ages, `waiting`, `idle`, `ready to remove … · <age>`, and the toast's 4 s.
6. **Time-based states are wispd's.** `Dormant` is the only field `Assemble` takes from `now`; the hub's 2 s timer reads it again, so a task turns dormant on the picker within 2 s of crossing `task.DormantAfter`. Statuses that change with time come from the status chore, whose writes wake the hub. No other timer is needed.

### The stream

7. **Frames.** `GET /v1/watch` answers `200` with `Content-Type: application/x-ndjson`, flushes the headers at once, then writes one `wire.WatchFrame` per line:
   - **snapshot**: every task's row in `Assemble`'s order, the config's error and the last read's error. Always the first frame. Its `seq` is the last change it includes.
   - **change**: the rows that are new or changed, the ids that are gone, every id in `Assemble`'s order, and the config's or read's error when either changed. `seq` is one more than the frame before. The order travels with each change, so the picker never sorts: sorting is `Assemble`'s rule (anti-goal: a rule in two places).
   - **start over**: why (`fell behind`). The stream ends after it.
   - **stopping**: why wispd stops (as its log says it). The stream ends after it.
   - **heartbeat**: no payload, sent after 15 s without a frame (`wire.WatchHeartbeat`).
8. **Epoch and seq.** The epoch is new each time wispd starts: 16 hex characters from `crypto/rand`, made in `wispd.Run`. `seq` counts the hub's change frames from 0 within an epoch, shared by every watcher. A client that sees a change whose epoch isn't its snapshot's, or whose seq isn't the last one plus one, starts over. There is no resuming from a seq (research note): a new stream always begins with a snapshot.
9. **A new watcher's snapshot comes from a read that began after it asked.** It never gets rows older than its own request.
10. **Back-pressure.** Each watcher has a queue of 64 frames. The hub never waits on a watcher. When one's queue is full, the hub drops its queue, puts a start-over frame in it, and sends it nothing more; its stream ends after that frame and the client reconnects. Rejected: replacing the queue with a fresh snapshot in the same stream: reconnecting is the path a restart already takes, so there is one way to recover, as the research note has it.
11. **Stopping.** When wispd stops (`ctx` ended, executable changed, `POST /v1/restart`), the hub sends every watcher a stopping frame after `release` and before the server stops serving, so runs released meanwhile still reach the picker. A crash sends nothing: the client sees the stream end.
12. **Reads are open.** `GET /v1/watch` goes through the edge like every read and refuses nobody. (The picker itself still refuses agents, client-side, as `picker/open`.)
13. **A failed read keeps the rows.** The hub keeps the last rows and puts the error in its state (`Error`), which goes out as a change; the next read that succeeds clears it, even when no row changed.
14. **The config's error is part of the state** (`Config`): `Reload.Error()`, read with each read, so the picker reports it (spec, "Config"; 7b Decision 8).

### The client and the picker

15. **`client.WatchTasks`** reads the stream, keeps the task list, and calls back with the whole list, in order, after the snapshot and after each change. It returns when the stream ends: `ErrCutShort` (it ended with no stopping frame), `*StoppingError` (wispd said it stops), `ErrStartOver` (told to, or a frame out of order, or a change naming an id it doesn't know), `ErrSilent` (no frame for 45 s, three heartbeats), `ErrDown`, `*SkewError` (426), `*wire.Error`, or `ctx`'s error. Each but the last three wraps `ErrUnavailable`.
16. **The agent text stays in the `Item`.** The right pane's reason, title, recap and last exchange arrive as part of their task's row. Rejected: a second stream for agent text. A row is a few kilobytes on a local socket, and the only cost is resending an agent's last reply when its status changes. YAGNI.
17. **The picker's feed.** `wisp pick` runs `pickerFeed` beside the program. It calls `WatchTasks`, turns each list into `[]view.Item` (`itemsOf`), and hands the model a `pick.Feed` through a one-slot mailbox that keeps only the latest, so a slow model never makes the hub start the picker over.
   - **Reconnect.** After any end but a skew or another build, it calls `WatchTasks` again: at once, then after 100 ms, doubling to 2 s, back to at once after a snapshot. On `ErrDown` it kicks launchd quietly (`kickQuietly`, 2 s apart), as the reload did.
   - **No flicker.** The rows stay as they are until the next snapshot replaces them. For 2 s after a stream ends the picker says nothing; past that, until a snapshot comes, its bottom line says `wispd is restarting; trying again` after a stopping frame, `wispd isn't answering; trying again` after `ErrDown`, and `wispd: <err>` otherwise. A list whose `Error` is set (wispd's read failed, Decision 13) comes with `wispd: <Error>` as its problem, at once.
   - **Another build.** A reply whose `Wisp-Build` isn't the picker's, or a 426, makes the feed send `Restart` and stop. The model quits once nothing is in flight, and `RunPick` runs the wisp on disk in its place, as today. The binary-on-disk check moves to the 1 s tick.
18. **The model takes a feed, not a loader.** `Options.Load` goes; `Options.Feed` comes. Nothing in the model calls wispd: not `Init`, not an action's end, not `reset` (F12). An action's result reaches the rows when wispd's change does, a moment after its commit.
19. **The selection is kept by task id.** `row.id()` is `Item.ID`, not `Item.Session`; `reset` maps `From`'s session to its row's id; `nextWaiting` selects by id. A task renamed while selected stays selected (Question 4).
20. **Before the first list, the list is blank.** `Model.loaded` is false until a feed brings a list (or `SetItems` is called); until then the list shows no "No tasks yet" line and the detail pane is empty.
21. **Only the picker watches.** `wisp list` stays one read; there is no `wisp list --watch`. The status line keeps `GET /v1/queue` (a process per tmux redraw), and `wisp setup --wait` keeps its 1 s read of one worktree. YAGNI.
22. **The picker stays in `pick`.** It still imports `view` and `status`, as the legacy rule allows. Moving it to `apps/picker` (only `wire`, `client`, `common/*`) means rendering from `wire.Task` and moving the status glyphs and section names it computes into the `Item`: a stage of its own, after `pick/split-families` (Question 6).

### Tests

23. **Timing is tested on fake clocks; the rest against a scratch wispd.**
    - The hub takes a `taskwatch.Clock` and the feed a `client.Clock`; their tests advance fake ones, and no test sleeps to prove a debounce or a grace.
    - Pushes are proved end to end against a wispd the test starts (`testDaemon`, or the sandbox's with its private `-L` tmux server), run with `WISP_TEST_CHORES=manual`, which turns the hub's timer off too: only a poke can deliver the change. The timer is proved once, with the status chore off.
    - Agents are recorded hook payloads in `testdata`; no test runs claude, launchd or the default tmux server, or reads the owner's state.

### Visible changes

Each is pinned by a named test. The owner approves them (Question 3).

24.
    - The picker's rows change within about a quarter second of a change wispd records (a hook, a command, a run's step, the status check), not at the next 1 s reload. (`TestAnOutcomeChangeReachesThePickerWithoutATimer`)
    - A change wispd hears nothing of (a session you kill with tmux, a branch you check out, a worktree folder you delete, setup's lock, a lockfile, a task turning dormant) shows within 2 s, not 1 s (Question 1). (`TestAKilledSessionShowsWithinTheTimer`)
    - `prefix + s` shows the picker's rows at once: it no longer waits for a read first. (`TestOpeningThePickerAsksWispdNothing`)
    - A failed read reads `wispd: <err>` in the bottom line, where it read `reload: <err>`; it stays until a read succeeds, and the rows stay. (`TestAProblemStaysUntilTheNextListAndKeepsTheRows`)
    - With wispd down or restarting, the picker says nothing for 2 s, then `wispd isn't answering; trying again` or `wispd is restarting; trying again`, where it said `reload: wispd isn't answering` each second. (`TestThePickerRidesAWispdRestart`, `TestPickerShowsWispdDownAndKeepsItsRows`)
    - A `config.toml` that wispd couldn't reload shows above the list, in the warning colour: `config.toml: <err> (wispd's chores keep the previous one; commands fail until it's fixed)`, `wisp doctor`'s words, cut to the list's width (Question 3). (`TestAConfigErrorShowsAboveTheList`, `TestABadConfigReachesThePicker`)
    - A task renamed while selected stays selected (Decision 19). (`TestTheSelectionFollowsARenamedTask`)
    - When the picker starts, its list is blank until wispd's snapshot arrives, rather than "No tasks yet." (`TestNothingShowsUntilTheFirstList`)
    - After `a`, `x`, `s` or `c`, the row changes when wispd's change arrives, which can be a moment after the toast says the action finished.

### Design differences, recorded

25.
    - The stopping and heartbeat frames, and the order in each change, are not in the spec's Watch line; the research note has the first two.
    - The picker stays in `pick`, not `apps/picker` (Decision 22).
    - The design's "the picker stops polling" holds; wispd reads on a 2 s timer while watched (Decision 2), since `Gather` reads tmux, git and files that raise no event.

### Shipping

26. **No migration.** Rollback is installing the previous build. A picker of 8-2 reaching a wispd without `/v1/watch` (a rollback of 8-1 alone) gets `not_found`, shows `wispd: <message>` and keeps trying; installing 8-2's build again ends it.
27. **Installing 8-2** replaces the picker's binary: the running picker sees it on its tick and restarts into the new build. No `install-hooks` is needed for either PR: the hook list, the skill and the plist don't change.

## Global Constraints

- **No user-visible change except Decision 24's.** `exits.golden` and `reads.golden` don't change. `wisp list`, `wisp info` and `list --json` print the same, byte for byte.
- **Tests never touch the owner's state, launchd, the default tmux server or real Claude.** Every test that resolves a default path sets `HOME` and `XDG_STATE_HOME` to its own folder first. wispd in tests is a process the test starts (`testDaemon`, the sandbox's) or `wispd.Run` in-process with `clienttest.Paths`; launchd is only `launchdtest.Fake`; Claude is only recorded payloads in `testdata`. Binaries are built into test folders or the scratchpad, never `~/.local/bin`.
- **Fake clocks for timing.** The hub's tests use a fake `taskwatch.Clock`; the feed's use `client.Clock`. No test sleeps to prove a debounce. e2e tests that prove a push run wispd with `WISP_TEST_CHORES=manual`, which turns the hub's timer off too, so only a poke can deliver the change.
- **Signal only your own children, by pid** (`cmd.Process.Signal`). Never `pkill`, `killall` or `kill` by pattern. A test's wispd is stopped by SIGTERM to the pid it started.
- **Neutral fixture names** (`acme/backend`, `feat-x`, `t@t`). No employer, work email, ticket ids or internal database names, in code, tests, docs or commit messages.
- **Every commit builds**, and these pass at every commit:
  - `go run ./tools/deplint lint`, and `diagram` with no tracked change beyond what a task regenerates;
  - `env -u TMUX -u TMUX_PANE -u CLAUDECODE -u AI_AGENT -u WISP_AGENT go test ./... -count=1`;
  - `GOOS=linux go vet ./...` and `GOOS=linux go vet -tags wisptest ./...`;
  - `mise exec golangci-lint@2.15.0 -- golangci-lint run ./...`, also with `--build-tags wisptest`;
  - `mise exec sqlc@1.31.1 -- sqlc diff`.
- **deplint.** No rule changes: `apps/wispd` already imports `wire`, `client` and the domains; `client` imports `wire`; `pick` and `command` keep theirs.
- **Errors are typed codes from `lib/common/errs`; only `main.go` exits.**
- **TDD.** Each task's tests come first and fail. A test that doesn't compile yet counts as failing.
- **The real machine:** the implementer never reads or writes `~/.local/state/wisp`, `~/.config/wisp`, `~/.claude*`, `~/Library/LaunchAgents` or `~/.local/bin/wisp`, and never runs `launchctl`.
- **Docs:** each touched package's `doc.go` and the README say what changed, in present tense.

## Review Focus

1. **wispd restarts under an open picker** (an upgrade, `POST /v1/restart`, a crash). The rows stay; nothing blanks; the selected task stays selected; no message shows when the new wispd answers within 2 s; the first frame from the new wispd is a snapshot with a new epoch; and the picker restarts itself if the new wispd is another build. (`TestThePickerRidesAWispdRestart`, Task 8.6)
2. **A hook storm.** Six agents each running tools: hundreds of pokes a minute. The hub reads at most four times a second, sends a frame only when a row changed, and a picker busy drawing gets the latest list, never a start-over. (`TestPokesInABurstReadOnce`, `TestReadsStartAtLeastAQuarterSecondApart`, Task 8.2; `TestTheFeedKeepsOnlyTheLatest`, Task 8.6)
3. **A change wispd hears nothing of.** A session killed with `tmux kill-session` on the sandbox server shows as no session within the 2 s timer, with no hook or command. (`TestAKilledSessionShowsWithinTheTimer`, Task 8.3)
4. **The picker hidden for hours, then shown.** `prefix + s` shows the current rows at once and no old problem: a problem clears with the next list, and F12 asks wispd nothing. (`TestAProblemStaysUntilTheNextListAndKeepsTheRows`, `TestOpeningThePickerAsksWispdNothing`, Task 8.5)
5. **wispd's read failing, then recovering with no row changed.** The rows stay, `wispd: <err>` shows, and it clears when a read succeeds though no row differs. (`TestAFailedReadKeepsTheRowsAndClearsWhenOneSucceeds`, Task 8.2)

---

## 8-1: wispd serves the watch (PR `arch/8-1-watch`)

### Task 8.1: Watch frames and `client.WatchTasks`

**Files:**
- Create: `lib/wire/watch.go`, `lib/client/watchtasks.go`
- Test: `lib/wire/watch_test.go`, `lib/client/watchtasks_test.go`

**Interfaces:**
- Produces, in `wire`:
  ```go
  const (
      PathWatch      = "/v1/watch" // GET: WatchFrame per line
      WatchHeartbeat = 15 * time.Second
  )
  // WatchFrame is one line of GET /v1/watch. Exactly one of Snapshot,
  // Change, StartOver and Stopping is set, or none for a heartbeat.
  type WatchFrame struct {
      Epoch     string       `json:"epoch"`
      Seq       uint64       `json:"seq"`
      Snapshot  *WatchState  `json:"snapshot,omitempty"`
      Change    *WatchChange `json:"change,omitempty"`
      StartOver string       `json:"start_over,omitempty"` // why; the stream ends
      Stopping  string       `json:"stopping,omitempty"`   // why; the stream ends
  }
  type WatchState struct {
      Tasks  []Task `json:"tasks"`            // in Assemble's order
      Config string `json:"config,omitempty"` // why config.toml doesn't decode
      Error  string `json:"error,omitempty"`  // why wispd's last read failed; Tasks are from the one before
  }
  type WatchChange struct {
      Tasks  []Task   `json:"tasks,omitempty"`  // whole rows, new or changed
      Gone   []string `json:"gone,omitempty"`   // ids no longer there
      Order  []string `json:"order"`            // every id, in Assemble's order
      Config *string  `json:"config,omitempty"` // set when it changed
      Error  *string  `json:"error,omitempty"`  // set when it changed
  }
  ```
- Produces, in `client`:
  ```go
  var (
      ErrStartOver = fmt.Errorf("%w: the watch must start over", ErrUnavailable)
      ErrSilent    = fmt.Errorf("%w: the watch went silent", ErrUnavailable)
  )
  // StoppingError is the end of a watch wispd said it stopped.
  type StoppingError struct{ Why string } // Unwrap: ErrUnavailable
  // TaskList is the watched tasks after a snapshot or a change.
  type TaskList struct {
      Build  string      // the reply's Wisp-Build
      Epoch  string
      Seq    uint64
      Tasks  []wire.Task // in Assemble's order
      Config string
      Error  string
  }
  // WatchTasks is GET /v1/watch (Decision 15).
  func (c *Client) WatchTasks(ctx context.Context, each func(TaskList)) error
  ```
- Reply headers within `CommandBudget`, `DisableKeepAlives`, as `Watch`. Silence is three `WatchHeartbeat`s; tests lower it through an unexported variable.

- [ ] **Step 1: Write the failing tests** (`clienttest.Stub` serving frames you script):
  - `TestWatchFrameRoundTrips`: each of the five kinds encodes and decodes to itself; a heartbeat has only `epoch` and `seq`.
  - `TestWatchTasksGivesTheSnapshotThenEachChange`: snapshot `[a b]`, then change `{Tasks:[b'], Order:[b a]}`, then `{Gone:[a], Order:[b]}`; `each` sees `[a b]`, `[b' a]`, `[b']`, with `Build` from the reply header.
  - `TestWatchTasksCarriesConfigAndErrorUntilTheyChange`: a change with `Config: &"bad"` sets it; a later change without `Config` keeps it; `&""` clears it.
  - `TestWatchTasksStartsOverOnAGap`: seq 4 after 2 is `ErrStartOver`; so is another epoch, an `Order` naming an unknown id, and a first frame that isn't a snapshot.
  - `TestWatchTasksEndsOnStartOverAndStopping`: a start-over frame is `ErrStartOver`; a stopping frame is `*StoppingError{Why}`; both `errors.Is(err, ErrUnavailable)`.
  - `TestWatchTasksCutShort`: EOF with no stopping frame is `ErrCutShort`.
  - `TestWatchTasksGoesSilent`: no frame for three heartbeats is `ErrSilent`; a heartbeat resets the count.
  - `TestWatchTasksOnSkewAndRefusal`: a 426 is `*SkewError`; a 404 JSON body is its `*wire.Error`.
- [ ] **Step 2:** Run `go test ./lib/wire ./lib/client -run 'WatchFrame|WatchTasks' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `wire and client: the task watch's frames`.

### Task 8.2: The hub

**Files:**
- Create: `apps/wispd/internal/taskwatch/hub.go`, `apps/wispd/internal/taskwatch/diff.go`, `apps/wispd/internal/taskwatch/doc.go`
- Test: `apps/wispd/internal/taskwatch/hub_test.go`, `apps/wispd/internal/taskwatch/diff_test.go`, `apps/wispd/internal/taskwatch/clock_test.go` (the fake clock)

**Interfaces:**
- Consumes: `wire.WatchFrame`, `WatchState`, `WatchChange` (Task 8.1).
- Produces, in `taskwatch`:
  ```go
  // State is what a read found: every task's row in Assemble's order and
  // the config's error. The hub sets Error itself when Read fails.
  type State = wire.WatchState
  type Clock interface {
      Now() time.Time
      After(d time.Duration) <-chan time.Time
  }
  type Options struct {
      Epoch string
      Read  func(ctx context.Context) (State, error)
      Clock Clock         // the real one when nil
      Delay time.Duration // 100 ms: first poke to its read
      Gap   time.Duration // 250 ms: least time between two reads' starts
      Every time.Duration // 2 s: a read while anyone watches; 0 for none
      Queue int           // 64 frames a watcher
      Logf  func(format string, args ...any)
  }
  func New(o Options) *Hub
  func (h *Hub) Run(ctx context.Context) // reads and sends until ctx ends
  func (h *Hub) Poke()                    // never blocks
  // Watch's first frame is a snapshot from a read begun after Watch was
  // called; then changes. It closes after a start-over or stopping frame,
  // or when ctx ends.
  func (h *Hub) Watch(ctx context.Context) <-chan wire.WatchFrame
  // Stop sends each watcher a stopping frame; a later Watch gets only one.
  func (h *Hub) Stop(why string)
  // diff is what changed from was to now: nil when nothing did.
  func diff(was, now State) *wire.WatchChange
  ```
- `diff` compares rows by `json.Marshal` of each `wire.Task`, keyed by `ID`; `Order` is always every id in `now`.
- One goroutine (`Run`) owns the state, the seq and the timers; `Watch`, `Poke` and `Stop` talk to it through channels. A queue that is full gets Decision 10. A read logs over 500 ms, at most once a minute (Decision 4); a failed read logs `watch: reading the tasks: <err>` once while that error lasts.

- [ ] **Step 1: Write the failing tests** (a fake `Read` that counts calls and returns what the test sets; the fake clock fires `After` channels as the test advances it):
  - `TestANewWatcherGetsASnapshotFromAFreshRead`: state A is read; a second watcher arrives after the state became B; its snapshot is B, and the first watcher gets B as a change.
  - `TestAChangeSendsOnlyTheRowsThatChanged`: three tasks, one changed: the change has that row, `Gone` empty, `Order` all three.
  - `TestARemovedTaskIsGone`, `TestOrderComesWithEveryChange`.
  - `TestNothingChangedSendsNothing`: a read equal to the last sends no frame and keeps `seq`.
  - `TestPokesInABurstReadOnce`: five pokes within 100 ms: one read, 100 ms after the first.
  - `TestReadsStartAtLeastAQuarterSecondApart`: pokes every 10 ms for 1 s: at most four reads; a poke during a read gives exactly one more after it.
  - `TestTheTimerReadsOnlyWhileWatched`: no watcher: no read after 10 s of fake time; one watcher: a read every 2 s; `Every: 0`: none.
  - `TestSeqCountsChangesAcrossWatchers`: two watchers see the same seqs; a snapshot's seq is the last change it includes.
  - `TestASlowWatcherIsToldToStartOver`: `Queue: 2`, a watcher that never reads, three changes: its channel gives one start-over frame (`fell behind`) in place of its queued frames, then closes; another watcher gets all three changes.
  - `TestStopTellsEveryWatcher`: each watcher's last frame is `Stopping: why`, then its channel closes; a `Watch` after `Stop` yields only that frame.
  - `TestAFailedReadKeepsTheRowsAndClearsWhenOneSucceeds`: a failing read sends a change with only `Error` set and no rows; the next good read with the same rows sends `Error: &""`.
  - `TestAConfigErrorIsPartOfTheState`: `Config` changing from "" sends a change with `Config` set and no rows.
  - `TestAWatcherLeavingStopsItsFramesOnly`: cancelling one watcher's ctx closes its channel; the other goes on.
- [ ] **Step 2:** Run `go test ./apps/wispd/internal/taskwatch -count=1 -race`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the full suite (`-race` for this package), deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `wispd: a hub that reads the tasks again on a poke and sends what changed`.

### Task 8.3: `GET /v1/watch` in wispd, and what pokes it

**Files:**
- Create: `apps/wispd/internal/api/watchtasks.go`, `apps/wispd/epoch.go`
- Modify: `apps/wispd/wispd.go` (the composer made once and shared by `api.Deps` and the hub's `Read`; the hub built after `shared` and run in `background`; `wake := func() { disp.Wake(); hub.Poke() }` passed to `hooks.Deps.Wake`, `runner.Deps.Wake`, `api.Deps.Wake`, the status and notify chores; `disp.AfterHandled(hub.Poke)`; `Snapshot` pokes the hub too; `hub.Stop(why)` after `release`, before `stopServing`; `Options.WatchTaskEvery`, below), `apps/wispd/internal/api/api.go` (`Deps.Watch *taskwatch.Hub`, the route), `apps/wispd/internal/chores/config.go` (`Reload.Changed func()`, called after each read of a changed file), `lib/domain-platform-events/consumer/consumer.go` (`AfterHandled`)
- Test: `apps/wispd/internal/api/watchtasks_test.go`, `apps/wispd/watch_e2e_test.go` (named for the task watch; the file beside it, `watch.go`, is the executable's watch), `lib/domain-platform-events/consumer/consumer_test.go`, `apps/wispd/internal/chores/config_test.go`, `command/watch_e2e_test.go`

**Interfaces:**
- Consumes: `taskwatch.New`, `Hub.Watch`, `Poke`, `Stop` (Task 8.2); `wire.WatchFrame`, `client.WatchTasks` (Task 8.1); `api.TaskOf`.
- Produces:
  ```go
  // in consumer: f is called after a pass in which any consumer handled an
  // event. Set it before Run.
  func (d *Dispatcher) AfterHandled(f func())
  // in wispd
  func newEpoch() string // 16 hex characters from crypto/rand
  // in wispd.Options, beside the chores' periods:
  //   WatchTaskEvery time.Duration // the hub's timer, 2 s; 0 and ManualChores turn it off
  //   (WatchEvery, 10 s, stays the executable's watch)
  ```
- The hub's `Read` is `Gather`, `view.Assemble(f, opts.Now())`, `api.TaskOf` per item, and `Config: reload.Error()`.
- The handler (`d.watchTasks`) writes each frame from `Hub.Watch(r.Context())` with a flush, and a heartbeat frame (`Epoch`, the last `Seq`) after `heartbeatEvery` (an unexported variable, `wire.WatchHeartbeat`; tests lower it) without one. It returns when the channel closes or a write fails.

- [ ] **Step 1: Write the failing tests:**
  - `TestAfterHandledIsCalledOnlyWhenAnEventWasHandled` (consumer): a pass with nothing new calls nothing; a pass that hands one event calls `f` once.
  - `TestAConfigReadPokes` (chores): a changed file calls `Changed` once, decoding or not; an unchanged one doesn't.
  - `TestWatchStreamsTheHubsFrames` (api, a hub over a fake `Read`): headers come before the first read ends; the lines decode to the hub's frames in order.
  - `TestWatchSendsAHeartbeat` (api; the handler's heartbeat period lowered in the test): a quiet stream gets a heartbeat with the epoch and last seq.
  - `TestTheWatchSnapshotIsWhatTasksReads` (wispd e2e, `WISP_TEST_NOW`): the snapshot's tasks equal `GET /v1/tasks` at the same clock, as JSON.
  - `TestAnOutcomeChangeReachesThePickerWithoutATimer` (command e2e, `testDaemon` with `WISP_TEST_CHORES=manual`): a watch is open on two tasks; `wisp about a "ship the importer"` runs; the next frame is a change holding only `a`, with that outcome.
  - `TestAHookReachesTheWatch` (wispd e2e, manual chores): a recorded `UserPromptSubmit` posted for a pane of task `a` gives a change whose `a` row has the agent `working`.
  - `TestAFailedSetupsNeedsYouReachesTheWatch` (wispd e2e, manual chores): a `setup.failed` gives a change, after the `status/setup` consumer's pass, with the setup window `needs_you`.
  - `TestANewWindowReachesTheWatch` (sandbox e2e, manual chores): `tmux new-window` on the sandbox server, then `POST /v1/snapshot` as its hook sends: the change has the new `WindowRow`.
  - `TestAKilledSessionShowsWithinTheTimer` (sandbox e2e, `WatchTaskEvery` 2 s, the status chore off): `tmux kill-session` on the sandbox server; within 2.5 s a change has the task with `Live: false`.
  - `TestABadConfigReachesTheWatch` (wispd e2e, `ConfigEvery` lowered): write a `config.toml` that doesn't decode; a change has `Config` set to the reload's error; fixing it sends `Config: ""`.
  - `TestARestartSaysStoppingThenANewEpoch` (sandbox e2e): `POST /v1/restart`; the stream's last frame is `Stopping` and the stream ends; after `s.restartWispd()`, a new watch's snapshot has another epoch and seq 0.
- [ ] **Step 2:** Run `go test ./lib/domain-platform-events/... ./apps/wispd/... ./command -run 'AfterHandled|ConfigReadPokes|Watch|ReachesThe|KilledSession|SaysStopping' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `wispd serves GET /v1/watch: a snapshot, then what changed`.

### Task 8.4: Docs and a measurement

**Files:** `apps/wispd/doc.go` (the watch: what pokes it, the timer, the queue, stopping), `apps/wispd/internal/taskwatch/doc.go`, `lib/domain-platform-events/consumer/doc.go` (`AfterHandled`), `README.md` ("The daemon": wispd also serves the picker's watch; the picker still reloads until 8-2).

- [ ] **Step 1:** Write the docs.
- [ ] **Step 2: Measure:** in a sandbox with 30 tasks of two worktrees each, 10 of them running with two panes, time 100 `GET /v1/tasks` against that sandbox's wispd (`curl --unix-socket`; the same `Gather` and `Assemble` the hub runs) and record the median and the 95th percentile in the PR body.
- [ ] **Step 3:** Commit: `docs: wispd's task watch`. The PR body says: no visible change; rollback is installing the previous build; no `install-hooks`.

---

## 8-2: The picker on watch (PR `arch/8-2-picker-watch`)

Starts from `origin/main` after `pick/split-families` merges (Question 5). Its changes to `pick/model.go` keep to the data flow (`Options`, `Update`, `Init`, `reset`, `SetItems`, `row.id`, `nextWaiting`) and leave `nest` and `rows` as that branch left them.

### Task 8.5: The model takes a feed

**Files:**
- Modify: `pick/model.go`, `pick/view.go` (the config line above the list; the problem in the bottom line; a blank list before the first one)
- Test: `pick/model_test.go`, `pick/view_test.go`

**Interfaces:**
- Produces, in `pick`:
  ```go
  // Feed is what the picker is told about the tasks.
  type Feed struct {
      List    *List  // a new list; nil when this only says Problem or Restart
      Problem string // replaces the bottom line's problem; "" clears it. A Restart-only Feed leaves it
      Restart bool   // wispd runs another build: restart once nothing is in flight
  }
  type List struct {
      Items  []view.Item // in Assemble's order
      Config string      // why config.toml doesn't decode; "" when it does
  }
  type Options struct {
      Serve   bool
      Actions Actions
      Feed    <-chan Feed // nil: the rows come only from SetItems (tests)
      From    func() string
      Restart func() bool // a newer wisp is on disk; checked each tick
      Now     func() time.Time
  }
  ```
- `Load`, `reloadMsg`, `reloadSoon` and `reload` go. `tickMsg` every 1 s redraws and checks `Restart`. `Init` returns the tick and a command that waits on `Feed`; each `Feed` handled waits for the next. `SetItems` sets `loaded`.
- The bottom line's order: a confirm, a name being typed, a filter being typed, a toast within its 4 s, the problem, the keys.

- [ ] **Step 1: Write the failing tests** (the helper `item` gives each item `ID` `qid::task:<name>`; tests send `Feed` values to `Update`):
  - `TestAFeedReplacesTheRowsAndKeepsTheSelection`: select `b`; a list with `b` moved to another section keeps `b` selected.
  - `TestTheSelectionFollowsARenamedTask`: select `b`; a list where `b`'s id has name and session `b2` keeps it selected.
  - `TestNothingShowsUntilTheFirstList`: a new model's view has no "No tasks yet."; after an empty `List` it has.
  - `TestAProblemStaysUntilTheNextListAndKeepsTheRows`: a `Problem` shows in the bottom line past 4 s of the model's clock, the rows unchanged; a `Restart`-only Feed leaves it; the next `List` with no `Problem` clears it, and one with a `Problem` shows that one.
  - `TestAConfigErrorShowsAboveTheList`: `List{Config: "line 3: bad"}` puts `config.toml: line 3: bad (wispd's chores keep the previous one; commands fail until it's fixed)` on the list's first line; a `List` with `Config: ""` removes it.
  - `TestARestartFromTheFeedWaitsForActionsInFlight` (replaces `TestARestartWaitsForActionsInFlight`): `Feed{Restart: true}` during an archive quits only once the archive's `doneMsg` arrives; `Options.Restart` returning true is checked on `tickMsg` the same way.
  - `TestOpeningThePickerAsksWispdNothing`: F12 with a `Feed` channel nobody writes to leaves the rows and selects `From`'s row by its id; no command is returned that reads.
  - `TestTheTickRedrawsAges`: an agent 59 s old reads `now`; after the clock moves 2 minutes and a `tickMsg`, `2m`.
  - `TestAnActionsEndReadsNothing`: an archive's `doneMsg` leaves the rows as they were until the next `List`.
  - `TestAFailingReloadKeepsTheRowsAndSaysWhy` is deleted; its case is `TestAProblemStaysUntilTheNextListAndKeepsTheRows`. `TestOpeningThePickerSelectsWhereYouCameFrom` feeds its list instead of `Load`.
- [ ] **Step 2:** Run `go test ./pick -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run `go test ./pick -count=1`, deplint and lint on `./pick`. Expected: PASS. `command` doesn't build until Task 8.6 changes `pickerOptions`, so this task has no commit of its own: Task 8.6's commit holds both, and its message names both.

### Task 8.6: `wisp pick` streams from wispd

**Files:**
- Modify: `command/pick.go` (`pickerFeed` replaces `pickerLoad` and `pickerBudget`; `pickerOptions` takes the feed's channel; `RunPick` starts the feed with the program and stops it when the program ends)
- Test: `command/pick_test.go`

**Interfaces:**
- Consumes: `client.WatchTasks`, `TaskList`, `StoppingError`, `ErrStartOver`, `ErrSilent` (Task 8.1); `pick.Feed`, `pick.List` (Task 8.5); `itemsOf`, `kickQuietly`, `fromWire`.
- Produces, in `command`:
  ```go
  // pickerFeed watches wispd's tasks and hands the picker each list, and
  // what's wrong while it can't (Decision 17), until ctx ends or wispd runs
  // another build. out holds one Feed, the latest.
  func pickerFeed(ctx context.Context, c *client.Client, p client.Paths, kick func() error, clock client.Clock, out chan pick.Feed)
  func pickerOptions(c *client.Client, p client.Paths, kick func() error, serve bool, now func() time.Time, feed <-chan pick.Feed) pick.Options
  ```
- `out` is a channel of capacity 1; a send first takes any Feed still waiting in it, so the model gets the latest. After `Restart` it sends nothing more.

- [ ] **Step 1: Write the failing tests:**
  - `TestPickerWatchesThroughWispd` (replaces `TestPickerLoadsThroughWispd`): the feed's first list equals `view.Assemble` at wispd's clock, as JSON; launchd isn't kicked.
  - `TestThePickerNeverPollsWispd` (a `clienttest.Stub` serving a snapshot then nothing, the fake clock moved 30 s): the stub saw one `GET /v1/watch` and no `GET /v1/tasks`.
  - `TestTheFeedKeepsOnlyTheLatest`: three lists arrive before the model reads; it reads the third.
  - `TestPickerShowsWispdDownAndKeepsItsRows` (rewritten): wispd stops; before 2 s of the fake clock no `Problem`; after, `wispd isn't answering; trying again`; launchd kicked once per 2 s; the model's rows and selection unchanged.
  - `TestThePickerRidesAWispdRestart` (sandbox): the model has `b` selected; `POST /v1/restart`; within 2 s `s.restartWispd()`; no `Problem` was sent; the next list comes from a new epoch; `b` is still selected. With the restart held past 2 s, the problem is `wispd is restarting; trying again`, and the next list clears it.
  - `TestPickerRestartsOnAnotherBuild` (rewritten): a stub whose `/v1/watch` reply carries another `Wisp-Build` gets `Feed{Restart: true}`, then nothing more, and one request; a 426 does the same.
  - `TestAFailedReadIsTheProblem`: a stub's change with `Error: &"reading tasks: database is locked"` gives a Feed with its list and `Problem` `wispd: reading tasks: database is locked`; the change clearing it gives a Feed with no `Problem`.
  - `TestAStartOverReconnectsAtOnce`: a stub that sends a start-over then a fresh snapshot on the next request: the model gets the second list with no `Problem` in between.
  - `TestABadConfigReachesThePicker` (`testDaemon`, `ConfigEvery` lowered): a `config.toml` that doesn't decode gives a list whose `Config` is wispd's error.
- [ ] **Step 2:** Run `go test ./command -run 'Picker|Feed|StartOver|BadConfigReaches' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit Tasks 8.5 and 8.6 together: `pick and wisp pick: the picker draws what wispd's watch brings and stops polling`.

### Task 8.7: Docs and a rehearsal

**Files:** `README.md` ("The picker": rows change as wispd records changes; the config line; what it says while wispd is away. "The daemon": "the picker's reloads" becomes "the picker's watch". The paragraph on reads: the picker's lines `reload: <error>` and `reload: wispd isn't answering` become Decision 24's; "the picker's reload each second" becomes "the picker's watch"), `pick/model.go`'s package comment, `lib/domain-orchestration/view/doc.go` ("the picker keeps one for its life" becomes "wispd keeps one for its life; its reads and its watch share it"), `lib/domain-orchestration/README.md` if it says the same.

- [ ] **Step 1:** Write the docs.
- [ ] **Step 2: Rehearse** in a sandbox (scratch `HOME`, private `-L` tmux server, `testDaemon`'s wispd, no claude window): open `wisp pick`, run `wisp about`, `wisp add`, `wisp archive` from another pane and see each row change; `POST /v1/restart` and see the rows stay; break and fix `config.toml`.
- [ ] **Step 3:** Commit: `docs: the picker watches wispd`. The PR body lists Decision 24's changes, says the running picker restarts into the new build by itself, and that rollback is installing the previous build.

---

## Answers (2026-12-14)

The owner answered 1 and 3: the timer reads every **2 s**, only while the picker watches; Decision 24's visible changes are **all accepted**, with the config error **above the list**. The rest were ruled on the owner's standing instruction to decide and note it, each as recommended: 2 (bursts at most four reads a second, 250 ms apart) yes; 4 (selection by task id) yes; 5 merge order 8-1, then `pick/split-families`, then 8-2; 6 the move to `apps/picker` is a later stage of its own; 7 the two carried `list`/`info` items go in a small PR after stage 8.

## Questions for the owner (answered above)

1. **How soon should a change wispd hears nothing of show?** (a session killed with tmux, a branch checked out, a deleted folder, setup's lock, a task turning dormant.) Today: within 1 s. Recommended: **2 s**, read only while the picker watches, which halves wispd's idle reads; 1 s keeps today's freshness at today's cost; 5 s would lean on the status chore alone.
2. **Bursts: a read 100 ms after the first poke, at least 250 ms apart (at most four a second).** Recommended: **yes**. Under a storm of hooks that is up to four reads a second where the picker reads one today; in quiet times it is one every 2 s.
3. **Decision 24's visible changes, and where the config error goes.** Recommended: **accept them all, with the config error above the list**, where it is seen without hiding the keys; the alternative is the bottom line, which a toast or prompt covers.
4. **Keep the selection by task id, so it follows a rename.** Recommended: **yes**; it touches `row.id`, `reset` and `nextWaiting`, a few lines beside `pick/split-families`' work.
5. **Order of merges.** Recommended: **8-1 now; `pick/split-families` next; 8-2 after it**, so 8-2 rebases on the new layout rather than the other way round.
6. **Move the picker into `apps/picker` (wire types only), as the spec's layers have it?** Recommended: **later, as its own stage**: it means rendering from `wire.Task` and moving the glyphs and section names the picker computes into the `Item`, and it would collide with `pick/split-families`.
7. **7b's carried `list`/`info` items** (a sessionless task whose only signal is a run hidden from `wisp list`; `runLine` not flattening a multi-line reason). Recommended: **a small PR after stage 8**; both change `list` or `info` output, which this stage keeps byte for byte.
