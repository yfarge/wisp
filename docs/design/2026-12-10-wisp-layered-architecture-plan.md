# wisp layered architecture: implementation plan, stages 1 and 2

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Lay down the package structure the design describes, with a lint tool that enforces it (stage 1), then move every outside command wisp runs behind `gateway/*` packages (stage 2), with no change to what wisp does.

**Architecture:** Stage 1 adds empty domain, platform, gateway, `wire`, `client` and `common` packages, a `tools/deplint` command that checks imports against rules files, the rules files, generated diagrams and a CI step. Today's packages keep working and are listed in the rules as they are; each later stage shortens that list. Stage 2 moves the code that runs tmux, git, Claude, scripts, the notifier and OS tools into gateways, and shrinks the list of packages allowed to import `os/exec` to the gateways and tools.

**Tech Stack:** Go 1.26 (module `wisp`), `gopkg.in/yaml.v3` (new, for rules files), golangci-lint v2.15.0, tmux on a private socket in tests.

**Spec:** `docs/design/2026-12-09-wisp-layered-architecture-design.md`. Read its "Layers", "Enforcement", "Domains and what each owns" and "Gateways" sections before any task. Stages 3 to 8 are planned in their own plan files once stage 2 is merged into the stack, because their tasks depend on the shapes stages 1 and 2 leave.

**Delivery:** each stage is one PR on yfarge/wisp. Stage 1's branch `arch/1-structure` starts from `origin/main`; stage 2's branch `arch/2-gateways` starts from stage 1's head and its PR is based on `arch/1-structure`. Nothing is merged by the agent.

## Global Constraints

- Behaviour doesn't change in stages 1 and 2: same tmux arguments (including `=name:` targets and the `.` renaming), same git arguments, same environment passed to scripts and hooks, same files written. Moves only.
- `go test ./... -count=1` passes on macOS, and `golangci-lint run` (v2.15.0, run locally as `mise exec golangci-lint@2.15.0 -- golangci-lint run`, with `GOOS=darwin`) is clean.
- Tests never run tmux against the default server (they set `WISP_TMUX_SOCKET`) and never signal processes they didn't start. Never `pkill` or `killall` by pattern.
- Don't touch `prototype/`, the untracked `GLOSSARY.md`, `~/.local/bin/wisp`, `~/.local/state/wisp`, `~/.claude/settings.json`, `~/.claude.json` or `~/.config/wisp`.
- Words: use the design's names (domain, gateway, workflow, activity, run, turn, caller, members, subtasks, display id, qid). Plain, direct comments.
- Commits end with `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`. PR bodies end with `🤖 Generated with [Claude Code](https://claude.com/claude-code)`. Never force-push.
- The only new dependency is `gopkg.in/yaml.v3`.

## Review Focus

1. **Darwin-only files**: wisp is macOS-only and some files are darwin-only. `deplint lint` must list packages as `GOOS=darwin` sees them, even when run on Linux in CI. Test in Task 1.
2. **Private tmux socket**: after the move, every tmux call still honours `WISP_TMUX_SOCKET`, including `attach-session` through `syscall.Exec`. Test in Task 5.
3. **Detached children**: processes wisp starts and lets go (`_purge`, `_notify`, `_watch-agent`) keep `Setsid: true` and are released, so they outlive the command. Test in Task 7.
4. **Hook environment**: repo hook commands still get the same variables (`hook.Env` plus the inherited environment minus the agent variables). Test in Task 8.
5. **Stale diagrams**: a rules change without regenerated READMEs fails CI. Test in Task 2 and the CI step in Task 4.

---

## Stage 1: structure and deplint (branch `arch/1-structure`)

### Task 1: `tools/deplint lint`

**Files:**
- Create: `tools/deplint/main.go`, `tools/deplint/rules.go`, `tools/deplint/lint.go`, `tools/deplint/golist.go`
- Test: `tools/deplint/lint_test.go`
- Modify: `go.mod`, `go.sum` (add `gopkg.in/yaml.v3`)

