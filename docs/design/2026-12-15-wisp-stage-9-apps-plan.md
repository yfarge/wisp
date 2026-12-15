# wisp stage 9: the apps take their code

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Move what is left of the old layout into the design's places: the commands you type into `apps/cli`, the hook entry points and the tool permission router into `apps/hooks`, the picker and its tmux keys into `apps/picker`, `config` and `_purge` into `apps/wispd`. Afterwards the root holds only `main.go` (with `argvlog*.go`), `apps/`, `lib/`, `tools/`, `docs/`, `e2e/` (Question 2), `notifier/` and repo files, and deplint's legacy section is gone. Nothing you see changes, except Decision 22's short list.

**Architecture:** Six PRs, each merged and installed before the next. Each app first stops importing the domains, while its code is still in `command/` or `pick/` (the legacy rules allow both states, so every commit builds); then one commit moves its files with `git mv`.
- **9-1, tests get their own homes** (Tasks 9.1–9.2): the sandbox and the test wispd become `lib/testkit`; black-box tests go to `e2e/`; tests of domain code go to the domain.
- **9-2, what two sides share goes below the apps** (Tasks 9.3–9.6): Claude's and the process table's facts into gateways and `common`, the API's words into `wire`, the code that reaches wispd into `client`.
- **9-3, the picker** (Tasks 9.7–9.8): it draws `wire.Task`, then moves to `apps/picker` with `jump` and `tmux-init`.
- **9-4, the hooks** (Task 9.9): `taskhook` and the hook entry points move to `apps/hooks`.
- **9-5, wispd answers what the CLI read for itself** (Tasks 9.10–9.12): `GET /v1/config`, `POST /v1/skills/link`, add's repo found by wispd, `_purge` and `config` into wispd.
- **9-6, the CLI** (Tasks 9.13–9.14): `command` moves to `apps/cli`; `log` and `skill` fold into it; the legacy rules go.

**Tech Stack:** Go 1.26, `tools/deplint`, the sandbox (a private `-L` tmux server, git in a temp folder, the test build of wisp), `launchdtest.Fake`, `clienttest.Stub`.

**Spec:** `docs/design/2026-12-09-wisp-layered-architecture-design.md`: "Layers" (apps talk to wispd through `client`; only `wispd` imports domains), "Enforcement" (deplint's rules, `DEPENDENCIES.md`), "Who is calling" (every signal can only restrict), "Calls made for the build" 1 (the router runs repos' hooks in the hooks app), "Getting there, in stages" (stage 1's allow list "shrinks with each stage"). The stage list ends at 8; Task 9.14 adds stage 9. Previous plans, whose shape this one follows: `2026-12-12-wisp-stage-7b-daemon-plan.md`, `2026-12-14-wisp-stage-8-live-picker-plan.md` (its Question 6 left the picker's move to "a stage of its own").

**Starts after:** `main` at `b8b3eba5` (stage 8 and its fixes, merged and installed). Branches, each from `origin/main` after the previous one merges: `arch/9-1-test-homes`, `arch/9-2-shared-below`, `arch/9-3-picker`, `arch/9-4-hooks`, `arch/9-5-wispd-answers`, `arch/9-6-cli`. Paths are from the repo root. The repo has no `CLAUDE.md` or `AGENTS.md`.

## What was measured

| Piece | On `b8b3eba5` |
|---|---|
| `command/` | 6,727 lines in 46 files; 23,467 lines of tests in 74 files. Holds every command, the hook entry points (`hook`, `_hook`, `pane`, `status-line`, `snapshot`) and the picker's runner (`pick.go`). |
| Its domain imports (non-test) | 24 files import a domain. By use: rendering `view.Item` (list, info, complete, reads, wireview, task_skills, pick); status, setup and run state constants; usage lines (`add`, `archive`, `remove`, `rename`); `task.ValidateName`, `repo.DetectRepoName`, `repo.FindMainCheckout`, `task.MovePath`, `task.DormantAfter`, `prune.Gone`; `worktree.UnsavedIn`; `restore.SkipLine`; `resume.LinkSkills`; Claude's process and file facts in `domain-agent/harness/claude` (`AgentArgs`, `UnderPrintRun`, `ResumedSession`, `TrustTasksFolder`); `harness.Adapters`; `snapshot.Procs`, `snapshot.StartTimes`; token text in `domain-agent/caller` (`Parse`, `HeldOf`, `FormatHeld`); `permissions.MayTarget`; `status.Map`; setup's lock and script runner (`runs.Hold`, `runs.RunScript`); the local caller and policy checks (8 refusals and `workflow cancel --abandon`); `trash.Purge` (`_purge`). |
| Dead code | `tags.go` (`livePanes`), `target.go` (`findTask`, `isRepoName`) and `task.go` (`writeTaskSettings`, `setupWindowName`, `isSetupWindow`) are called only by tests. |
| Its tests | Test imports count for deplint (`TestImports`). 47 test files import a domain. 41 use the sandbox (`newSandbox`), 7 `testDaemon`; most mix black-box tests (they run the built wisp) with in-process ones. Ten files (`migrate_test`, `remove_test`, `rename_test`, `restore_test`, `domains_test`, `learn_test`, `tags_test`, `task_test`, `real_test`, parts of `status_test`) mostly test domain and orchestration code. |
| Shared across the three apps | `reach`, `daemon`, `defaultReach`, `detachedKick`, `kickQuietly` (reaching wispd); `fromWire`; `logErr`, `logHook`, `stateLog`; `readBudget`; `refusal`; `caller`, `refuseAgent`; `processes`; small text helpers (`plural`, `takeFlag`, `lastLine`). `jump` and `tmux-init` (in `status.go`) call the picker's `goToPane`, `pickBinding`, `replaceForeignPicker`, `removeOldPicker`. |
| `pick/` | 1,388 lines, 1,817 of tests. Imports `view` (`view.Item`, rows) and `status` (constants, `Glyph`; `Rank` and `Before` only in tests). |
| `taskhook/` | 351 lines; imports nothing of wisp's; only `command/hook_router.go` uses it. |
| `config/` | 213 lines; imports six domains. Used by `apps/wispd/internal/compose` (its decoder), and in `command` by `list` and `info` (to print its warnings and fail on a bad file), `install-hooks` (`tasks_dir`, to trust it), `_purge` (the trashes) and `MoveFromWs` (`MoveDir`). |
| `log/` | 34 lines. Only `main` (`Init`) and `run_client.go` (`Verbose`) use it; `Debug`, `Info`, `Warn`, `Error` have no callers. |
| `skill/` | `SKILL.md`, embedded; only `install-hooks` reads it. |
| deplint | Fails any app but `apps/wispd` importing a `domain-*` unit (hard-coded in `importProblem`), and any app importing another app (except `main`). Test imports count. `apps/cli`, `apps/hooks`, `apps/picker` may import only `wire`, `client`, `common/*`. `os/exec` is allowed in `gateway/*`, `tools/*`, `common/testenv` and (legacy) `command`. |
| CI | `.github/test-shard.sh` runs every package but `./command` in shard 0 and splits `./command`'s tests by name over shards 1–3. |

## Decisions

### Where everything goes