**Interfaces:**
- Produces:
  - `type Rules struct { Allow map[string][]string \`yaml:"allow"\`; Exec []string \`yaml:"exec"\` }`. Root file `.deplint.rules.yml`; per-domain files `<domain dir>/.deplint.rules.yml` use only `allow`, keyed by folder name. `'-'` in a list means none. Entries may end in `/*` or `-*` as a glob (`gateway/*`, `domain-platform-*`), matched with `path.Match`.
  - `type Package struct { ImportPath string; Imports []string }`
  - `func UnitOf(importPath string) (unit, folder string)`: for `wisp` returns `("main", "")`; for `wisp/apps/x/...`, `wisp/gateway/x/...`, `wisp/common/x/...`, `wisp/tools/x/...` the unit is the first two segments; otherwise the first segment. `folder` is the segment after a `domain-*` unit (empty otherwise).
  - `func Lint(root Rules, domains map[string]Rules, pkgs []Package) []Violation` where `type Violation struct { From, To, Why string }`, sorted by From then To.
  - `func loadPackages() ([]Package, error)` runs `go list -json ./...` with `GOOS=darwin` set in the child's environment and decodes the stream; test imports are ignored.
  - CLI: `go run ./tools/deplint lint` prints one line per violation (`<from> imports <to>: <why>`) and exits 1 if any.

Checks, each with its own `Why` text:
1. A unit with Go packages that has no `allow` entry: "no rules for this unit".
2. An import of another `wisp/...` unit not matched by the importer's `allow` list: "not allowed by .deplint.rules.yml".
3. Inside one `domain-*` unit, an import between folders not allowed by that domain's rules file: "not allowed by <domain>/.deplint.rules.yml".
4. A cycle in the root rules or in a domain's rules, after expanding globs against the units that exist: "rules cycle: a -> b -> a".
5. `gateway/x` importing `gateway/y`: "gateways never import each other", even if the rules allow it.
6. An `apps/*` unit other than `apps/wispd` importing a `domain-*` unit: "only wispd imports domains", even if the rules allow it.
7. A package importing `os/exec` whose unit isn't matched by `exec`: "only gateways run commands".

- [ ] **Step 1: Write the failing tests**, table tests on `Lint` with hand-built `Rules` and `[]Package`, one per check: `TestUnknownUnit`, `TestImportNotAllowed`, `TestGlobAllows` (`gateway/*` allows `wisp/gateway/tmux`), `TestDashNoneAllowsNothing`, `TestDomainFolderRule`, `TestRulesCycle` (expects `Why` to contain `a -> b -> a`), `TestGatewaysNeverImportEachOther`, `TestOnlyWispdImportsDomains`, `TestExecOnlyInAllowedUnits`, plus `TestUnitOf` covering `wisp`, `wisp/command`, `wisp/apps/cli`, `wisp/gateway/tmux/sub`, `wisp/domain-task/members` (→ `domain-task`, `members`), `wisp/domain-platform-events/log`. And `TestLoadPackagesSeesDarwin`: `loadPackages` on this repo returns `wisp/command` with `os/exec` among its imports and sets `GOOS=darwin` (inject the environment through a package variable the test can read).
- [ ] **Step 2:** `go test ./tools/deplint/ -count=1` fails: `Lint` undefined.
- [ ] **Step 3:** Implement the files above. Cycle detection is a depth-first search over the expanded rules graph; report the first cycle found, in path order.
- [ ] **Step 4:** `go test ./tools/deplint/ -count=1` passes. `go vet ./tools/...` is clean.
- [ ] **Step 5:** Commit: `deplint: lint imports against rules files`.

### Task 2: `tools/deplint diagram`

**Files:**
- Create: `tools/deplint/diagram.go`
- Test: `tools/deplint/diagram_test.go`

**Interfaces:**
- Consumes: `Rules` from Task 1.
- Produces:
  - `func Diagram(r Rules) string`: Mermaid, in this exact shape: first line `%%dep`, then `graph TD`, `  subgraph " "`, one `  a --> b` line per allowed edge sorted by `a` then `b`, a bare `  a` line for a key whose list is `'-'`, then `  end`. Globs are written as given.
  - `func ReplaceDiagram(readme, diagram string) (string, error)`: replaces the body of the fenced block that starts with "```mermaid" followed by a `%%dep` line, up to its closing fence. Error `no %%dep diagram block` if absent.
  - CLI: `go run ./tools/deplint diagram` rewrites the block in each `domain-*/README.md` from that domain's rules, and writes `DEPENDENCIES.md` at the root: a title line `# Package dependencies`, one sentence saying it's generated by `go run ./tools/deplint diagram` from `.deplint.rules.yml`, then the root rules' diagram in a mermaid block.