1. **The old packages:**

   | Old | New | Why |
   |---|---|---|
   | `command/` (the commands you type) | `apps/cli` (package `cli`) | The spec's `cli` app. `main` is its only importer. |
   | `command/` hook entry points: `hookpost.go`, `hook_router.go`, `restore.go` (`snapshot`, `pane set-resume`), from `status.go` `RunPane`, `RunHook`, `RunStatusLine` and the Claude token file code, `hookbudget*.go` | `apps/hooks` | What Claude Code's hooks and tmux's hooks and status line run. |
   | `taskhook/` | `apps/hooks/taskhook` | Only the router uses it; spec call 1 runs repos' hooks in the hooks app. |
   | `pick/` | `apps/picker/pick` | The picker's model and view, imported only by the picker's runner. |
   | `command/pick.go`, from `status.go` `RunJump` and `RunTmuxInit` | `apps/picker` | `jump` and `tmux-init` use the picker's own tmux code (`goToPane`, the `prefix + s` binding, the `_wisp` session); both are the picker's keys. `explain` stays in the CLI. |
   | `config/` | `apps/wispd/internal/config` | It decodes every domain's section, the composition root's job. After Tasks 9.10 and 9.12 only wispd reads it. `MoveDir` goes to the CLI's `move.go`, its one caller. |
   | `command/purge.go` (`_purge`) | `apps/wispd/purge.go` (`wispd.RunPurge`) | Only wispd's purge chore runs it, as its child; it needs `trash` and `config`. `main` routes `_purge` there, as it routes `_daemon`. |
   | `log/` | `apps/cli` (`SetVerbose`, `Verbose`) | Only the CLI reads `-v`. The unused `Debug`, `Info`, `Warn`, `Error` go. |
   | `skill/` | `apps/cli/skill` (with `SKILL.md`) | Only `install-hooks` installs it; `go:embed` needs the file beside the package (Question 4). |
   | `command/tags.go`, `target.go`, `task.go` and their tests | deleted | Dead outside tests; the domains own and test what they wrap. |
   | `argvlog.go`, `argvlog_wisptest.go`, `main.go` | stay | Package `main`. |
   | `notifier/` | stays | The Swift notifier with its own build and CI step, not Go (Question 4). |

2. **`main.go` keeps its switch, `usage`, `takeVerbose`, `background`, `guardHook` and `runDaemon`.** Only its imports and the package each case calls change: `cli.*`, `hooks.*` (`hook`, `_hook`, `pane`, `status-line`, `snapshot`), `picker.*` (`pick`, `jump`, `tmux-init`), `wispd.*` (`_daemon`, `_purge`). `log.Init(verbose)` becomes `cli.SetVerbose(verbose)`; `command.MoveFromWs`, `HandleComplete` and `Hidden` become `cli.*`. Rejected: a dispatch table in each app. The switch is the one place that exits, which `TestOnlyMainExits` and `TestRunWiresHookAndDaemon` read.
3. **The binary.** `go build .` still makes the one `wisp`; `wisp _daemon` is still wispd; launchd's plist, the hook commands in `settings.json` and tmux's bindings name the same commands, so no `install-hooks` is needed after any PR.

### How the apps stop importing domains

4. **Each domain use gets one of five treatments** (the seam table, Decision 5):
   - **The API's words go into `wire`**, the vocabulary both ends of the socket use: status names and reasons, setup and run states, prune's `worktree gone`, the dormant age, the four usage lines, the harness names. Where a domain keeps its own typed copy, `apps/wispd/vocabulary_test.go` pins each `wire` value to the domain's, so the rule stays in one place and the copy can't drift.
   - **Facts about an outside system go into its gateway**: Claude Code's processes, flags, state file and tool names into `gateway/claude`; git's into `gateway/git`; running a script and its lock into `gateway/scripts`; the process table into `gateway/process`. Gateways never import each other, so the process row type both `process` and `claude` use goes into `common/proc`.
   - **Text with no business meaning goes into `common`**: a moved path (`paths.Moved`), an error's line (`errs.Line`), the agent token's text (`actor`).
   - **Rules move to wispd**, which the app asks: name checks, which repo you're in, config warnings, linking task skills, `_purge`.
   - **The display wispd already computes travels in the row**: each `wire.TaskAgent` gains `Glyph` and `Said` (status.Glyph and status.Describe of its status and reason), as `wisp explain` already gets described statuses.
5. **The seam table.** Each line is done in the task named.

   | Use in the apps | Goes to | Task |
   |---|---|---|
   | `snapshot.Proc`, `ParseProcs`, `Procs`, `StartTimes` | `common/proc` (`Proc`, `Parse`, `ParseStartTimes`), `gateway/process` (`Procs`, `StartTimesOf`) | 9.3 |
   | `claudeh.AgentArgs`, `UnderPrintRun`, `IsClaude`, `ResumedSession`, `StatePath`, `TrustFolder`, `TrustTasksFolder` | `gateway/claude`, same names | 9.3 |
   | `permissions.ToolEvents`, its path tools, `MayTarget` | `gateway/claude` (`ToolEvents`, `PathKey`, `MayTarget`) | 9.3 |
   | `status.Map`'s reading of the event (the hook posts only events wisp acts on) | `gateway/claude.SignalOf`; `status.Map` maps signals to actions | 9.3 |
   | `worktree.Unsaved`, `UnsavedIn`; `repo.FindMainCheckout` | `gateway/git` (`Unsaved`, `UnsavedIn`, `MainCheckout`) | 9.4 |
   | `runs.Hold`, `ErrRunning`, `RunScript` | `gateway/scripts` (`HoldLock`, `ErrRunning`, `Run`) | 9.4 |
   | `task.MovePath` | `common/paths.Moved` | 9.4 |
   | `caller.Parse`, `HeldToken`, `HeldOf`, `FormatHeld`, `ParseHeld` | `common/actor` | 9.4 |
   | `restore.SkipLine` | `common/errs.Line` | 9.4 |
   | `status.*`, `runs.*` states, `run.*` states, `prune.Gone`, `task.DormantAfter`, `add/archive/remove/rename.Usage`, `harness.Adapters` names | `wire` (Decision 6) | 9.5 |
   | `status.Glyph`, `status.Describe` in the picker and `info` | `wire.TaskAgent.Glyph`, `Said`, filled by `view.Assemble` | 9.5 |
   | reaching wispd, `fromWire`, the hook log, `readBudget`, `refusal` | `client` (Decision 9) | 9.6 |
   | `caller()`, `refuseAgent`, `policycheck.Check` | `caller.Local` and `check.CheckActor`, kept as today (Decision 8) | 9.6 |
   | `view.Item`, `view.*Row`, `itemOf`, `itemsOf` | `wire.Task` itself; `wireview.go` and `reads.go`'s conversion go | 9.7 |
   | `config.Load` in `list`, `info`, `install-hooks` | `GET /v1/config` | 9.10 |
   | `resume.LinkSkills` in `install-hooks` | `POST /v1/skills/link` | 9.11 |
   | `repo.DetectRepoName`, `task.ValidateName` | wispd's `add`/`rename` checks, which already run them | 9.12 |
   | `trash.*`, `config` in `_purge` | `wispd.RunPurge` | 9.12 |

6. **`wire`'s new words** (`lib/wire/vocabulary.go`), each a typed copy of a domain's:
   ```go
   const (
       StatusNone = ""; StatusWorking = "working"; StatusNeedsYou = "needs_you"; StatusDone = "done"; StatusIdle = "idle"
       ReasonApproval = "approval"; ReasonQuestion = "question"; ReasonFailed = "failed"; ReasonSetupFailed = "setup failed"
       PruneGone = "worktree gone"
       DormantAfter = 30 * 24 * time.Hour
       UsageAdd, UsageArchive, UsageRemove, UsageRename = … // the four lines, verbatim
   )
   var Harnesses = []string{"claude"}
   ```
   plus a `Setup*` constant for each setup state and a `Run*` constant for each run state the apps compare (today `NotRun`, `Running`, `Succeeded`, `Died`; `Running`, `Undoing`, `Parked`, `Cancelled`), spelled as the domain's `String()` gives them. `archive`, `remove` and `rename`'s `Usage` constants move to `wire` outright (only the CLI uses them); `add.Usage` stays, as `add.Prepare` uses it, and is pinned.
7. **One rule each, kept by a pin, not by a copy that drifts.** `TestWireVocabularyMatchesTheDomains` (in `apps/wispd`, which may import both) compares every constant in Decision 6 with its domain's, and `wire.Harnesses` with `harness.Adapters()`'s names.
8. **The commands refused to agents before wispd is reached keep their local check** (Question 1). `db restore`, `daemon install|uninstall` and `install-hooks` run when wispd is down or not yet installed, so the check can't ask wispd. A local check only ever refuses, which the spec's "every signal can only restrict" allows. `domain-agent/caller` gains `Local() actor.Actor`: today's `caller()` (the decision from this process's environment, process tree and tmux, with empty lookups, cached by its evidence). deplint lets `apps/cli` and `apps/picker` import exactly two import paths of domains, `wisp/lib/domain-agent/caller` and `wisp/lib/domain-platform-policy/check`, both store-free; any other domain import from an app still fails "only wispd imports domains". The policy file stays the one place each refusal is written.
9. **Code two apps share goes into `client`**, which the spec makes the apps' support (the socket client, asking launchd to start the daemon, the hook spool):
   ```go
   // lib/client/reach.go
   type Reach struct{ Paths Paths; Launcher Launcher } // today's reach
   func DefaultReach() (Reach, error)
   func (r Reach) Daemon(ctx context.Context) (*Client, error)        // ensure, as daemon() does
   func (r Reach) Ensure(ctx context.Context, kind string) (*Client, error)
   func KickDetached() error                                          // detachedKick
   func KickQuietly(p Paths, kick func() error, now time.Time)        // kickQuietly
   const ReadBudget = …                                               // readBudget's value
   // lib/client/errors.go
   func FromWire(err error) error  // fromWire
   func Refused(err error) bool    // refusal
   // lib/client/applog.go
   func (p Paths) LogFile(name string) string           // stateLog
   func AppLog(path, line, more string)                  // logHook's writer
   ```
   `client` may then import `gateway/launchd` and `gateway/process`. Helpers under ten lines with no rule in them (`plural`, `takeFlag`, `lastLine`) are copied into each app that uses them.

### Tests

10. **Three homes.**
    - **`lib/testkit`** (new, unit `testkit`): today's `sandbox_test.go` and `daemon_helpers_test.go`, exported: the test build of wisp, built once; the sandbox; a test wispd; `Main` for each `TestMain`. It imports `client`, `wire`, `gateway/*` and `common/*`, never a domain, so app tests may use it. deplint fails any non-test import of `testkit`.
    - **`e2e/`** (new, test files only, unit `e2e`; Question 2): tests that drive only the built binary, tmux and git through the sandbox, and may read or seed the database through the domains. It may import `testkit`, `client`, `wire`, `domain-*`, `gateway/*`, `common/*`; nothing imports it. `command/testdata/` goes with the tests that read it (`exits.golden`, `reads.golden`, `list-json.golden`, `wisp-at-15.sql`).
    - **The app**, for tests that call the app's functions. They use `testkit`, `clienttest.Stub` and `wire` values; where they seeded through a domain, they seed through the built wisp in a sandbox (`s.Wisp("add", …)`) or `s.SQL`.
    - Tests that call only domain or orchestration code go to that package when it lacks the case, and are deleted when it has it; each deletion is named in the PR body with the test that covers it.
11. **The test count is kept.** Before 9-1, `go test -list '.*'` over `./command ./pick ./taskhook ./config ./log ./skill` is saved; after each PR the same names exist somewhere in `./...`, less the deletions listed in that PR's body. Renamed tests are listed too.
12. **Each move is its own commit**: `git mv`, then only package clauses, imports and the identifiers an export needs. Review it with `git diff -M --stat` and `git log --follow`. Behaviour changes go in the commits before it.
13. **CI's shards follow the slow tests.** `.github/test-shard.sh` splits the tests of every package named in its `slow` list by name over shards 1–3 and runs the rest in shard 0. The list is `./command` until 9-1, then `./command ./e2e`, ending as `./e2e ./apps/cli ./apps/picker ./apps/hooks`. The wisptest line in shard 0 adds `./e2e` where it has test-build tests.

### deplint, per PR