- [ ] **Step 1: Write the failing tests:** `TestDiagramSortsEdges`, `TestDiagramDashIsBareNode`, `TestReplaceDiagramKeepsTheRest` (text before and after the block is unchanged byte for byte), `TestReplaceDiagramMissingBlock`, `TestDiagramIsStable` (two calls give the same string).
- [ ] **Step 2:** `go test ./tools/deplint/ -run Diagram -count=1` fails.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Tests pass.
- [ ] **Step 5:** Commit: `deplint: generate dependency diagrams for READMEs and DEPENDENCIES.md`.

### Task 3: The package skeleton and its rules

**Files:**
- Create, each with a `doc.go` holding only a package comment that says what the package will own (one or two sentences, from the spec's ownership table):
  - `apps/wispd`, `apps/cli`, `apps/hooks`, `apps/picker`, `wire`, `client`
  - `domain-orchestration/{add,archive,remove,rename,restore,resume,migrate,prune,view}`
  - `domain-status/{status,history,notify}`
  - `domain-agent/{agent,conversation,turn,harness,caller}`
  - `domain-task/{task,members,subtasks}`
  - `domain-setup/{ports,runs}`
  - `domain-worktree/{worktree,trash}`
  - `domain-session/{session,pane,snapshot}`
  - `domain-repo/{repo,scripts,permissions}`
  - `domain-platform-workflow/{run,activity,lock}`, `domain-platform-notification/{channel,desktop}`, `domain-platform-events/{log,consumer}`, `domain-platform-policy/{policy,check}`, `domain-platform-config/config`
  - `gateway/{tmux,git,claude,scripts,notify,sqlite,launchd,process}`: in this task only `gateway/sqlite` and `gateway/launchd` get a `doc.go`; the others are created in stage 2 when code moves in.
  - `common/actor`, `common/qid`
- Create: `domain-*/README.md` (13 files): a `# <domain>` title, a hand-written section of 3 to 6 lines saying what the domain is, what it owns and what it doesn't (from the spec's ownership table and the design page's cards), then `## Dependency diagram` with an empty `%%dep` mermaid block for Task 2's tool to fill.
- Create: `domain-*/.deplint.rules.yml` (13 files), folder rules copied from the spec's ownership table and these folder graphs: orchestration `prune: [archive, remove]`, others `'-'`; status `history: [status]`, `notify: [status]`, `status: ['-']`; agent `conversation: [agent, harness]`, `turn: [agent, harness]`, `caller: [agent, harness]`, `agent: [harness]`, `harness: ['-']`; task `members: [task]`, `subtasks: [task]`; setup `runs: [ports]`; worktree `trash: [worktree]`; session `pane: [session]`, `snapshot: [session]`; repo `scripts: [repo]`, `permissions: [repo]`; platform-workflow `run: [activity]`, `activity: ['-']`, `lock: ['-']`; platform-notification `desktop: [channel]`; platform-events `consumer: [log]`; platform-policy `check: [policy]`; platform-config `config: ['-']`.
- Create: `.deplint.rules.yml` at the root.
  - New units, edges from the spec's "Layers" mermaid graph, plus: every `domain-*` unit may import `gateway/*` and `common/*`; `domain-status` may also import `domain-session` (focus); `wire` imports `common/*`; `client` imports `wire`, `common/*`; `apps/cli`, `apps/hooks`, `apps/picker` import `wire`, `client`, `common/*`; `apps/wispd` imports every `domain-*`, `domain-platform-*`, `wire`, `gateway/*`, `common/*`; `gateway/*` imports `common/*`; `common/*` imports `'-'`; `tools/deplint` imports `'-'`.
  - Legacy units: every package that exists today (`main`, `claude`, `command`, `config`, `event`, `hook`, `log`, `notify`, `pick`, `restore`, `scripts`, `session`, `setup`, `skill`, `status`, `store`, `task`, `taskhook`, `tmux`, `worktree`), each allowed exactly its current `wisp/...` imports, under a comment `# legacy: today's packages, as they are; each stage shortens this list`.
  - `exec:` lists `gateway/*`, `tools/*`, and today's units that import `os/exec`: `command`, `config`, `hook`, `notify`, `pick`, `setup`, `tmux`, `worktree`.
- Create: `DEPENDENCIES.md` (generated).

- [ ] **Step 1:** Create the packages, READMEs and rules files.
- [ ] **Step 2:** `go run ./tools/deplint lint` prints nothing and exits 0. If it reports a legacy import you didn't list, list it; don't change code.
- [ ] **Step 3:** `go run ./tools/deplint diagram`, then check `domain-agent/README.md`'s block lists `caller --> agent` and `DEPENDENCIES.md` exists.
- [ ] **Step 4:** `go build ./... && go test ./... -count=1` pass.
- [ ] **Step 5:** Commit: `structure: empty domain, platform, gateway and app packages with rules and READMEs`.

### Task 4: CI

**Files:**
- Modify: `.github/workflows/ci.yml` (the `lint` job)

- [ ] **Step 1:** Add a step after golangci-lint named `deplint`, with `env: GOOS: ""` on the step so `go run` builds for the runner (the tool itself lists packages as darwin):
  ```
  go run ./tools/deplint lint
  go run ./tools/deplint diagram
  git diff --exit-code -- DEPENDENCIES.md '*.deplint.rules.yml' '*/README.md'
  ```
- [ ] **Step 2:** Check locally: run the three commands, then change one domain's rules file and confirm the `git diff --exit-code` line fails after `diagram`; restore the file.
- [ ] **Step 3:** `mise exec actionlint@1.7.12 -- actionlint .github/workflows/ci.yml` is clean; `mise exec golangci-lint@2.15.0 -- golangci-lint run` (with `GOOS=darwin`) is clean.
- [ ] **Step 4:** Commit: `ci: run deplint and check generated diagrams are current`.

---

## Stage 2: gateways (branch `arch/2-gateways`, from stage 1's head)

In every task of this stage: move code without changing the arguments it passes to the outside program. Existing tests move with the code they test. After each task, update the root rules' legacy entries for the packages whose imports changed (`go run ./tools/deplint lint` shows what), and run `go run ./tools/deplint diagram`.

### Task 5: `gateway/tmux`

**Files:**
- Move: `tmux/tmux.go`, `tmux/tmux_test.go` → `gateway/tmux/` (`git mv`), package name stays `tmux`.
- Modify: every importer of `wisp/tmux` (`command/*.go`, `pick/data.go`, `setup/setup.go`) to `wisp/gateway/tmux`.
- Modify: callers of `tmux.Run(...)` and `tmux.Output(...)` with raw arguments (in `command/pick.go`, `restore.go`, `migrate.go`, `status.go`, `remove.go`, `task.go`, `setup.go`, `prune.go`, `info.go`, `pick/data.go`).

**Interfaces:**
- Produces: one exported function in `gateway/tmux` per distinct tmux command those callers run, named for what it does (for example `ListSessions() ([]SessionInfo, error)`, `KillWindow(target string) error`, `DisplayMessage(target, format string) (string, error)`), each running exactly the arguments the caller ran before. `Run` and `Output` become unexported (`run`, `output`), so no package outside the gateway can pass tmux raw arguments.

- [ ] **Step 1: Write the failing test** `TestAttachUsesPrivateSocket` in `gateway/tmux`: with `WISP_TMUX_SOCKET=/x/y`, the argv the attach path builds (factor `attachArgv(name string) []string` out of `AttachOrSwitch`) starts with `tmux -S /x/y attach-session -t =<name>:`… as today's code builds it. Also `TestNoRawTmuxOutsideGateway`: parse every non-test `.go` file outside `gateway/` with `go/parser` and fail on any selector `tmux.Run` or `tmux.Output`.
- [ ] **Step 2:** Both fail (`attachArgv` undefined; raw calls exist).
- [ ] **Step 3:** `git mv` the package, add the named functions, rewrite the callers, unexport `Run`/`Output`.
- [ ] **Step 4:** `go test ./... -count=1` passes; `go run ./tools/deplint lint` passes after updating the rules (`tmux` legacy unit removed, importers now list `gateway/tmux`).
- [ ] **Step 5:** Commit: `gateway/tmux: move the tmux package and name every command it runs`.

### Task 6: `gateway/git`

**Files:**
- Create: `gateway/git/git.go`, `gateway/git/git_test.go`
- Modify: `worktree/worktree.go`, `worktree/branch.go`, `config/repo.go`, `pick/data.go`, `command/rename.go`, `command/remove.go`, `command/migrate.go`, `command/store.go`, `command/pick.go`

**Interfaces:**
- Produces: one function per git operation those files run, keeping each call's exact arguments and its use of `Output`, `CombinedOutput` or `Run`. At least: `WorktreeRepair(repoDir, path string) ([]byte, error)`, `RenameBranch(dir, from, to string) ([]byte, error)`, `RefExists(repoDir, ref string) bool`, `StatusPorcelain(path string) ([]byte, error)`, `UnpushedCount(path string) ([]byte, error)`, `OnBranch(path string) bool`, `CommonDir(dir string) ([]byte, error)` (empty `dir` means the current directory, for `config/repo.go`), `RemoteURL(path string) ([]byte, error)`, `LastCommitUnix(path string) ([]byte, error)`, plus whatever `worktree/` runs (worktree add/remove/list/prune, branch checks), named the same way.

- [ ] **Step 1: Write the failing tests** in `gateway/git` against a temp repo made with `git init` in `t.TempDir()`: `TestRefExists`, `TestStatusPorcelainShowsUntracked`, `TestOnBranchFalseWhenDetached`, `TestCommonDirOfWorktree` (a worktree's common dir is the main repo's `.git`), `TestLastCommitUnix`.
- [ ] **Step 2:** Fail: package empty.
- [ ] **Step 3:** Implement and rewrite the callers; their own tests keep passing unchanged.
- [ ] **Step 4:** `go test ./... -count=1` and deplint pass; `worktree`, `config` and `pick` drop out of the rules' `exec` list if they no longer import `os/exec`.
- [ ] **Step 5:** Commit: `gateway/git: run every git command through one package`.

### Task 7: `gateway/process`

**Files:**
- Create: `gateway/process/process.go`, `gateway/process/process_test.go`
- Modify: `command/status.go`, `command/restore.go`, `command/remove.go`, `command/migrate.go`, `command/prune.go`, `command/setup.go`, `command/purge.go`, `command/pick.go`

**Interfaces:**
- Produces:
  - `Table() ([]byte, error)` (`ps -A -o pid=,ppid=`), `TableWithArgs() ([]byte, error)` (`ps -A -o pid=,ppid=,stat=,args=`), `StartTimes(pids []string) ([]byte, error)` (`ps -o pid=,lstart= -p …`), `Listening(base int) ([]byte, error)` (`lsof -nP -t -iTCP:base-base+9 -sTCP:LISTEN`), `Cwds(pids []string) ([]byte, error)` (`lsof -a -d cwd -p … -Fpn`), `DiskKB(path string) ([]byte, error)` (`du -sk`), `Stty(args ...string) (string, error)` (stdin is the terminal, as today).
  - Running wisp itself: `Self() string` (today's `exe()`), `RunSelf(args ...string) ([]byte, error)` (combined output), `StartSelf(args ...string) (*exec.Cmd, error)` (for callers that set stdout or wait), and `SpawnDetached(argv []string) error`, which sets `SysProcAttr{Setsid: true}`, starts, and releases, as `_purge`, `_notify` and `_watch-agent` do today.

- [ ] **Step 1: Write the failing tests:** `TestSpawnDetachedSetsSetsid` (factor `detachedCmd(argv []string) *exec.Cmd` and assert `SysProcAttr.Setsid`), `TestSpawnDetachedOutlivesParent` (spawn `sh -c 'sleep 1; touch <tmp>/done'` and wait for the file, polling up to 5 s; the test never signals it), `TestListeningEmptyWhenFree` (a port range nothing listens on returns no pids).
- [ ] **Step 2:** Fail.
- [ ] **Step 3:** Implement and rewrite the callers.
- [ ] **Step 4:** `go test ./... -count=1` and deplint pass.
- [ ] **Step 5:** Commit: `gateway/process: ps, lsof, du, stty and starting wisp itself`.

### Task 8: `gateway/notify`, `gateway/scripts`, `gateway/claude`

**Files:**
- Move: `notify/` → `gateway/notify/` (`git mv`).
- Move: `hook/` → `gateway/scripts/` (`git mv`, package renamed `scripts`); move the command runner in `command/hook_router.go` (the `sh -c` / argv `exec.CommandContext` around line 249) into `gateway/scripts` as `func HookCommand(ctx context.Context, command string, args []string) *exec.Cmd`; move the script-running part of `setup/setup.go` that uses `os/exec` there too if it starts processes (it only checks `*exec.ExitError` today: switch that to `errors.As` on an interface or a helper `scripts.ExitCode(err error) (int, bool)` so `setup` drops `os/exec`).
- Split `claude/claude.go`: the parts in Claude's own terms move to `gateway/claude/` (`Input`, `ParseInput`, `TranscriptInfo`, `ReadTranscript`, `FindTranscript`, `Agent`, `ParseAgents`, and a new `ListAgents(ctx context.Context) ([]byte, error)` running `claude agents --json`, moved from `command/status.go:510`). The parts that turn them into wisp statuses (`Kind`, `Action`, `Map`, `Correct`, `PaneOf`) move into `status/claude.go`; the `claude/` directory is removed. Tests split the same way.

**Interfaces:**
- Produces: `gateway/notify` (unchanged API: `Note`, `Notifier`, `FromEnv`), `gateway/scripts` (today's `hook` API: `Env`, `Resolve`, `Run`, `Command`, plus `HookCommand`, `ExitCode`), `gateway/claude` (as listed), `status.Map`, `status.Correct`, `status.PaneOf`, `status.Action`, `status.Kind`.

- [ ] **Step 1: Write the failing test** `TestHookEnvUnchanged` in `gateway/scripts`: `Env{...}.Vars()` and `Command(...)`'s environment equal a fixed expected list for a fixed input (copy today's behaviour: the inherited environment minus the agent variables, plus the `WISP_*` variables), and `TestHookCommandShellAndArgv` (a command with no args runs through `sh -c`; with args runs directly).
- [ ] **Step 2:** Fail: package doesn't exist yet.
- [ ] **Step 3:** Move and split; update importers.
- [ ] **Step 4:** `go test ./... -count=1` and deplint pass.
- [ ] **Step 5:** Commit: `gateways: notify, scripts and claude move behind gateway/`.

### Task 9: Only gateways run commands

**Files:**
- Modify: `.deplint.rules.yml` (the `exec` list becomes `gateway/*` and `tools/*` only; legacy units updated), `DEPENDENCIES.md`
- Modify: any remaining non-gateway file importing `os/exec` (deplint lists them).

- [ ] **Step 1:** Shrink the `exec` list; `go run ./tools/deplint lint` lists what's left.
- [ ] **Step 2:** Move each remaining call into the gateway that owns its program (tests may keep importing `os/exec`; deplint ignores test imports).
- [ ] **Step 3:** `go run ./tools/deplint lint` clean; `go run ./tools/deplint diagram`; `go test ./... -count=1`; `mise exec golangci-lint@2.15.0 -- golangci-lint run` with `GOOS=darwin`.
- [ ] **Step 4:** Build a binary to a temp path (`go build -o "$TMPDIR/wisp-stage2" .`) and run `wisp-stage2 list` with `HOME`, `WISP_STATE_DIR` and `XDG_STATE_HOME` pointed at a fresh temp folder, `WISP_TMUX_SOCKET` at a temp socket and `WISP_NOTIFIER=off`; it prints an empty list and exits 0. Never run it against the real state or install it.
- [ ] **Step 5:** Commit: `deplint: only gateways may run outside commands`.