14. **The rules after each PR** (`.deplint.rules.yml`; every PR also drops each legacy entry nothing imports any more, and runs `diagram`, which regenerates `DEPENDENCIES.md`; domain READMEs change only where a domain's own imports do):
    - **9-1:** add `testkit: [client, wire, gateway/*, common/*]` and `e2e: [testkit, client, wire, domain-*, gateway/*, common/*]`; `exec` adds `testkit` and `e2e`; `command` adds `testkit`. `lint` gains the "testkit is for tests" check.
    - **9-2:** `client: [wire, common/*, gateway/launchd, gateway/process]`. `lint` gains the two-path exception (Decision 8).
    - **9-3:** `apps/picker: [wire, client, common/*, gateway/tmux, gateway/process, gateway/git, domain-agent, domain-platform-policy]` (the last two only for Decision 8's paths); `main` adds `apps/picker`; `pick` goes from the legacy list and from `command`'s.
    - **9-4:** `apps/hooks: [wire, client, common/*, gateway/tmux, gateway/process, gateway/claude, gateway/scripts]`; `main` adds `apps/hooks`; `taskhook` goes.
    - **9-5:** `apps/wispd: [domain-*, wire, client, gateway/*, common/*]` (its `config` is internal now); `config` goes from the legacy list and from `command`'s; `command` keeps no domain but Decision 8's.
    - **9-6:** `apps/cli: [wire, client, common/*, gateway/tmux, gateway/process, gateway/launchd, gateway/sqlite, gateway/git, gateway/scripts, gateway/claude, domain-agent, domain-platform-policy]`; `main: [apps/cli, apps/hooks, apps/picker, apps/wispd, common/*]`; the `# legacy` section and `exec`'s `command` line are gone.
15. **The apps don't run commands themselves.** `command/agent.go`'s `exec.LookPath` becomes `process.LookPath`; no app is added to `exec`.

### wispd's new answers (9-5)

16. **`GET /v1/config`** answers `wire.ConfigReport{TasksDir string; Warnings []string; Error string}`, read from `config.toml` at the request with the decoder `config.Load` uses today, at the same path. `list` and `info` ask it before their read: they print each warning to stderr as today and, when `Error` is set, fail with today's `failed to load config: <err>`. `install-hooks` asks it after installing wispd, to trust `TasksDir`; when wispd doesn't answer it warns `not trusting the tasks folder: <err>`, as it does today when the file doesn't load.
17. **`POST /v1/skills/link`** links every task's skills (`resume.LinkSkills`, in name order) and answers `wire.SkillsLinked{Tasks []LinkedSkills{Name string; Linked int}; Warnings []string}`. `install-hooks` prints `wisp: linked <n> skill(s) in <task>` per task with changes, and the warnings to stderr, as `linkEveryTaskSkills` does.
18. **`add` with no `--repos` sends no repo**; wispd's `add.Prepare` finds the repo you're in from the request's folder (`repo.DetectRepoNameIn(ctx, dir)`), with today's message when there is none. `add` and `rename` stop checking the name; `add.Prepare` and `rename.Prepare` already do, with the same error.
19. **`_purge` is wispd's.** `wispd.RunPurge(args) error` is today's `RunPurge`; the purge chore still runs `wisp _purge` at background priority.

### Behaviour

20. **No change you see, except Decision 22's.** Same commands, flags, usage text, stdout, stderr and exit codes; same hook stdout and exit codes; same `list --json`. `exits.golden`, `reads.golden` and `list-json.golden` don't change.
21. **No migration.** Rollback of any PR is installing the previous build.
22. **Visible changes** (Question 3), each pinned by a test:
    - `wisp add` and `wisp rename` with a bad name, or `add` outside a repo with no `--repos`, while wispd doesn't answer: they now say wispd isn't answering, where they said the name or repo error. (`TestABadNameIsWispdsToRefuse`)
    - `wisp add <bad name> --brief <missing file>`: the brief's error comes first, where the name's did. (`TestAddReadsTheBriefBeforeWispdChecksTheName`)
    - `wisp list` and `wisp info` while wispd doesn't answer: today they print `config.toml`'s warnings before failing; now they fail without them. (`TestListWithWispdDownSaysOnlyThat`)

## Global Constraints

- **No user-visible change except Decision 22's.** The usage text in `main.go` is byte for byte the same. `exits.golden`, `reads.golden`, `list-json.golden` don't change.
- **Moves are `git mv` commits of their own** (Decision 12).
- **Tests never touch the owner's state, launchd, the default tmux server or real Claude.** Every test that resolves a default path sets `HOME` and `XDG_STATE_HOME` to its own folder first. Launchd is only `launchdtest.Fake`; Claude is only recorded payloads in `testdata`. Binaries are built into test folders, never `~/.local/bin`.
- **Signal only your own children, by pid** (`cmd.Process.Signal`). Never `pkill`, `killall` or `kill` by pattern.
- **Neutral fixture names** (`acme/backend`, `feat-x`, `t@t`). No employer, work email, ticket ids or internal database names, in code, tests, docs or commit messages.
- **Every commit builds**, and these pass at every commit:
  - `go run ./tools/deplint lint`, and `diagram` with no tracked change beyond what a task regenerates;
  - `env -u TMUX -u TMUX_PANE -u CLAUDECODE -u AI_AGENT -u WISP_AGENT go test ./... -count=1` (for a task's step, its packages; the full suite once per PR, before the PR's last commit);
  - `GOOS=linux go vet ./...` and `GOOS=linux go vet -tags wisptest ./...`;
  - `mise exec golangci-lint@2.15.0 -- golangci-lint run ./...`, also with `--build-tags wisptest`;
  - `mise exec sqlc@1.31.1 -- sqlc diff`;
  - `go build .` makes `wisp`.
- **Errors are typed codes from `lib/common/errs`; only `main.go` exits.**
- **TDD** for every behaviour a task adds (the endpoints, the pins, the deplint checks). A move adds none: its tests are the ones that moved, passing.
- **The real machine:** the implementer never reads or writes `~/.local/state/wisp`, `~/.config/wisp`, `~/.claude*`, `~/Library/LaunchAgents` or `~/.local/bin/wisp`, and never runs `launchctl`.
- **Docs:** each touched package's `doc.go` and the README say what changed, in present tense.

## Review Focus

1. **A hook after the move.** Each of the 11 Claude hooks, `wisp _hook` and tmux's `wisp snapshot` give the same stdout and exit code; a panic in one still exits 0; a plain `PreToolUse` still posts nothing, and an `AskUserQuestion` one posts `needs_you (question)`. (`TestAPanicInAHookExitsZero`, root; `TestMapIsUnchangedForEverySignal`, Task 9.3; `TestAPlainPreToolUsePostsNothing`, Task 9.3; the moved hook e2e tests, Task 9.9)
2. **A broken or renamed-key `config.toml` and `wisp list`.** The warning prints once, on stderr, before the list; a file that doesn't decode fails with today's text and exit 1. (`TestListSaysABrokenConfigAsBefore`, `TestListWarnsAboutARenamedKeyOnce`, Task 9.10)
3. **`install-hooks` on a machine with no wispd yet.** Settings and skill are written, wispd is installed, then the tasks folder is trusted and task skills linked; if wispd doesn't come up, the same two warnings as today and the same exit code. (`TestInstallHooksTrustsTheTasksFolderWispdNames`, `TestInstallHooksWithWispdDownWarnsAndWritesSettings`, Tasks 9.10–9.11)
4. **An agent running a user-only command** (`db restore`, `daemon install`, `install-hooks`, `pick`, `jump`, `migrate`, `import`, `workflow cancel --abandon`) after the moves. Each is refused with the policy's text, exit 1, without reaching wispd. (`TestAgentsCantRunUserOnlyCommands`, moved to `e2e/` in Task 9.2 and covering all eight; `TestAppsImportOnlyTheTwoLocalCheckPackages`, Task 9.6)
5. **wispd's purge chore after `_purge` moves.** It still runs `wisp _purge`, which empties both trashes and logs to `purge.log`. (`TestThePurgeChoreEmptiesTheTrash`, Task 9.12)

---

## 9-1: Tests get their own homes (PR `arch/9-1-test-homes`)

### Task 9.1: `lib/testkit`

**Files:**
- Create: `lib/testkit/doc.go`, `lib/testkit/main.go` (from `command/sandbox_test.go`'s `TestMain`), `lib/testkit/wisp.go` (`builtWisp`), `lib/testkit/sandbox.go` (the rest of `sandbox_test.go`), `lib/testkit/wispd.go` (`daemon_helpers_test.go`'s `testWispd`, `testDaemon`, `testDaemonIn`, the env checks)
- Test: `lib/testkit/sandbox_test.go` (`TestSandboxDropsClaudeConfigDir`, `TestSandboxHasItsOwnWispd`), `lib/testkit/wispd_test.go` (`TestTestDaemonsWispdAsksOnlyTheTestsTmuxServer`, `TestATestsWispdReachesNeitherClaudeNorTheDesktop`), `tools/deplint/lint_test.go`
- Modify: `command/*_test.go` (call `testkit`), `tools/deplint/lint.go`, `.deplint.rules.yml`

**Interfaces:**
- Produces, in `testkit`:
  ```go
  // Main sets the test process up as TestMain did (shell variables unset, a
  // tmux socket where no server runs, a failing launchctl and claude first
  // on PATH, WISP_FAILED_START_WAIT=0s), runs m, cleans up, and returns the code.
  func Main(m *testing.M) int
  func Wisp(t testing.TB) string // the test build (-tags wisptest, -buildvcs=false), built once
  type Sandbox struct{ T *testing.T; Home string /* … today's fields, exported where tests read them */ }
  func NewSandbox(t *testing.T, config string) *Sandbox
  // Every method of today's sandbox, exported with the same name capitalised:
  // Write, Path, Run, Try, Wisp, WithoutDaemon, StartWispd, DaemonEnv, RestartWispd,
  // StopWispd, WispdFailsToStart, Socket, WispSplit, Tmux, Repo, Attach, ClientCount,
  // Pane, TypeIn, AsAgentIn, AsAgentOutlivingItsPane, AsAgentStarting, WaitFor,
  // HasRecord, HasSession, SQL, WaitForDetached.
  type Wispd struct{ /* proc */ }
  func Daemon(t *testing.T, env ...string) Wispd
  func DaemonIn(t *testing.T, home string, env ...string) Wispd
  func (w Wispd) Stop(t *testing.T)
  func (w Wispd) Log() string
  func ForbidStoreFor(args []string) []string
  ```
- In `deplint`: a `Violation{From, To, "testkit is for tests"}` for each package whose non-test `Imports` holds a `testkit` path.

- [ ] **Step 1: Write the failing test:** `TestTestkitIsOnlyImportedByTests` (deplint): a package whose `Imports` holds `wisp/lib/testkit` gets the violation; one with it only in `TestImports` or `XTestImports` gets none.
- [ ] **Step 2:** Run `go test ./tools/deplint -run Testkit -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement the check; create `lib/testkit` from the two helper files (their own tests move with them); switch `command`'s tests to `testkit` (`TestMain` becomes `os.Exit(testkit.Main(m))`); add the 9-1 rules (Decision 14).
- [ ] **Step 4:** Run `go test ./tools/deplint ./lib/testkit ./command -count=1`, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `testkit: the sandbox and the test wispd, for every package's tests`.

### Task 9.2: `e2e/`, and tests to the code they test

**Files:**
- Create: `e2e/doc.go` (package comment only), `e2e/main_test.go` (`testkit.Main`), `e2e/*_test.go` (moved), `e2e/testdata/` (moved)
- Modify: the test files of `command`, and of the domain and orchestration packages that take cases; `.github/test-shard.sh`; `.github/workflows/ci.yml` if a step names `./command`; `.deplint.rules.yml`

- [ ] **Step 1:** Save the test names: `go test -list '.*' ./command ./pick ./taskhook ./config ./log ./skill > "$SCRATCH/tests-before.txt"`, where `$SCRATCH` is a scratch folder outside the repo.
- [ ] **Step 2:** Move tests (Decision 10). A test goes to `e2e` when it calls nothing of package `command` but the sandbox; whole files where every test does (`*_e2e_test.go` mostly), single tests otherwise. A test that calls only domain or orchestration code goes to that package, or is deleted when that package already has the case. `domains_test.go`, `learn_test.go`, `real_test.go`, `tags_test.go`, `task_test.go`, `migrate_test.go`, `remove_test.go`, `rename_test.go`, `restore_test.go` and the domain-only parts of `status_test.go` are decided this way, one by one. `tags.go`, `target.go`, `task.go` go with their last tests.
- [ ] **Step 3:** Set `test-shard.sh`'s `slow` list to `./command ./e2e` (Decision 13).
- [ ] **Step 4:** Run `go test ./e2e ./command -count=1` once, the domain packages that took cases, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Check the count (Decision 11): the names in `tests-before.txt` are all found by `go test -list '.*' ./...`, less the deletions. Write the deletions, each with the test that covers it, into the PR body.
- [ ] **Step 6:** Commit: `e2e: the black-box tests; domain tests to their domains`. The PR body says: no visible change; rollback is installing the previous build.

---

## 9-2: What two sides share goes below the apps (PR `arch/9-2-shared-below`)

### Task 9.3: The process table and Claude's facts

**Files:**
- Create: `lib/common/proc/proc.go`, `lib/gateway/claude/procs.go` (`AgentArgs`, `UnderPrintRun`, `IsClaude`, `ResumedSession`), `lib/gateway/claude/trust.go`, `lib/gateway/claude/tools.go` (`ToolEvents`, `PathKey`, `MayTarget`), `lib/gateway/claude/signal.go`
- Modify: `lib/gateway/process/process.go` (`Procs`, `StartTimesOf`), `lib/domain-session/snapshot/*.go` (uses `proc.Proc`; `Procs`, `ParseProcs`, `StartTimes` go), `lib/domain-agent/harness/claude/*.go` (calls the gateway), `lib/domain-repo/permissions/route.go` (uses `claude.ToolEvents`, `claude.PathKey`), `lib/domain-status/status/claude.go` (`Map` over `SignalOf`), their callers in `apps/wispd`, `lib/` and `command`
- Test: the moved tests (`procs`, `claude`, `trust`, `MayTarget`), `lib/gateway/claude/signal_test.go`, `lib/domain-status/status/claude_test.go`, `command/status_test.go`

**Interfaces:**
- Produces:
  ```go
  // common/proc
  type Proc struct {
      PID, PPID int
      Stat      string
      Args      string
  }
  func Parse(out []byte) ([]Proc, error)        // ps's "pid ppid stat args…" lines; none is an error
  func ParseStartTimes(out []byte) map[int]string
  // gateway/process
  func Procs(ctx context.Context) ([]proc.Proc, error)
  func StartTimesOf(ctx context.Context, pids []int) map[int]string
  // gateway/claude
  type Signal int
  const (
      Nothing       Signal = iota // wisp acts on nothing in it
      Prompted                    // UserPromptSubmit
      ToolRan                     // PostToolUse; PostToolUseFailure that isn't an interrupt
      Asked                       // PreToolUse of AskUserQuestion; Notification elicitation_dialog, elicitation_url_dialog
      NeedsApproval               // PermissionRequest; Notification permission_prompt
      Answered                    // Notification elicitation_response, elicitation_complete
      Stopped                     // Stop
      StopFailed                  // StopFailure
      Started                     // SessionStart not from compaction
      Ended                       // SessionEnd
  )
  func SignalOf(event string, in Input) Signal
  func ErrorText(v any) string // status.errorText, moved
  func AgentArgs(from, panePid int, procs []proc.Proc) (owner int, args []string)
  func UnderPrintRun(from int, procs []proc.Proc) bool
  func IsClaude(args []string) bool
  func ResumedSession(args []string) string
  func TrustTasksFolder(dir string) (bool, error) // with StatePath, TrustFolder
  var ToolEvents = []string{"PreToolUse", "PostToolUse"}
  func PathKey(tool string) string // "" for a tool with no path
  func MayTarget(event string, input []byte) bool
  ```
- The hook (`command/status.go`'s `runHook`) asks `claude.SignalOf(event, in) == claude.Nothing` where it asked `status.Map(...).Kind == status.KindIgnore`.

- [ ] **Step 1: Write the failing tests:**
  - `TestSignalOfEveryEvent` (gateway/claude): a table of each event and input today's `Map` switches on, with its signal; an unknown event is `Nothing`.
  - `TestMapIsUnchangedForEverySignal` (domain-status): `Map`'s existing table passes unchanged, and a `StopFailure` with `{"error":{"type":"rate_limit"}}` is `needs_you`, `failed: rate_limit`.
  - `TestAPlainPreToolUsePostsNothing` (command): a `PreToolUse` of `Bash` sends no envelope to a `clienttest.Stub`; one of `AskUserQuestion` sends one.
  - `TestParseProcsAndStartTimes` (common/proc): today's `ParseProcs` and `StartTimes` cases.
- [ ] **Step 2:** Run `go test ./lib/common/proc ./lib/gateway/claude ./lib/domain-status/... ./command -run 'Signal|Map|PreToolUse|Parse' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement the moves of the table's first four lines (Decision 5) and switch every caller.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `gateways and common: the process table and Claude's facts, below the domains`.

### Task 9.4: git, scripts, paths, tokens, error lines

**Files:**
- Create: `lib/gateway/git/unsaved.go`, `lib/gateway/scripts/run.go` (`Run`, `HoldLock`, `ErrRunning`), `lib/common/actor/token.go`
- Modify: `lib/domain-worktree/worktree/unsaved.go` (`RefuseUnsaved` calls `git.UnsavedIn`), `lib/domain-repo/repo/repo.go` (`FindMainCheckout` goes; `MainCheckout` calls `git.MainCheckout`), `lib/domain-setup/runs/runs.go` (`Hold`, `RunScript`, `ErrRunning` go; `Lock` and the gather's lock read call the gateway), `lib/domain-task/task/rename.go` (`MovePath` goes), `lib/common/paths/paths.go` (`Moved`), `lib/domain-agent/caller/*.go` (uses `actor`'s token text), `lib/domain-orchestration/restore/plan.go` (`SkipLine` goes), `lib/common/errs` (`Line`); every caller
- Test: the moved tests, in the new packages

**Interfaces:**
- Produces:
  ```go
  // gateway/git
  type Unsaved struct{ Dirty, Unpushed int }
  func UnsavedIn(ctx context.Context, path string) (Unsaved, error)
  func MainCheckout(ctx context.Context, path string) (string, error) // FindMainCheckout
  // gateway/scripts
  var ErrRunning = errs.New(errs.Conflict, "setup is already running")
  func HoldLock(path string) (release func(), err error)
  func Run(ctx context.Context, cmds []string, env Env, logPath string, out io.Writer) (int, error)
  // common/paths
  func Moved(p, from, to string) string // task.MovePath
  // common/actor: Parse, HeldToken, HeldOf, FormatHeld, ParseHeld, as in caller today
  // common/errs
  func Line(name string, err error) string // restore.SkipLine
  ```

- [ ] **Step 1:** Move each function with its tests; update callers. No behaviour changes, so the moved tests are the tests.
- [ ] **Step 2:** Run the full suite, deplint and lint. Expected: PASS.
- [ ] **Step 3:** Commit: `gateways and common: git's unsaved work, setup's lock and script, moved paths, tokens`.

### Task 9.5: The API's words in `wire`

**Files:**
- Create: `lib/wire/vocabulary.go`, `apps/wispd/vocabulary_test.go`
- Modify: `lib/wire/task.go` (`TaskAgent.Glyph`, `TaskAgent.Said`), `lib/domain-orchestration/view/item.go` and `assemble.go` (`AgentRow.Glyph`, `AgentRow.Said`), `apps/wispd/internal/api` where it turns `view.Item` into `wire.Task`, `lib/domain-orchestration/{archive,remove,rename}/prepare.go` (their `Usage` goes), `command/*.go` (use `wire`'s words)
- Test: `apps/wispd/vocabulary_test.go`, `lib/domain-orchestration/view/assemble_test.go`, `lib/wire/wire_test.go`

**Interfaces:**
- Produces: Decision 6's constants; in `wire.TaskAgent`:
  ```go
  Glyph string `json:"glyph,omitempty"` // status.Glyph(Status, Reason): ! ? ✗ ✓ ●, "" for idle and none
  Said  string `json:"said"`            // status.Describe(Status, Reason): "needs you (approval)", "working", "no status"
  ```

- [ ] **Step 1: Write the failing tests:**
  - `TestWireVocabularyMatchesTheDomains`: each status, reason, setup state, run state, `PruneGone`, `DormantAfter`, `UsageAdd` equals its domain's; `wire.Harnesses` equals `harness.Adapters()`'s names, in order.
  - `TestAssembleGivesEachAgentItsGlyphAndWords`: agents needing approval, asking, failed, done, working, idle give `!`, `?`, `✗`, `✓`, `●`, `""`, with `needs you (approval)`, …, `idle`.
  - `TestTaskAgentRoundTrips` (wire): `glyph` and `said` survive JSON.
- [ ] **Step 2:** Run `go test ./apps/wispd ./lib/domain-orchestration/view ./lib/wire -run 'Vocabulary|GlyphAndWords|TaskAgent' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement; switch `command`'s constant uses to `wire`'s.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS; `reads.golden` and `list-json.golden` unchanged.
- [ ] **Step 5:** Commit: `wire: the API's words, pinned to the domains'; each agent's glyph and words`.

### Task 9.6: `client` holds what the apps share; the local check

**Files:**
- Create: `lib/client/reach.go`, `lib/client/applog.go`, `lib/domain-agent/caller/local.go`
- Modify: `lib/client/errors.go` (`FromWire`, `Refused`), `command/daemon_client.go`, `wireview.go`, `actor.go`, `hook_router.go`, `setup.go`, `reads.go` and their callers, `tools/deplint/lint.go`, `.deplint.rules.yml`
- Test: `lib/client/reach_test.go` (from `daemon_client_test.go`), `lib/client/errors_test.go` (from `wireview_test.go`'s `fromWire` cases), `lib/domain-agent/caller/local_test.go` (from `actor_test.go`'s in-process cases), `tools/deplint/lint_test.go`

**Interfaces:**
- Produces: Decision 9's `client` API, and:
  ```go
  // caller.Local decides who runs this process from its own evidence (the
  // environment, the process tree, tmux), with no store: User or Agent,
  // never which agent. It caches by the evidence's variables, as caller() did.
  func Local() actor.Actor
  func ForgetLocal() // tests
  ```
- In `deplint`, `localChecks = []string{"wisp/lib/domain-agent/caller", "wisp/lib/domain-platform-policy/check"}`: an app other than `apps/wispd` may import these two paths when its rules allow their units; any other domain path is still "only wispd imports domains".

- [ ] **Step 1: Write the failing tests:**
  - `TestAppsImportOnlyTheTwoLocalCheckPackages` (deplint): `apps/cli` importing `…/domain-agent/caller` passes when its rules list `domain-agent`; importing `…/domain-agent/agent` fails "only wispd imports domains" even so.
  - `TestLocalIsAnAgentUnderAnAgentsToken`, `TestLocalIsYouWithNoSignal`, `TestLocalIsCachedByItsEvidence` (caller; from `actor_test.go`).
  - `TestFromWireKeepsKnownCodes` (client; from `wireview_test.go`).
- [ ] **Step 2:** Run `go test ./tools/deplint ./lib/client ./lib/domain-agent/caller -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement; `command` calls `client.*` and `caller.Local`; `actor.go` keeps `withoutAgentVars` only. `refuse_agent_test.go`'s source scans (`TestRefuseAgentCallsMatchPolicy`, `TestEveryRefusalGoesThroughThePolicy`) read every folder that may hold a refusal: `command` now, and the apps' folders as code moves (Tasks 9.8 and 9.13 update their list).
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `client: reaching wispd, its errors and the app log, for every app; caller.Local`. The PR body says: no visible change; rollback is installing the previous build.

---

## 9-3: The picker (PR `arch/9-3-picker`)

### Task 9.7: Everything draws `wire.Task`

**Files:**
- Modify: `pick/model.go`, `pick/view.go` (`wire.Task`, `wire.TaskAgent`, `wire.TaskRepo`, `wire.TaskRun`, `wire.TaskSetup` in place of `view.*`; `wire.Status*` in place of `status.*`; an agent's and the header's glyph from `TaskAgent.Glyph`), `command/pick.go` (`pick.List.Items` is `[]wire.Task`), `command/list.go`, `info.go` (`a.Said` in place of `status.Describe`), `complete.go`, `task_skills.go`, `reads.go` (`items` returns `[]wire.Task`)
- Delete: `command/wireview.go`'s `itemOf` (`fromWire` went in Task 9.6), `reads.go`'s `itemsOf`
- Test: `pick/*_test.go` (fixtures are `wire.Task`; the order helpers sort by explicit fields, not `status.Before`), `command/pick_test.go`, `list_test.go`, `info_test.go`, `complete_test.go`

**Interfaces:**
- Consumes: `wire.TaskAgent.Glyph`, `Said`, the `wire.Status*` constants (Task 9.5).
- The header's glyph is its first agent's `Glyph` when the task is live (agents come most urgent first), as `status.Glyph(attention, Agents[0].Reason)` gave.

- [ ] **Step 1:** Rewrite the fixtures; add `TestTheHeaderGlyphIsTheFirstAgents` (pick): a live task whose first agent needs approval shows `! needs you`; a live task with no agent shows no glyph.
- [ ] **Step 2:** Run `go test ./pick ./command -run 'Pick|Picker|List|Info|Complete|Header' -count=1`. Expected: FAIL to build until Step 3.
- [ ] **Step 3:** Implement. `pick` and `command`'s reads import neither `view` nor `status`.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS; `reads.golden`, `list-json.golden` unchanged.
- [ ] **Step 5:** Commit: `pick, list, info, complete: draw wire.Task`.

### Task 9.8: The picker moves to `apps/picker`

**Files:**
- Move: `pick/` → `apps/picker/pick/`; `command/pick.go` → `apps/picker/pick.go`; `RunJump`, `RunTmuxInit` and their helpers from `command/status.go` → `apps/picker/jump.go`, `apps/picker/tmuxinit.go`; their tests (`command/pick_test.go`, `tmux_init_test.go`, the jump tests in `status_test.go`) → `apps/picker/`
- Modify: `main.go` (`pick`, `jump`, `tmux-init` call `picker.*`), `main_test.go` (`TestRunWiresHookAndDaemon`'s expectations), `apps/picker/doc.go`, `.deplint.rules.yml`, `.github/test-shard.sh`, `lib/domain-orchestration/imports_test.go` (bans `wisp/apps/...` as well)

**Interfaces:**
- Produces, in `picker`: `func RunPick(args []string) error`, `func RunJump(args []string) error`, `func RunTmuxInit(args []string) error` (today's).

- [ ] **Step 1:** Commit A, the cut: inside `command`, put the picker's runner, `jump` and `tmux-init` in files of their own that use nothing else of `command` but what Decision 9 put in `client` (copy the small helpers). Run `go test ./command ./pick -count=1`. Expected: PASS. Commit: `command: the picker's runner, jump and tmux-init stand alone`.
- [ ] **Step 2:** Commit B, the move (Decision 12): `git mv`, package clauses, imports, exports; `main.go`; rules (Decision 14, 9-3).
- [ ] **Step 3:** Run the full suite, deplint (and `diagram`), lint, `go build .`. Expected: PASS; `git diff -M --stat HEAD~1` shows renames with small changes only.
- [ ] **Step 4:** Commit: `apps/picker: the picker, jump and tmux-init move in`. The PR body says: no visible change; the running picker restarts into the new build by itself; rollback is installing the previous build.

---

## 9-4: The hooks (PR `arch/9-4-hooks`)

### Task 9.9: The hook entry points and the router move to `apps/hooks`

**Files:**
- Move: `taskhook/` → `apps/hooks/taskhook/`; `command/hookpost.go`, `hook_router.go`, `restore.go`, `hookbudget.go`, `hookbudget_wisptest.go`, and from `status.go` `RunPane`, `RunHook`, `RunStatusLine` with the token file code → `apps/hooks/`; their tests (`hookpost_test.go`, `hook_route_test.go`, `hook_router_test.go`, the hook parts of `status_test.go`, the in-process parts of `hook_e2e_test.go`) → `apps/hooks/`
- Modify: `main.go` (`hook`, `_hook`, `pane`, `status-line`, `snapshot` call `hooks.*`), `main_test.go`, `apps/hooks/doc.go`, `.deplint.rules.yml`, `.github/test-shard.sh`

**Interfaces:**
- Produces, in `hooks`: `RunHook(args []string) error`, `RunHookRouter(args []string) int`, `RunPane(args []string) error`, `RunStatusLine(args []string) error`, `RunSnapshot(args []string) error` (today's).
- `pane status`'s argument check uses `wire.Status*`.

- [ ] **Step 1:** Commit A, the cut: the hook files use nothing of `command` but `client`, `wire`, `common`, `gateway/*` and `taskhook`. Run `go test ./command ./taskhook -count=1`. Expected: PASS. Commit: `command: the hook entry points stand alone`.
- [ ] **Step 2:** Commit B, the move; `main.go`; rules (Decision 14, 9-4).
- [ ] **Step 3:** Run the full suite (with `-tags wisptest` for `./apps/hooks`), deplint, lint, `go build .`. Expected: PASS. `TestAPanicInAHookExitsZero` and the hook e2e tests in `e2e/` pass unchanged.
- [ ] **Step 4:** Commit: `apps/hooks: the hook entry points and the router move in`. The PR body says: no visible change; no `install-hooks`; rollback is installing the previous build.

---

## 9-5: wispd answers what the CLI read for itself (PR `arch/9-5-wispd-answers`)

### Task 9.10: `GET /v1/config`

**Files:**
- Create: `lib/wire/config.go`, `apps/wispd/internal/api/config.go`
- Modify: `lib/client/reads.go` (`Config`), `apps/wispd/internal/api/api.go` (the route), `command/list.go`, `info.go`, `hooks.go` (trust after wispd is installed), `apps/wispd/wispd.go` (the handler's reader)
- Test: `apps/wispd/internal/api/config_test.go`, `lib/client/reads_test.go`, `command/list_test.go`, `command/hooks_test.go`

**Interfaces:**
- Produces:
  ```go
  const PathConfig = "/v1/config" // GET: ConfigReport
  type ConfigReport struct {
      TasksDir string   `json:"tasks_dir"`
      Warnings []string `json:"warnings,omitempty"` // each a line as config.Load wrote it, newline included
      Error    string   `json:"error,omitempty"`    // why config.toml doesn't decode
  }
  func (c *Client) Config(ctx context.Context, budget time.Duration) (wire.ConfigReport, error)
  ```
- The handler reads the file at the request, at the path `config.Load` reads, with its decoder; it never touches wispd's reloaded config.

- [ ] **Step 1: Write the failing tests:**
  - `TestConfigReportsWarningsAndErrors` (api): a file with a renamed key gives its warning and `TasksDir`; one that doesn't decode gives `Error` with today's text and no warnings.
  - `TestListSaysABrokenConfigAsBefore` (command, `testkit.Daemon`): stderr `wisp: failed to load config: <err>`, exit 1, byte for byte as before.
  - `TestListWarnsAboutARenamedKeyOnce`: the warning once on stderr, then the list on stdout.
  - `TestInstallHooksTrustsTheTasksFolderWispdNames`: a config with `tasks_dir = "~/elsewhere"`; Claude's state file trusts `<home>/elsewhere`.
  - `TestInstallHooksWithWispdDownWarnsAndWritesSettings` (`launchdtest.Fake` that never starts it): settings written, the trust warning, today's exit code.
  - `TestListWithWispdDownSaysOnlyThat` (Decision 22).
- [ ] **Step 2:** Run `go test ./apps/wispd/internal/api ./lib/client ./command -run 'Config|BrokenConfig|RenamedKey|InstallHooks|WispdDownSaysOnly' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `wispd: GET /v1/config; list, info and install-hooks read config through it`.

### Task 9.11: `POST /v1/skills/link`

**Files:**
- Create: `apps/wispd/internal/api/skills.go`
- Modify: `lib/wire/task.go` (`PathLinkSkills`, `SkillsLinked`, `LinkedSkills`), `lib/client` (`LinkSkills`), `command/task_skills.go`
- Test: `apps/wispd/internal/api/skills_test.go`, `command/hooks_test.go`

**Interfaces:**
- Produces:
  ```go
  const PathLinkSkills = "/v1/skills/link" // POST, no body: SkillsLinked
  type SkillsLinked struct {
      Tasks    []LinkedSkills `json:"tasks"`              // tasks whose links changed, by name
      Warnings []string       `json:"warnings,omitempty"` // what LinkSkills wrote, a line each
  }
  type LinkedSkills struct {
      Name   string `json:"name"`
      Linked int    `json:"linked"`
  }
  func (c *Client) LinkSkills(ctx context.Context, budget time.Duration) (wire.SkillsLinked, error)
  ```
- An agent may not call it (`hooks/install`), as `install-hooks` refuses one.

- [ ] **Step 1: Write the failing tests:** `TestLinkSkillsLinksEveryTasksSkills` (api, two tasks, one with a repo skill): one `LinkedSkills{feat-x, 1}`; `TestInstallHooksSaysWhichTasksGotSkills` (command): stdout `wisp: linked 1 skill in feat-x`, as before; `TestLinkSkillsRefusesAnAgent` (api).
- [ ] **Step 2:** Run them. Expected: FAIL.
- [ ] **Step 3:** Implement; `linkEveryTaskSkills` calls the client.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `wispd: POST /v1/skills/link for install-hooks`.

### Task 9.12: add's repo and names in wispd; `_purge` and `config` into wispd

**Files:**
- Move: `config/` → `apps/wispd/internal/config/`; `command/purge.go` → `apps/wispd/purge.go`, with `purge_test.go`
- Modify: `lib/domain-repo/repo/repo.go` (`DetectRepoNameIn`), `lib/domain-orchestration/add/prepare.go` (no repos: the repo of the request's folder), `command/add.go`, `rename.go` (no name check, no repo detection), `command/move.go` (`moveDir`, from `config.MoveDir`), `main.go` (`_purge` calls `wispd.RunPurge`), `apps/wispd/internal/compose/compose.go`, `command/config_readers_test.go` (deleted: deplint now keeps config out of the CLI), `apps/wispd/testroutes_wisptest.go` (`/v1/test/chores/purge`, beside the other chores' routes), `.deplint.rules.yml`
- Test: `lib/domain-orchestration/add/prepare_test.go`, `command/add_test.go`, `e2e/purge_e2e_test.go`

**Interfaces:**
- Produces: `func DetectRepoNameIn(ctx context.Context, dir string) (string, error)`; `func RunPurge(args []string) error` in `wispd`.

- [ ] **Step 1: Write the failing tests:**
  - `TestAddWithNoReposTakesTheRepoOfTheCallersFolder` (add): `Prepare` with no repos from `<sandbox>/acme/backend` plans `backend`; from a folder in no repo, `wisp add must be run from within a git repository, or name repos with --repos`.
  - `TestABadNameIsWispdsToRefuse` (command, `clienttest.Stub` answering the add with wispd's usage error): `wisp add "a b"` prints wispd's `invalid name 'a b': …` and exits 1, and the request carried the name.
  - `TestAddReadsTheBriefBeforeWispdChecksTheName` (Decision 22).
  - `TestThePurgeChoreEmptiesTheTrash` (e2e): a removed task's folder in the trash; the chore runs (`WISP_TEST_CHORES=manual`, then `POST /v1/test/chores/purge`); the trash is empty and `purge.log` has its line.
- [ ] **Step 2:** Run `go test ./lib/domain-orchestration/add ./command ./e2e -run 'NoRepos|BadName|BriefBefore|PurgeChore' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement; move `config` and `purge.go` (each `git mv` in its own commit, Decision 12).
- [ ] **Step 4:** Run the full suite, deplint (`command` lists no domain but Decision 8's two), lint, `go build .`. Expected: PASS.
- [ ] **Step 5:** Commit: `wispd: add's repo, the name checks, _purge and the config decoder`. The PR body lists Decision 22's changes and says rollback is installing the previous build.

---

## 9-6: The CLI (PR `arch/9-6-cli`)

### Task 9.13: `command` moves to `apps/cli`

**Files:**
- Move: `command/*.go` (what is left) → `apps/cli/`; `skill/` → `apps/cli/skill/`; `log/log.go`'s `Init` and `Verbose` → `apps/cli/verbose.go` (`SetVerbose`, `Verbose`), `log/` deleted
- Modify: `main.go` (imports `apps/cli`, `apps/hooks`, `apps/picker`, `apps/wispd`; `cli.SetVerbose`), `main_test.go`, `main_store_test.go` (`TestOnlyWispdOpensTheStore`'s list), `apps/cli/doc.go`, `lib/domain-orchestration/imports_test.go` (bans `wisp/apps/...`; the old names go), `.deplint.rules.yml` (Decision 14, 9-6), `.github/test-shard.sh` (`slow` is `./e2e ./apps/cli ./apps/picker ./apps/hooks`), `.github/workflows/ci.yml` if a step names an old folder

- [ ] **Step 1:** Commit A, the cut: `agent.go`'s `exec.LookPath` is `process.LookPath`; `log` callers use `SetVerbose`/`Verbose` in a new `command/verbose.go`; the unused `log` functions go. Run `go test ./command . -count=1`. Expected: PASS.
- [ ] **Step 2:** Commit B, the move: `git mv command/* apps/cli/`, `git mv skill apps/cli/skill`; package `command` becomes `cli`, merged with `exit.go`'s; `main.go`; rules.
- [ ] **Step 3:** Run the full suite, deplint and `diagram`, lint, `go build .`, and `ls` the root. Expected: PASS; the root holds `main.go`, `argvlog.go`, `argvlog_wisptest.go`, `main_test.go`, `main_store_test.go`, `apps/`, `lib/`, `tools/`, `docs/`, `e2e/`, `notifier/` and repo files; the rules file has no `# legacy` section.
- [ ] **Step 4:** Commit: `apps/cli: the commands move in; log and skill fold into it`.

### Task 9.14: Docs, the spec, and a rehearsal

**Files:** `README.md` (every `command/…`, `pick/`, `taskhook`, `config/` path; "The daemon" names `apps/cli`'s `run_client.go`), `apps/cli/doc.go`, `apps/hooks/doc.go`, `apps/picker/doc.go` (what each is, what it may import, Decision 8's exception), `lib/testkit/doc.go`, `e2e/doc.go`, `lib/client/doc.go` (reach, the app log), `docs/design/2026-12-09-wisp-layered-architecture-design.md` ("Getting there, in stages" gains `9. **The apps take their code.** command, pick, taskhook, config, log and skill move into apps/cli, apps/hooks, apps/picker and apps/wispd; tests into lib/testkit and e2e/; the legacy rules go.`; "Layers" and "Enforcement" name Decision 8's exception and the `testkit` and `e2e` units), `DEPENDENCIES.md` (regenerated).

- [ ] **Step 1:** Write the docs.
- [ ] **Step 2: Rehearse** in a sandbox (scratch `HOME`, private `-L` tmux server, the test build, `testkit`'s wispd, no claude window): `wisp add`, `wisp list`, `wisp info`, `prefix + s`, `wisp jump`, a recorded hook payload through `wisp hook claude UserPromptSubmit`, `wisp _hook` on a recorded `PreToolUse`, `wisp remove`; a bad `config.toml` and `wisp list`; `wisp help`. Each says what it said on `b8b3eba5`'s build, side by side.
- [ ] **Step 3:** Commit: `docs: stage 9, the apps hold their code`. The PR body says: no visible change beyond 9-5's; no `install-hooks`; rollback is installing the previous build.

---

## Questions for the owner

1. **Agent refusals made before wispd is reached** (`db restore`, `daemon install|uninstall`, `install-hooks`, `pick`, `jump`, `migrate`, `import`, `workflow cancel --abandon`). Three of them run with wispd down, so they can't ask it. Recommended: **keep the local check, and let the apps import exactly `domain-agent/caller` and `domain-platform-policy/check`** (Decision 8), an exception deplint names. The alternative is a list of user-only actions in `wire` beside the policy file: two places for one rule.
2. **Where the black-box tests live.** Recommended: **`e2e/` at the root**, test files only, allowed to read the database through the domains. `tools/e2e` keeps the root list you gave but files a test suite under tools; rewriting the tests to use only SQL and the binary would let them live in `apps/cli`, at the cost of rewriting every sandbox test that seeds or reads the database through a domain.
3. **Decision 22's visible changes**, all only when wispd is down or with two errors at once: a bad name or no repo now says wispd isn't answering; a missing brief's error comes before a bad name's; `list` and `info` with wispd down no longer print `config.toml`'s warnings first. Recommended: **accept them**; the alternative keeps the name and repo rules in the CLI as well as in wispd.
4. **The root after stage 9.** `SKILL.md` moves to `apps/cli/skill/SKILL.md` (`go:embed` needs it beside its package), and `notifier/` (Swift, its own build) stays at the root. Recommended: **yes to both**; a root `skill/` would have to stay a Go package for the embed, and moving `notifier/` belongs with a change to its build.

## Answers (owner, 2026-12-15)

1. **Refusals:** keep the local check. The apps may import exactly `domain-agent/caller` and `domain-platform-policy/check`, as a named deplint exception (Decision 8).
2. **Black-box tests:** `e2e/` at the root.
3. **Decision 22's visible changes:** accepted.
4. **The root:** `SKILL.md` moves to `apps/cli/skill/`; `notifier/` stays at the root.

Execution: subagent-driven, one PR per section, merged and installed after each as in 7b and 8; review questions are ruled and noted.
