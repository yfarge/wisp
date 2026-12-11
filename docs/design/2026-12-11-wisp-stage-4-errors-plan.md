# wisp stage 4: errors instead of exits

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** No code below the apps exits the process. Today's failures become typed errors with a code. `main.go` is the one place that turns an error into an exit code and the text on stderr, through a table in `apps/cli`. What you see and the exit codes stay byte for byte the same, except where Decisions 8 and 11 say otherwise.

**Architecture:** Four PRs. Each is merged and installed before the next starts, and each leaves wisp working.
- **4a, foundations** (Tasks 77–81):
  - a golden file pins today's exit code, stdout and stderr for 64 failing and background invocations;
  - `lib/common/errs` holds the codes and the error type;
  - lib's user-facing errors get their codes, and `wire` spells its codes through `errs`;
  - `apps/cli` maps a code to an exit code and renders the message;
  - `main.go` dispatches from `run`, which returns the exit code, and calls `os.Exit` once; `daemon`, `_daemon` and `_hook` return their codes to it.
- **4b, helpers and the small commands** (Tasks 82–85):
  - `openStore`, `loadConfig`, `refuseAgent`, the `must*` target lookups and the other helpers that exit return errors;
  - target lookup errors get codes;
  - the read-only commands and the small writers return errors.
- **4c, the task lifecycle** (Tasks 86–89): `add`, `resume` and its restore, `rename`, `setup`.
- **4d, removal, migrate, background, and the guard** (Tasks 90–93):
  - `remove` and `_cleanup`, `migrate` and `_migrate`, and the hook, pane, purge and picker commands;
  - `fatal` and its stand-ins are deleted;
  - a test fails on any `os.Exit` outside `main.go`.

**Tech Stack:** Go 1.26, `errors.Is`/`errors.As`, `go/ast` for the guard test, the existing sandbox (`command/sandbox_test.go`, a private `-L` tmux server per test), `tools/deplint`.

**Spec:** `docs/design/2026-12-09-wisp-layered-architecture-design.md`:
- "Writing: workflows": "No code below the apps exits the process. Failures are typed errors with a code (`not_found`, `refused_for_agent`, `conflict`, `parked`, ...). The daemon returns them over the API; the CLI maps each code to an exit code and message."
- "Getting there, in stages", item 4: "Errors instead of exits in the moved code; apps own exit codes."
- "Left to the builder": "The exact typed error codes and their exit codes." Decisions 2 and 3 make that call.
- "Layers" and "Domains and what each owns": `common` has "no business meaning", `wire` holds "the API's request, response, event and error types".
- "Goals": "Hooks never block or fail an agent, even when the daemon is down."

The previous plan is `2026-12-11-wisp-stage-3f-tasks-scope-notify-plan.md` (tasks 61–76), whose shape this one follows. Task numbers continue from 77.

**Starts after:** 3f, merged. On 2026-12-11, `origin/main` was `a1fbdd7` (`Merge pull request #33 from yfarge/arch/3f-notify`). Branches, each from `origin/main` after the previous one merges: `arch/4a-errors`, `arch/4b-errors-helpers`, `arch/4c-errors-lifecycle`, `arch/4d-errors-background`. Paths are from the repo root. The repo has no `CLAUDE.md` or `AGENTS.md`.

## What was measured on `a1fbdd7`

| Where | Count | What they are |
|---|---|---|
| `os.Exit` in `command/` | 34 | 24 print a usage text and exit 1; 6 exit 1 silently because the command has already said why; 1 exits 0 (`MoveFromWs` for a background command); 2 pass on a code (`RunDaemon`, `RunHookRouter`); 1 is `fatal` itself |
| `fatal(` calls in `command/` | 132 | in 25 files; 76 print an error as it is (`fatal("%v", err)`), 56 print their own text |
| `must*` calls in `command/` | 13 | `mustChange` 7, `mustTarget` 4, `mustWorktree` 2 |
| `fatal` and `must*` definitions | 4 | `fatal` (`helpers.go`), `mustTarget`, `mustChange`, `mustWorktree` (`target.go`) |
| Helpers that exit for their callers | 12 | `openStore` (22 callers), `loadConfig` (19), `refuseAgent` (20), `isRepoName` (4, two of them inside `resolveTarget`, which returns errors), `beginSetup` (4, one inside `buildSession`, which returns errors), `currentTaskName`, `claudeSettingsPath`, `printJSON`, `adoptWorktrees`, `spawnCleanup`, `spawnMigrate`, `cleanup` |
| `onFatal` | 2 setters | `_cleanup` and `_migrate` also show the failure in tmux, since nobody watches their log |
| `os.Exit` in `main.go` | 3 | line 69 (no arguments: usage, exit 0), line 138 (`_daemon`: `wispd.ExitCode`, 0, 75 or 1), line 144 (unknown command: exit 1) |
| `must*` and `panic` in `lib/` | none exit on input | `check.mustLoad()` (the embedded policy file), `uuid.MustParse` in `qid.UUID` (only after the pattern matched), 2 `sqlite.MustRegister…` at init, 4 `regexp.MustCompile` on literals, `panic` on `crypto/rand` failing in `qid`, and `testenv`'s panics (test support). `tasktest.MustAdd` is a test helper. |
| `os.Exit` in `pick/`, `taskhook/`, `config/`, `apps/`, `lib/` | 0 | |

What tests pin today:
- **Exit status.** Only "exit status 1" is pinned: `done_test.go` (3 tests) and `scope_e2e_test.go`'s `refused`. `hook_router_e2e_test.go` pins the router's codes. `daemon_e2e_test.go` pins `wispd`'s.
- **Messages.** These are pinned:
  - every refusal (`refuse_agent_test.go`, `scope_e2e_test.go`, `user_only_e2e_test.go`, `subtask_e2e_test.go`, `about_test.go`, `migrate_e2e_test.go`, `agent_e2e_test.go`);
  - `resolveTarget`'s texts (`target_test.go`, as returned errors);
  - `you're not in a task; name one` and `a task is marked whole…` (`done_test.go`);
  - `--brief is only for a new task` (`brief_test.go`);
  - the `add` and `done` usage texts (`add_e2e_test.go`, `done_test.go`);
  - the usage block (`main_test.go`).

  Every other text and exit code is unpinned. Task 77 pins them.

Appendix A lists every site, the code it gets, and what pins it.

## Decisions

1. **Typed errors live in `lib/common/errs`.**
   - Every layer constructs them: domains, the command code, the apps.
   - `common` imports nothing and has "no business meaning", and an error code is plumbing, like `Actor`.
   - `wire` keeps the form that crosses the socket (`wire.Error{Code, Message}`). Stage 7's client turns a `wire.Error` back into an `*errs.Error` with the same code, so the CLI's one mapping serves both in-process and daemon calls.
   - The package name `errs` avoids shadowing `errors`.
2. **Five codes, no more.** Each is a kind of failure a caller could act on differently.

   | Code | Meaning |
   |---|---|
   | `usage` | The arguments are wrong: a usage text, or a target of the wrong kind |
   | `not_found` | What the arguments name, or the current task or pane, doesn't exist |
   | `refused_for_agent` | The policy refuses the caller |
   | `conflict` | The state stands in the way; changing it first lets the command through |
   | `internal` | Anything else: git, tmux, files, the database, the config. An error without a code is `internal`. |

   - `parked` comes with stage 6's workflows and `unavailable` with stage 7's client. Nothing returns them before then, so they aren't declared now.
   - `wire`'s `not_owner` and `api_mismatch` are about the socket, not a command, and stay `wire`'s.
3. **Every code exits 1.** This is the exit-code call the design leaves to the builder. The reasons:
   - **It is what every failure exits with today.** Byte-identical behaviour is this stage's rule.
   - **Nothing reads more than zero or non-zero.**
     - The picker runs `wisp remove|archive|setup|resume|add` as children and reads only `err != nil` and the last line of their output (`runWs`, `lastLine`).
     - Agents read stderr.
     - tmux's `run-shell` shows "returned N" for any non-zero N.
     - Tests pin "exit status 1".
   - **2 is taken.** Claude Code reads a hook's exit 2 as "block". Go's own `flag` package and shell builtins exit 2 for usage, so a usage code of 2 would let a misconfigured `wisp hook` block Claude.
   - **sysexits (64–78) has no reader here.** The only non-1 code wisp uses on purpose is 75, which `wispd` gives launchd for "start me again", and it stays.
   - **The code is still carried.** It is in every error, in tests, and on the wire in stage 7. Telling callers apart later means changing one row of `cli`'s table.
4. **The exits that aren't a command's error stay, all in `main.go`:**
   - `wisp` with no arguments, or `help`/`--help`/`-h`: the usage block on stdout, exit 0.
   - An unknown command: `unknown command: <x>` and a blank line on stderr, then the usage block on stdout, exit 1. Stderr is written first, as today.
   - `_daemon`: `wispd.ExitCode` (0, 75 or 1), for launchd.
   - `_hook`: the router's answer to Claude Code. That is 0 for the router's own failures, or a repo hook's code, so a repo hook's 2 still blocks, as the repo meant.
   - A background command (the `background` set, or completion) whose move of ws's old state fails exits 0 and prints nothing. `MoveFromWs` returns the error, and `main.go` applies the rule.
5. **The app renders; commands don't print their final error.**
   - `cli.Message(err)`:
     - nil: nothing;
     - an `*errs.Error` with `Quiet`: nothing;
     - an `*errs.Error` with `Plain` (a usage text): the text and a newline;
     - anything else: `wisp: ` + `err.Error()` + a newline.

     That is exactly what `fatal` and the usage closures print.
   - `Quiet` and `Plain` count only on the outermost error, checked with a type assertion, not `errors.As`, so wrapping a usage error prints the wrapper's text. The code is found with `errors.As` through any wrapping.
   - Warnings, progress lines and the per-step failures that `migrate` and `setup` print as they go stay where they are. The command then returns `errs.Quiet(code)`.
6. **`main.go` holds the one `os.Exit`, and `apps/cli` holds the mapping.**
   - `func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }`.
   - `run` keeps today's `switch`, because `TestEveryCommandHasAClass` reads it, so each command still names its `command.RunX`. A converted case is `err = command.RunX(rest)`, and `run` ends with `return cli.Finish(err, stderr)`.
   - `apps/cli` holds the code table, `ExitCode`, `Message` and `Finish`, which are pure and table-tested. When `command/` moves into `apps/cli` later, the table is already there.
   - deplint: `main` gains `apps/cli` and `common/*`. `apps/cli` already allows `common/*`, and every other unit that needs `errs` already allows `common/*`.
7. **Every `RunX(args []string)` becomes `RunX(args []string) error`.** `fatal`, `mustTarget`, `mustChange`, `mustWorktree` and `onFatal` are gone by Task 93.
   - Until a command is converted, its calls to the converted helpers go through two stand-ins in `helpers.go`, deleted in Task 93:
     - `orExit[T any](v T, err error) T`;
     - `exitOn(err error)`.

     Both call `fatal("%v", err)`, so they print exactly what the helper printed before.
   - A converted `fatal(format, args…)` becomes `errs.New(code, format, args…)` with the same format, or `return err` for `fatal("%v", err)`.
   - Any `%v` that wraps an error becomes `%w`, so the inner code survives. The text is the same.
8. **A hidden exit inside a function that already returns errors becomes that error, and its caller's handling applies.** Two failure paths change what you see. Both need the database to fail while a setup run is being recorded.
   - **`wisp resume --all`:**
     - Today, a task whose setup run can't be recorded (`beginSetup` inside `buildSession`) stops the whole command, with `wisp: <error>`, exit 1, and the remaining sessions unbuilt.
     - After, that task is listed under skipped with its reason, as every other build failure there is, and the rest are restored.
   - **`wisp migrate`:**
     - Today, the same failure in a task's session rebuild (`restartSession`) stops the whole migrate.
     - After, it is that step's failure (`wisp: <task>: <error>`), the other steps go on, and migrate exits 1 at the end with `run wisp migrate again to finish what failed`.

   Every other hidden exit gives the same text and exit code as before, because its caller printed the error with `fatal("%v", err)`:
   - `isRepoName` inside `resolveTarget` and `migrateSkip`;
   - `beginSetup` in `addTask` and in `RunResume` for one task;
   - `currentTaskName`.
9. **Deferred work that `os.Exit` skipped must not start showing.** Returning runs `defer`s that exiting skipped.
   - Invisible, and fine:
     - `st.Close()`, `lock.Close()` (migrate's lock), `tx.Rollback()`, setup's `release()`, `stop()`;
     - each would have happened at process exit anyway.
   - Visible, and kept as today:
     - **`install-hooks`** prints its skill and trust lines in a `defer`. Today a write failure after that `defer` exits without them. After Task 85, they print only on success.
     - **`import`** runs `adoptWorktrees` in a `defer`. No failure in `RunImport` comes after it, so it runs exactly when it does today. Its own error now comes back through `RunImport`'s named result.
10. **`onFatal` becomes an explicit message in the two detached commands.**
    - `_cleanup` and `_migrate` show the failure in tmux with today's text, for exactly the failures they show it for today: the ones raised after `onFatal` is set.
      - In `_cleanup`, that is `cleanup`'s failures.
      - In `_migrate`, that is planning and the move.
    - Failures before then (usage, refusal, a bad id, opening the store, the lock) only go to the log, as today.
    - The log's bytes are the same. The tmux message is shown just before `main.go` writes the log line, instead of just after. `display-message -d 0` returns at once.
11. **A panic in `wisp hook` exits 0.**
    - Today a panic exits 2, Go's code for a panic, which Claude Code reads as "block": a bug in a status hook would block a prompt, a stop or a tool call.
    - After, `main.go` recovers a panic in `hook` only. It writes `wisp: panic: <value>` and the stack to stderr and exits 0, as `RunHook` already does with its other failures ("It never fails the hook").
    - `_hook` already recovers its own panics. Other commands keep Go's default, so a bug in a command you typed still shows as one.
12. **Panics in `lib/` stay.** No input reaches them; each is wisp's own build or the OS being broken:
    - `check.mustLoad` on the embedded policy file, which tests validate;
    - `uuid.MustParse` after the qid pattern matched;
    - `MustRegister…` and `regexp.MustCompile` on literals at init;
    - `crypto/rand` failing.

    The guard (Task 93) looks for exits, not panics.
13. **Codes on lib's errors where a person reads them.** These errors keep their text and their `errors.Is` identity. A sentinel becomes an `*errs.Error` pointer, so `errors.Is` still matches it.
    - `policycheck.Refusal` → `refused_for_agent`;
    - `setupruns.ErrRunning` → `conflict`;
    - `session.ErrNoSession` and `conversation.ErrNoConversation` → `not_found`;
    - `task.ValidateName`'s error → `usage`.

    Gateways' errors stay without a code (`internal`).
14. **`wire` spells its codes through `errs`:** `CodeNotFound = string(errs.NotFound)` and `CodeInternal = string(errs.Internal)`. There is one spelling, and stage 7's round trip can't drift.
15. **No migration.** Nothing in the schema, the event log or tmux's options changes. Rolling back a PR means installing the previous build.

## Global Constraints

- **No user-visible change except Decisions 8 and 11.** Everything else prints the same, byte for byte, on stdout and stderr, with the same exit code.
  - `command/testdata/exits.golden` (Task 77) is written once, by the `a1fbdd7` build, and never regenerated.
  - Every commit from Task 77 on passes it unchanged.
  - A diff in it is a bug in the change, not a reason to update the file.
- **Messages keep their text.** A converted `fatal(f, a…)` keeps `f`. A `%v` that wraps an error becomes `%w`. A usage text moves into a `const` named `<command>Usage` where it isn't one already, with the same bytes.
- **No code below `main.go` calls `os.Exit`, `log.Fatal*` or `syscall.Exit`** once Task 93 lands. Until then each PR only lowers the count; Task 81, 85, 89 and 93 each state the count left.
- **deplint:**
  - root `main` gains `apps/cli` and `common/*` (Task 80);
  - `wire`'s doc says it imports `common/qid` and `common/errs` (Task 79).

  Run `go run ./tools/deplint diagram` and commit the regenerated `DEPENDENCIES.md`.
- **These pass at every commit:**
  - `go run ./tools/deplint lint`, and `diagram` with no tracked change beyond what a task regenerates;
  - `env -u TMUX -u TMUX_PANE -u CLAUDECODE go test ./... -count=1`;
  - `GOOS=linux go vet ./...`, whose printf check covers `errs.New`;
  - `golangci-lint` 2.15.0;
  - `mise exec -- sqlc diff`, with no SQL change expected.
- **Tests:**
  - TDD: each task's tests come first and fail. A test that calls a `RunX` that doesn't return an error yet fails to compile, and that counts as failing.
  - In-process command tests isolate state with `isolatedState(t)` (Task 82): `HOME`, `XDG_STATE_HOME` and a `config.toml` in `t.TempDir()`.
  - tmux runs only on the sandbox's `-L` servers, or not at all: `TestMain` points `WISP_TMUX_SOCKET` at an empty folder.
- **The real machine:**
  - Never touch `~/.local/state/wisp`, `~/.config/wisp`, `~/.claude` or `~/.local/bin/wisp`.
  - Never signal a process you didn't start, and never by pattern.
  - Never run tmux against the default server.
- **Docs:** `README.md`'s developer section gains "Errors and exit codes" (Task 93). `apps/cli/doc.go` and `lib/common/errs`'s package comment say what each holds, in present tense.

## Review Focus

1. **Byte-identical output on every path but Decisions 8 and 11.** `exits.golden` is unchanged from Task 77 to Task 93.
   - Check `git log -p -- command/testdata/exits.golden` shows one commit.
   - Spot-check that no converted `fatal` changed its format string. (All tasks)
2. **Defers that now run.** `install-hooks` prints no skill or trust line when it fails after writing begins, and `import`'s adoption runs exactly when it did. (Tasks 77, 85)
3. **Nothing a hook runs exits 2**, except `_hook` passing on a repo hook's own answer.
   - `cli`'s table has no 2 (`TestNoCodeExitsTwo`).
   - A panic in `wisp hook` exits 0 (`TestAPanicInAHookExitsZero`).
   - `hook`, `pane register`, `status-line` and `_hook` keep their golden rows. (Tasks 80, 81, 92)
4. **The picker's children.** `remove`, `archive`, `setup`, `resume` and `add` end their output with the same last line on failure, which is all the picker shows. The picker process itself has no exit after its TUI starts, today or after. (Tasks 77, 86–90, 92)
5. **`_cleanup` and `_migrate` still tell the tmux clients**, with today's text, for the same failures and only those. `_migrate` still sends the clients back to the task first. (Tasks 90, 91)
6. **Decision 8's two paths.** `resume --all` and `migrate` carry on past a task whose setup run can't be recorded, and say which. (Task 82)
7. **Codes survive wrapping.** A refusal, a not-found or a conflict that passes through `fmt.Errorf` still has its code (`%w`, not `%v`). (Tasks 82–92)

---

## 4a: foundations (PR `arch/4a-errors`)

### Task 77: Pin today's exits in a golden file

**Files:**
- Create: `command/exits_e2e_test.go`, `command/testdata/exits.golden`
- Modify: `command/sandbox_test.go` (`wispSplit`)

**Interfaces:**
- Produces:
  ```go
  // wispSplit runs wisp with env added to the sandbox's, stdin as given, and
  // returns stdout and stderr apart, and the exit code (0 when it succeeded).
  func (s *sandbox) wispSplit(dir string, env []string, stdin string, args ...string) (stdout, stderr string, code int)

  type exitCase struct {
      name  string
      dir   string                // "home", "repo" (src/backend) or "task" (P's backend worktree)
      env   []string              // added to the sandbox's; it and args may name $HOME, which the test expands
      stdin string
      prep  func(s *sandbox)      // run before this case only; nil for none
      args  []string
  }
  var updateExits = flag.Bool("update-exits", false, "write testdata/exits.golden from this build; only on a1fbdd7")
  ```
- **The fixture.** `exitSandbox(t)` is `newSandbox(t, "")` with:
  - repos `backend` and `frontend`;
  - `wisp add P --no-attach` from `src/backend`, then `wisp add P --repos frontend --no-attach`;
  - P's session is running.

  Each case runs on that one sandbox, in order. A case's `prep` may only add files under `$HOME`.
- **The golden format.** Per case:
  ```
  === <name>
  $ wisp <args, space-joined>   [env: <added env, space-joined>]
  exit <code>
  --- stdout
  <stdout>
  --- stderr
  <stderr>
  ```
  Before writing or comparing:
  - the sandbox's home becomes `$HOME`;
  - the binary's path becomes `$WISP`;
  - trailing spaces on a line are kept.
- **The cases.** "Pins" says which path each case exists for. Step 3 checks that the recorded output is that path.

  | name | args | env / dir / stdin / prep | Pins |
  |---|---|---|---|
  | `usage add` | `add` | home | usage text, exit 1 |
  | `usage remove` | `remove` | | `removeUsage` |
  | `usage archive` | `archive a b` | | usage |
  | `usage rename` | `rename x` | | usage |
  | `usage resume` | `resume` | | two-line usage |
  | `usage list` | `list x` | | usage |
  | `usage info` | `info a b` | | usage |
  | `usage about` | `about` | | usage |
  | `usage done` | `done` | | usage |
  | `usage title` | `title` | | usage |
  | `usage pick` | `pick x` | | usage |
  | `usage setup` | `setup --bogus` | | usage |
  | `usage pane` | `pane` | | five-line usage |
  | `usage set-resume` | `pane set-resume --pid` | | two-line usage |
  | `usage hook` | `hook` | | `usage: wisp hook claude <event>` |
  | `usage explain` | `explain` | | usage |
  | `usage install-hooks` | `install-hooks --bogus` | | usage |
  | `usage import` | `import --bogus` | | usage |
  | `usage migrate` | `migrate --bogus` | | `migrateUsage` |
  | `usage db` | `db` | | usage |
  | `usage completion` | `completion fish` | | usage |
  | `usage prune` | `prune x` | | usage |
  | `usage _cleanup` | `_cleanup` | | usage |
  | `usage _migrate` | `_migrate` | | usage |
  | `no arguments` | (none) | | usage block on stdout, exit 0 |
  | `help` | `help` | | exit 0 |
  | `unknown command` | `bogus` | | stderr line and blank line, stdout usage, exit 1 |
  | `_watch-agent bad args` | `_watch-agent` | | exit 1, nothing printed |
  | `not found: task` | `info nosuch` | | `wisp: no task called nosuch` |
  | `not found: archive` | `archive nosuch` | | through `mustChange` |
  | `not found: remove` | `remove nosuch` | | through `mustChange` |
  | `not found: worktree` | `info P/nosuch` | | `wisp: P has no nosuch worktree` |
  | `not found: not in a task` | `done x` | home | `wisp: you're not in a task; name one` |
  | `not found: explain` | `explain nosuch` | | through `mustTarget` |
  | `not found: resume` | `resume nosuch` | | |
  | `not found: pane` | `pane status working` | no `TMUX_PANE` | `not in a tmux pane (no $TMUX_PANE); pass --pane` |
  | `not found: title's pane` | `title x` | `CLAUDECODE=1` | `…; this isn't one` |
  | `usage: archive a worktree` | `archive P/backend` | | `a task is archived whole; …` |
  | `usage: more than one worktree` | `setup --wait P` | | `P has more than one worktree; name one, as P/backend` |
  | `usage: brief for an existing task` | `add P --repos backend --brief $HOME/brief.md --no-attach` | prep: write `brief.md` | `--brief is only for a new task` |
  | `usage: title as the user` | `title x` | | `wisp title is for an agent naming its conversation; …` |
  | `usage: older-than` | `prune --older-than x` | | `parseAge`'s error |
  | `conflict: repo's name` | `add backend --repos backend --no-attach` | | `backend is a repo's name; …` |
  | `conflict: running` | `rename P Q` | | `P is running, and …` |
  | `conflict: folder exists` | `add Z --repos backend --no-attach` | prep: `mkdir $HOME/worktrees/Z` | `… exists and isn't a task's folder` |
  | `refused: migrate` | `migrate` | `CLAUDECODE=1` | refusal text |
  | `refused: import` | `import` | `CLAUDECODE=1` | |
  | `refused: db restore` | `db restore` | `CLAUDECODE=1` | |
  | `refused: pick` | `pick` | `CLAUDECODE=1` | |
  | `refused: jump` | `jump` | `CLAUDECODE=1` | |
  | `refused: install-hooks` | `install-hooks` | `CLAUDECODE=1` | |
  | `refused: _cleanup` | `_cleanup x` | `CLAUDECODE=1` | |
  | `refused: _migrate` | `_migrate x` | `CLAUDECODE=1` | |
  | `refused: force` | `remove P --force` | `CLAUDECODE=1` | `agents can't force a remove: …` |
  | `refused: archive own scope` | `archive P` | `CLAUDECODE=1` (no pane: empty scope) | `agents can't archive a task: …` |
  | `hook: no pane` | `hook claude Stop` | stdin `{}`, no `TMUX_PANE` | exit 0, nothing |
  | `router: not JSON` | `_hook PreToolUse` | stdin `not json` | exit 0, nothing (it logs to `hook.log`) |
  | `pane register: no pane` | `pane register` | no `TMUX_PANE` | exit 0, nothing |
  | `status-line` | `status-line` | | exit 0 |
  | `daemon usage` | `daemon bogus` | | `daemonMain`'s exit 1 |
  | `install-hooks fails after trusting` | `install-hooks` | prep: `mkdir -p $HOME/.claude/settings.json.wisp-tmp` | stderr names the `.wisp-tmp` write; no trust or skill line on stdout (Decision 9) |
  | `ws move fails: foreground` | `list` | env `XDG_STATE_HOME=$HOME/wsstate`; prep: `mkdir -p $HOME/wsstate/ws`, write the file `$HOME/wsstate/wisp.moving` | the long move message, exit 1 |
  | `ws move fails: background` | `status-line` | same env and prep | exit 0, nothing (Decision 4) |
  | `ws move fails: hook` | `hook claude Stop` | same env and prep, stdin `{}` | exit 0, nothing |

- [ ] **Step 1: Write the test.** `TestExitsMatchTheGoldenFile` builds the fixture, runs every case, renders the file, and compares it with `testdata/exits.golden`. On a mismatch it prints a unified diff of the first differing case. With `-update-exits` it writes the file instead.
- [ ] **Step 2:** Run `go test ./command -run TestExitsMatchTheGoldenFile -count=1`. Expected: FAIL (`testdata/exits.golden: no such file`).
- [ ] **Step 3:** On `a1fbdd7`, with no other change, run it with `-update-exits`. Read the whole file and check each case shows the path its row names. If one doesn't (a precondition fired first), change the case's arguments or `prep`, not the expectation, and write the file again.
- [ ] **Step 4:** Run it twice more without the flag. Expected: PASS both times, so the cases are deterministic. Then run the full suite, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `test: pin every exit's code, stdout and stderr`. The golden file is never written again (Global Constraints).

### Task 78: `lib/common/errs`

**Files:**
- Create: `lib/common/errs/errs.go`, `errs_test.go`

**Interfaces:**
- Produces:
  ```go
  // Package errs is wisp's typed errors: a failure with a code saying what
  // kind it is. Code below the apps returns them and never exits; main.go,
  // through apps/cli, turns them into an exit code and the text on stderr.
  // Over the socket the code travels as wire.Error's.
  package errs

  type Code string

  const (
      Usage           Code = "usage"
      NotFound        Code = "not_found"
      RefusedForAgent Code = "refused_for_agent"
      Conflict        Code = "conflict"
      Internal        Code = "internal"
  )

  func Codes() []Code // the five, in this order

  // Coded is an error that names its code. *Error is one; so is policy's *Refusal.
  type Coded interface {
      error
      ErrCode() Code
  }

  type Error struct {
      Code  Code
      Err   error // what went wrong; its text is the message. nil only when Quiet
      Plain bool  // a usage text: printed as it is, without "wisp: "
      Quiet bool  // the command already said why: nothing more is printed
  }
  func (e *Error) Error() string // Err's text; the code's name when Err is nil
  func (e *Error) Unwrap() error
  func (e *Error) ErrCode() Code

  func New(code Code, format string, args ...any) *Error // Err = fmt.Errorf(format, args...)
  func Wrap(code Code, err error) error                  // nil for nil; the text stays err's
  func UsageText(text string) *Error                     // Usage, Plain
  func Quiet(code Code) *Error
  // CodeOf is the code of the first Coded error in err's chain: "" for nil,
  // Internal when none has one.
  func CodeOf(err error) Code
  ```

- [ ] **Step 1: Write the failing tests:**
  - `TestNewKeepsTheTextAndWraps`:
    - `New(Conflict, "%s already exists", "x").Error()` is `x already exists`;
    - with `%w` of `io.EOF`, `errors.Is(…, io.EOF)` holds.
  - `TestCodeOfFindsTheFirstCode`:
    - nil → `""`;
    - `io.EOF` → `Internal`;
    - `fmt.Errorf("a: %w", New(NotFound, "b"))` → `NotFound`;
    - `Wrap(Conflict, New(NotFound, "b"))` → `Conflict`;
    - a test type with `ErrCode() RefusedForAgent` → `RefusedForAgent`.
  - `TestWrapOfNilIsNil`.
  - `TestUsageTextAndQuiet`:
    - `UsageText("usage: wisp x")` is `Plain`, `Usage`, with text `usage: wisp x`;
    - `Quiet(Internal)` is `Quiet`, and its `Error()` is `internal`.
  - `TestSentinelsStillMatch`: a package-level `var errX = New(NotFound, "x")` returned through `fmt.Errorf("%w")` matches `errors.Is(err, errX)`.
  - `TestCodesAreTheFive`: `Codes()` equals the five, in order, each spelled as in Decision 2.
- [ ] **Step 2:** Run `go test ./lib/common/errs -count=1`. Expected: FAIL (no package).
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS. `go run ./tools/deplint diagram`: `DEPENDENCIES.md` is unchanged, since `common/*` is one node.
- [ ] **Step 5:** Commit: `errs: typed errors with a code`.

### Task 79: Codes on lib's user-facing errors, and `wire`'s codes through `errs`

**Files:**
- Modify:
  - `lib/domain-platform-policy/check/check.go`: `(*Refusal).ErrCode`;
  - `lib/domain-setup/runs/runs.go`: `ErrRunning`;
  - `lib/domain-session/session/session.go`: `ErrNoSession`;
  - `lib/domain-agent/conversation/conversation.go`: `ErrNoConversation`;
  - `lib/domain-task/task/task.go`: `ValidateName`;
  - `lib/wire/wire.go`, `lib/wire/doc.go`.
- Test: `check/check_test.go`, `runs/runs_test.go`, `session/session_test.go`, `conversation/conversation_test.go`, `task/task_test.go`, `wire/wire_test.go`

**Interfaces:**
- Changes:
  ```go
  func (r *Refusal) ErrCode() errs.Code { return errs.RefusedForAgent }
  var ErrRunning = errs.New(errs.Conflict, "setup is already running")
  var ErrNoSession = errs.New(errs.NotFound, "no session")
  var ErrNoConversation = errs.New(errs.NotFound, "this pane's agent has no conversation to name")
  // ValidateName: errs.New(errs.Usage, "invalid name '%s': must contain only alphanumeric characters, hyphens, and underscores", name)
  const CodeNotFound = string(errs.NotFound)
  const CodeInternal = string(errs.Internal)
  ```
  Texts are unchanged.

- [ ] **Step 1: Write the failing tests:**
  - `TestARefusalIsRefusedForAgent`: `errs.CodeOf(Check(agent, "task", "migrate", Facts{}))` is `refused_for_agent`, and its text is today's.
  - `TestErrRunningIsAConflict`: `Lock` twice; the second error `errors.Is` `ErrRunning`, and its code is `conflict`.
  - `TestNoSessionIsNotFound`: the `%w`-wrapped error from writing to a missing session keeps `errors.Is(…, ErrNoSession)`, with code `not_found` and text `no session <id>`.
  - `TestNoConversationIsNotFound`.
  - `TestAnInvalidNameIsUsage`: `ValidateName("a b")` has code `usage` and today's text.
  - `TestWireCodesAreErrsCodes`: `wire.CodeNotFound == "not_found"`, `wire.CodeInternal == "internal"`, and each equals its `errs` code.
- [ ] **Step 2:** Run `go test ./lib/... -run 'Refused|ErrRunning|NoSession|NoConversation|InvalidName|WireCodes' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement. `wire/doc.go`: "Of wisp's packages it imports only `common/qid` and `common/errs`."
- [ ] **Step 4:** Run the full suite (golden included), deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `lib: codes on the errors a person reads; wire's codes are errs'`.

### Task 80: `apps/cli` maps codes to exit codes and renders messages

**Files:**
- Create: `apps/cli/exit.go`, `apps/cli/exit_test.go`
- Modify: `apps/cli/doc.go`, `.deplint.rules.yml` (`main: [command, log, apps/wispd, apps/cli, common/*]`), `DEPENDENCIES.md` (regenerated)

**Interfaces:**
- Produces:
  ```go
  // exitCodes is each code's exit code. Every failure exits 1 (stage 4,
  // Decision 3); none may be 2, which Claude Code reads as "block".
  var exitCodes = map[errs.Code]int{
      errs.Usage: 1, errs.NotFound: 1, errs.RefusedForAgent: 1, errs.Conflict: 1, errs.Internal: 1,
  }
  func ExitCode(err error) int     // 0 for nil; exitCodes[errs.CodeOf(err)], 1 for a code not in the table
  func Message(err error) string   // Decision 5
  func Finish(err error, stderr io.Writer) int // writes Message(err), returns ExitCode(err)
  ```

- [ ] **Step 1: Write the failing tests:**
  - `TestEveryCodeHasAnExitCode`: each of `errs.Codes()` is in `exitCodes`.
  - `TestNoCodeExitsTwo`: no value in `exitCodes` is 0 or 2.
  - `TestMessage`, a table:

    | err | Message |
    |---|---|
    | nil | `""` |
    | `errors.New("boom")` | `"wisp: boom\n"` |
    | `errs.New(errs.NotFound, "no task called x")` | `"wisp: no task called x\n"` |
    | `errs.UsageText("usage: wisp list [--all] [--json]")` | `"usage: wisp list [--all] [--json]\n"` |
    | `errs.UsageText("unknown command: x\n")` | `"unknown command: x\n\n"` |
    | `fmt.Errorf("a: %w", errs.UsageText("u"))` | `"wisp: a: u\n"` |
    | `errs.Quiet(errs.Internal)` | `""` |
    | the multi-line `can't rename a to b:\n  x` | `"wisp: can't rename a to b:\n  x\n"` |
  - `TestFinishWritesAndReturns`: `Finish(errs.Quiet(errs.Usage), &b)` returns 1 and writes nothing; `Finish(nil, &b)` returns 0.
- [ ] **Step 2:** Run `go test ./apps/cli -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement. `doc.go` gains: "Until stage 7 it holds only the exit-code table and the error text; `main.go` calls `Finish` once."
- [ ] **Step 4:** Update the rules, run `go run ./tools/deplint diagram`, then the full suite, deplint and lint. Expected: PASS, and `DEPENDENCIES.md` gains `main --> apps/cli` and `main --> common/*`.
- [ ] **Step 5:** Commit: `cli: one table from error codes to exit codes`.

### Task 81: `main.go` exits once; `MoveFromWs`, `daemon` and `_hook` return to it

**Files:**
- Modify: `main.go`, `main_test.go`, `command/move.go` (`MoveFromWs() error`), `command/daemon.go` (`RunDaemon` returns an error), `command/hook_router.go` (`RunHookRouter` returns the code), `command/commands_test.go` (`mainCommands` reads `run`)

**Interfaces:**
- Produces:
  ```go
  func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }
  // run is wisp: it returns the process's exit code. Nothing else in wisp exits.
  func run(args []string, stdout, stderr io.Writer) int
  var moveFromWs = command.MoveFromWs // tests replace it
  // guardHook runs a Claude Code hook. A panic exits 0, written to stderr (Decision 11).
  func guardHook(f func() error, stderr io.Writer) (code int)
  // command:
  func MoveFromWs() error            // the foreground text; main.go drops it for a background command
  func RunDaemon(args []string) error // errs.Quiet(errs.Internal) when daemonMain returns 1
  func RunHookRouter(args []string) int
  ```
- `run`'s shape:
  - It keeps today's order: `takeVerbose`, `log.Init`, the move, `HandleComplete`, then the switch.
  - Unconverted commands are still called as statements (`command.RunAdd(rest)`), and their own `fatal` still exits.
  - `_daemon` returns `runDaemon()`.
  - `_hook` returns `command.RunHookRouter(rest)`.
  - `hook` is `return guardHook(func() error { command.RunHook(rest); return nil }, stderr)` until Task 92 makes `RunHook` return an error.
  - The unknown-command branch calls `cli.Finish(errs.UsageText("unknown command: "+x+"\n"), stderr)`, then prints the usage block to stdout, then returns the code.
  - `printUsage` takes the writer.

- [ ] **Step 1: Write the failing tests** in `main_test.go`. Every test that calls `run` first sets `moveFromWs` to a stub: the real one reads `$HOME`.
  - `TestRunWithNoArgumentsPrintsUsage`: `run(nil, &out, &errb)` is 0, `out` is `usage`, and `errb` is empty.
  - `TestRunUnknownCommand`: `run([]string{"bogus"}, …)` is 1, `errb` is `"unknown command: bogus\n\n"`, and `out` is `usage`.
  - `TestAFailedWsMoveStopsQuietlyInTheBackground`: with `moveFromWs` returning `errors.New("m")`:
    - `run([]string{"status-line"})` and `run([]string{"hook", "claude", "Stop"})` are 0 with nothing written;
    - `run([]string{"list"})` is 1 with `errb == "wisp: m\n"`.
  - `TestAPanicInAHookExitsZero`: `guardHook(func() error { panic("boom") }, &errb)` is 0, and `errb` starts with `wisp: panic: boom\n`. `guardHook(func() error { return errs.UsageText("u") }, &errb)` is 1, with `u\n`.
  - `TestOnlyRunExits`: parse `main.go`. There is exactly one `os.Exit` call, inside `main`.
- [ ] **Step 2:** Run `go test . -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement.
  - `MoveFromWs`:
    - the `background` parameter goes;
    - the `err != nil && background` case goes;
    - the last case returns `errs.New(errs.Internal, <today's format and args>)`.
  - `RunDaemon` returns `nil` for 0 and `errs.Quiet(errs.Internal)` otherwise.
  - `mainCommands` looks in the `FuncDecl` named `run`.
- [ ] **Step 4:** Run the full suite (golden: unchanged), deplint and lint. Expected: PASS. Then run `grep -rn 'os\.Exit' --include='*.go' command | grep -v _test | wc -l`. Expected: 31.
- [ ] **Step 5:** Commit: `main: one exit, for every command`. The PR body says:
  - no behaviour changes except Decision 11 (a panic in `wisp hook` exits 0);
  - no migration, so rolling back is installing the previous build.

**4a is merged and installed before 4b starts.**

---

## 4b: helpers and the small commands (PR `arch/4b-errors-helpers`)

### Task 82: The helpers that exit return errors instead

**Files:**
- Modify:
  - `command/helpers.go`: `orExit`, `exitOn`;
  - `command/store.go`: `openStore`;
  - `command/setup.go`: `loadConfig`, `beginSetup`;
  - `command/actor.go`: `refuseAgent`;
  - `command/target.go`: `isRepoName`;
  - `command/add.go`: `currentTaskName`;
  - `command/hooks.go`: `claudeSettingsPath`;
  - `command/list.go`: `printJSON`;
  - `command/import.go`: `adoptWorktrees`;
  - `command/migrate.go`: `migrateSkip`, `migratePlanNamed`;
  - `command/restore.go`: `buildSession`;
  - every caller of these.
- Modify: `command/refuse_agent_test.go` (`TestRefuseAgentRefusesAgentsOnly` reads the returned error; the `onFatal` swap goes)
- Create: `command/run_test.go`, with:
  - `isolatedState(t)`: `HOME`, `XDG_STATE_HOME` and `~/.config/wisp/config.toml` (`tasks_dir` inside, plus any extra TOML passed) in `t.TempDir()`;
  - `usageErr(t, err, want)`: asserts code `usage`, `Plain`, and the text;
  - `stdoutOf(t, f)`, beside `info_subtasks_test.go`'s `stderrOf`.
- Test: `command/helpers_test.go` (new), `command/restore_test.go`

**Interfaces:**
- Produces:
  ```go
  func openStore() (*sqlite.Store, error)
  func loadConfig() (*config.Config, error)   // "failed to load config: %w"
  func refuseAgent(by actor.Actor, resource, action string, f policycheck.Facts) error // the *Refusal, or nil
  func isRepoName(st *sqlite.Store, name string) (bool, error)
  func beginSetup(st *sqlite.Store, cfg *config.Config, w *task.Worktree) (int64, error)
  func currentTaskName() (string, error)      // "", nil when cwd is in no task
  func claudeSettingsPath() (string, error)
  func printJSON(v any) error
  func adoptWorktrees(st *sqlite.Store, dryRun bool) error
  func migrateSkip(…) (string, error)
  // Stand-ins until each command converts; deleted in Task 93.
  func orExit[T any](v T, err error) T // fatal("%v", err) on an error
  func exitOn(err error)               // fatal("%v", err) on an error
  ```
- Callers:
  - `buildSession` returns `beginSetup`'s error (Decision 8).
  - `resolveTarget` and `resolveSlashed` return `isRepoName`'s.
  - `migratePlanNamed` returns `migrateSkip`'s.
  - Every other caller in an unconverted command wraps the helper in `orExit` or `exitOn`, which print what the helper printed before.

- [ ] **Step 1: Write the failing tests:**
  - `TestOpenStoreReturnsItsError`: `XDG_STATE_HOME` names a file. `openStore()` returns an error, and the test process lives.
  - `TestLoadConfigSaysWhatFailed`: a `config.toml` that isn't TOML → the error starts `failed to load config: `.
  - `TestRefuseAgentReturnsTheRefusal`: an agent with an empty scope on `task/archive` → `*policycheck.Refusal` with today's text; the user → nil.
  - `TestIsRepoNameReturnsItsError`: on a closed store → `sql: database is closed`.
  - `TestBuildSessionReturnsASetupRunThatCantBegin` (Decision 8). In a temp store:
    - a worktree whose newest setup run failed, recorded through `domain-setup/runs` as `setup_test.go` does;
    - a config with setup for its repo;
    - a trigger `CREATE TRIGGER no_runs BEFORE INSERT ON setup_run BEGIN SELECT RAISE(ABORT, 'no setup runs'); END`.

    `buildSession` returns an error containing `no setup runs`, and no agent starts. No tmux runs, because it fails before any window.
  - `TestResumeAllSkipsATaskWhoseSetupRunCantBegin` (in-process, Review Focus 6). In `isolatedState`:
    - two restorable tasks `A` and `B`, set up as `restore_test.go`'s fixture makes them, each with setup configured and a failed run;
    - the same trigger.

    `resumeAll(true)` returns. Its captured stdout's summary names both `A` and `B` as skipped, each with `no setup runs`. No tmux server is reached: `TestMain`'s `WISP_TMUX_SOCKET` names an empty folder, and the failure comes before any window.

    On `a1fbdd7` the first task's `fatal` exits the test binary, so this test fails there.
- [ ] **Step 2:** Run `go test ./command -run 'ReturnsItsError|SaysWhatFailed|ReturnsTheRefusal|SetupRunCantBegin|RefuseAgent' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement. Change every call site the compiler names. A caller in a function that already returns an error returns the helper's error; any other caller uses `orExit`/`exitOn`.
- [ ] **Step 4:** Run the full suite (golden: unchanged), deplint and lint. Expected: PASS. `TestRefuseAgentCallsMatchPolicy` and `TestEveryCommandHasAClass` pass unchanged, since `refuseAgent` calls are still `CallExpr`s with literal arguments.
- [ ] **Step 5:** Commit: `command: helpers return their errors; resume --all and migrate go on past a setup run that can't begin`.

### Task 83: Target lookup returns errors with codes

**Files:**
- Modify: `command/target.go`:
  - `mustTarget`, `mustChange` and `mustWorktree` become `lookupTarget`, `lookupChange` and `lookupWorktree`;
  - `resolveTarget`, `resolveSlashed`, `oldLayoutByName`, `refuseOldLayout`, `errNotInTask`.
- Modify: `command/task.go` (`refuseRepoName`), `command/remove.go` (`refuseMainCheckout`, `refuseRemove`), and the 13 `must*` callers, through `orExit`.
- Test: `command/target_test.go`

**Interfaces:**
- Produces:
  ```go
  func lookupTarget(st *sqlite.Store, cfg *config.Config, arg string) (target, error)   // mustTarget, without exiting
  func lookupChange(st *sqlite.Store, cfg *config.Config, arg string) (target, error)   // + refuseOldLayout
  func lookupWorktree(st *sqlite.Store, cfg *config.Config, arg string) (*task.Worktree, error)
  var errNotInTask = errs.New(errs.NotFound, "you're not in a task; name one")
  ```
- Codes. The texts are unchanged:

  | Error | Code |
  |---|---|
  | `no task called %s` (both), `%s has no %s worktree` (both), `you're not in a task; name one, as <task>/%s`, `errNotInTask` | `not_found` |
  | `%s is the old order: use %s/%s`, `%s is in more than one repo; use one of: %s`, `%s has more than one worktree; name one, as %s` | `usage` |
  | `refuseOldLayout`, `refuseRepoName`, `refuseMainCheckout`, `refuseRemove` | `conflict` |

- [ ] **Step 1: Write the failing test** `TestTargetErrorsHaveCodes`, a table on `newTargetFixture` with tasks `a: [backend]`, `two: [backend, frontend]` and the old-layout record. It asserts `errs.CodeOf` and the exact `Error()`:
  - `lookupTarget("nosuch")` → `not_found`;
  - `lookupTarget("a/nosuch")` → `not_found`;
  - `lookupTarget("")` from outside the tasks folder, with no tmux session → `not_found`, `you're not in a task; name one`;
  - `lookupTarget("backend/a")` → `usage`;
  - `lookupChange` on the old record → `conflict`;
  - `lookupWorktree("two")` → `usage`, `two has more than one worktree; name one, as two/backend`.

  The existing `target_test.go` cases still pass with their exact texts.
- [ ] **Step 2:** Run `go test ./command -run 'Target' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement. `hook_router.go`'s `errors.Is(err, errNotInTask)` still matches, because the sentinel is a pointer.
- [ ] **Step 4:** Run the full suite (golden: unchanged), deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `command: target lookup says what kind of failure it is`.

### Task 84: The read-only commands return errors

**Files:**
- Modify:
  - `command/list.go` (`RunList`);
  - `command/info.go` (`RunInfo`);
  - `command/status.go` (`RunExplain`, `RunJump`, `RunTmuxInit`, `RunStatusLine`, `RunNotify`);
  - `command/complete.go` (`RunCompletion`);
  - `command/restore.go` (`RunSnapshot`, `RunWatchAgent`);
  - `main.go` (their cases become `err = command.RunX(rest)`).
- Modify: `command/run_test.go` (Task 82 made it, with `isolatedState` and `usageErr`).

**Interfaces:**
- Each becomes `func RunX(args []string) error`. Usage texts become consts: `listUsage`, `infoUsage`, `explainUsage`, `completionUsage`.
- Codes:
  - `failed to list tasks: %w` is `internal`;
  - `no panes recorded for %s` is `not_found`;
  - `_watch-agent` with the wrong arguments is `errs.Quiet(errs.Usage)`;
  - `tmux-init`'s `must` closure returns the first error.

- [ ] **Step 1: Write the failing tests** in `run_test.go`:
  - `TestReadCommandsRejectArgumentsWithAUsageError`: `RunList([]string{"x"})`, `RunInfo([]string{"a", "b"})`, `RunExplain(nil)` and `RunCompletion([]string{"fish"})`, each with today's text.
  - `TestInfoOfAnUnknownTaskIsNotFound` (`isolatedState`): `RunInfo([]string{"nosuch"})` → `not_found`, `no task called nosuch`.
  - `TestWatchAgentWithBadArgumentsIsQuiet`.
- [ ] **Step 2:** Run `go test ./command -run 'ReadCommands|UnknownTask|WatchAgent' -count=1`. Expected: FAIL (compile).
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the full suite (golden: unchanged), deplint and lint. Expected: PASS. Then `grep -nE '\bfatal\(|os\.Exit|orExit\(|exitOn\(' command/list.go command/info.go command/complete.go` prints nothing. In `status.go` and `restore.go`, only the functions of later tasks still have them.
- [ ] **Step 5:** Commit: `command: list, info, explain, jump, tmux-init and the readers return errors`.

### Task 85: The small writers return errors; `install-hooks` prints its lines only on success

**Files:**
- Modify: `command/about.go`, `done.go`, `title.go`, `archive.go`, `db.go`, `import.go`, `prune.go`, `hooks.go`, `main.go`
- Test: `command/run_test.go`

**Interfaces:**
- Each `RunX` returns `error`: `RunAbout`, `RunDone`, `RunTitle`, `RunArchive`, `RunDB`, `RunImport`, `RunPrune`, `RunInstallHooks`. The usage closures become `return errs.UsageText(<x>Usage)`.
- Codes:
  - `a task is archived whole; …` and `a task is marked whole; …` are `usage`;
  - title's `wisp title is for an agent …` is `usage`, and `… this isn't one` is `not_found`;
  - `parseAge`'s error is `usage`;
  - `restoring %s: %w`, `backing up %s: %w`, `adopting worktrees: %w` and `archived, but couldn't switch away to stop the session: %w` are `internal`.
- `RunImport` has a named result. Its deferred `adoptWorktrees` sets the result only when it was nil, so adoption runs on today's paths and its failure still prints `wisp: adopting worktrees: …`.
- `RunInstallHooks` (Decision 9):
  - the deferred printing goes;
  - the skill and trust lines print just before each successful `return nil` (`already up to date`, and installed or removed);
  - a write failure returns without them.

- [ ] **Step 1: Write the failing tests:**
  - `TestSmallWritersRejectArgumentsWithAUsageError`: `about`, `done`, `title`, `archive a b`, `db`, `import --bogus`, `prune x`, `install-hooks --bogus`.
  - `TestTitleAsTheUserIsUsage`, and `TestAgentTitleOutsideAPaneIsNotFound` (`CLAUDECODE=1`, `isolatedState`).
  - `TestInstallHooksSaysNothingMoreWhenItFails` (`isolatedState`, `$HOME/.claude/settings.json.wisp-tmp` a folder). The error names the `.wisp-tmp` path, and the captured stdout has no `now trusts` line and no skill line.
  - `TestDoneOutsideATaskIsNotFound`: `RunDone([]string{"x"})` from a temp cwd → `not_found`, `you're not in a task; name one`.
- [ ] **Step 2:** Run them. Expected: FAIL.
- [ ] **Step 3:** Implement. Replace `orExit`/`exitOn` in these files with returns.
- [ ] **Step 4:** Run the full suite (golden: unchanged, including `install-hooks fails after trusting`), deplint and lint. Expected: PASS. Then `grep -rn 'os\.Exit' --include='*.go' command | grep -v _test | wc -l`. Expected: 18.
- [ ] **Step 5:** Commit: `command: about, done, title, archive, db, import, prune and install-hooks return errors`. The PR body says:
  - the one behaviour change is Decision 8 (Task 82);
  - there's no migration;
  - rolling back is installing the previous build.

**4b is merged and installed before 4c starts.**

---

## 4c: the task lifecycle (PR `arch/4c-errors-lifecycle`)

### Task 86: `add` returns errors

**Files:**
- Modify: `command/add.go` (`RunAdd`), `command/task.go` (`addTask` returns `error`), `main.go`
- Test: `command/run_test.go`, `command/add_e2e_test.go`

**Interfaces:**
- `func RunAdd(args []string) error`, `func addTask(name string, repos []string, baseRef string, opt addOptions) error`.
- Codes:
  - `wisp add must be run from within a git repository, or name repos with --repos` and `--brief is only for a new task` are `usage`;
  - `%s exists and isn't a task's folder`, `%s is in the old layout: run wisp migrate first` and `%s already exists` are `conflict`;
  - `reading the brief: %w`, `creating the %s worktree: %w`, the `(and removing its record failed: …)` forms and `failed to attach to tmux session: %w` are `internal`.
- The record-then-worktree undo runs before each return, exactly as before each `fatal` today.

- [ ] **Step 1: Write the failing tests:**
  - `TestAddRejectsArgumentsWithAUsageError` (`RunAdd(nil)` from a temp cwd that isn't a repo).
  - `TestAddOutsideARepoWithoutReposIsUsage`.
  - `TestAddingToAFolderThatIsntATaskIsAConflict` (`isolatedState`, `tasks_dir/Z` made first).
  - In `add_e2e_test.go`, `TestAFailedWorktreeLeavesNoRecord` still passes, or add it if missing: a base ref that doesn't exist. Then:
    - `wisp add X nosuchref --no-attach` exits 1, and its last line starts `wisp: creating the backend worktree: `;
    - no `task` or `worktree` row for `X`;
    - no folder.
- [ ] **Step 2:** Run them. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the full suite (golden: unchanged), deplint and lint. Expected: PASS. Then `grep -nE '\bfatal\(|orExit\(|exitOn\(|os\.Exit' command/add.go command/task.go` prints nothing.
- [ ] **Step 5:** Commit: `add: returns errors`.

### Task 87: `resume` and its restore return errors

**Files:**
- Modify: `command/resume.go` (`RunResume`), `command/restore.go` (`resumeAll` returns `error`), `main.go`
- Test: `command/run_test.go`

**Interfaces:**
- `func RunResume(args []string) error`, `func resumeAll(noAttach bool) error`.
- Codes:
  - `the worktree of %s no longer exists` is `not_found`;
  - `failed to attach to tmux session: %w` is `internal`.
- An error from building a session is returned with `%w`, as `fatal("%v")` printed it.

- [ ] **Step 1: Write the failing tests:**
  - `TestResumeRejectsArgumentsWithAUsageError` (`RunResume(nil)`, `RunResume([]string{"a", "--all"})`).
  - `TestResumeOfAGoneWorktreeIsNotFound` (`isolatedState`). A task whose recorded worktree folder was deleted gives `not_found` and today's text.
- [ ] **Step 2:** Run them. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the full suite (golden: unchanged), deplint and lint. Expected: PASS, including Task 82's `TestResumeAllSkipsATaskWhoseSetupRunCantBegin`.
- [ ] **Step 5:** Commit: `resume: returns errors`.

### Task 88: `rename` returns errors

**Files:**
- Modify: `command/rename.go`, `main.go`
- Test: `command/run_test.go`, `command/rename_e2e_test.go`

**Interfaces:**
- `func RunRename(args []string) error`.
- Codes:
  - `a task is renamed whole; …` is `usage`;
  - `%s is already called %s`, `%s is running, and …` and `can't rename %s to %s:\n  …` are `conflict`;
  - `moving %s: %w`, both `git couldn't follow the move of %s…` forms and both `renaming the records: %w…` forms are `internal`.
- The texts that end with the `stuck` advice keep it.

- [ ] **Step 1: Write the failing tests:**
  - `TestRenameRejectsArgumentsWithAUsageError`.
  - `TestRenamingARunningTaskIsAConflict` (e2e). `rename P Q` on a running `P` exits 1 with today's text, and `P` keeps its name.
  - `TestRenameCollisionsListEveryOne` still passes, or add it: exit 1, and the multi-line text from `can't rename`.
- [ ] **Step 2:** Run them. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the full suite (golden: unchanged), deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `rename: returns errors`.

### Task 89: `setup` returns errors; the setup window still waits for a key

**Files:**
- Modify: `command/setup.go` (`RunSetup`, `rerun`, `runInWindow`), `main.go`
- Test: `command/run_test.go`, `command/setup_test.go`

**Interfaces:**
- `func RunSetup(args []string) error`, `func rerun(name string) error`, `func runInWindow(id int64, name string) error`.
- Codes and quiet exits:
  - `setup run %d isn't %s's` is `usage`;
  - `setup is already running for %s` is `conflict`, wrapping `ErrRunning` with `%w`;
  - `rerun`, after printing each failed worktree as today, returns `errs.Quiet(errs.Internal)`;
  - `runInWindow`, after printing `wisp: <err>` and waiting for `q`, returns `errs.Quiet(errs.Internal)`;
  - after a failed setup that you close without retrying, it returns `errs.Quiet(errs.Internal)`.
- `--run`'s bad id is `usage()` as today: `errs.UsageText(setupUsage)`.

- [ ] **Step 1: Write the failing tests:**
  - `TestSetupRejectsArgumentsWithAUsageError` (`--bogus`, `--run x y`).
  - `TestSetupRerunOfTwoFailuresSaysBothThenFailsQuietly` (`isolatedState`, two worktrees whose setup command is `false`, no session). The captured stderr has both `wisp: …` lines, and the returned error is `Quiet`.
  - `TestSetupWaitForATaskOfTwoIsUsage`.
- [ ] **Step 2:** Run them. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the full suite (golden: unchanged), deplint and lint. Expected: PASS, with every `setup_test.go` and setup e2e test unchanged. Then `grep -rn 'os\.Exit' --include='*.go' command | grep -v _test | wc -l`. Expected: 11.
- [ ] **Step 5:** Commit: `setup: returns errors`. The PR body says there's no behaviour change and no migration.

**4c is merged and installed before 4d starts.**

---

## 4d: removal, migrate, background, and the guard (PR `arch/4d-errors-background`)

### Task 90: `remove` and `_cleanup` return errors; `_cleanup` tells tmux itself

**Files:**
- Modify: `command/remove.go` (`RunRemove`, `RunCleanup`, `spawnCleanup`, `cleanup`), `main.go`
- Test: `command/remove_test.go`, `command/run_test.go`

**Interfaces:**
- Produces:
  ```go
  func RunRemove(args []string) error
  func RunCleanup(args []string) error
  func spawnCleanup(ids, flags []string, by actor.Actor) error
  func cleanup(cfg *config.Config, id worktree.ID, deleteBranch bool, by actor.Actor) error
  // removeEach removes ids in turn. At the first failure it tells the tmux
  // client "wisp: couldn't remove <name>: <err> (log: <cleanupLog>)" and
  // returns that error; the rest aren't tried (as today).
  func removeEach(ids []worktree.ID, names map[worktree.ID]string, remove func(worktree.ID) error, tell func(string)) error
  ```
  `RunCleanup` calls `removeEach` with `tell = func(m string) { _ = tmux.ShowMessageUntilKey("", m) }`.
- Codes:
  - `not a worktree id: %s` is `usage`;
  - `no worktree %s` (`worktreeByID`) is `not_found`;
  - the detached-HEAD text is `conflict`;
  - `failed to switch away from session: %w`, `failed to spawn cleanup: %w`, `failed to kill tmux session: %w`, `failed to remove worktree: %w`, `failed to delete worktree record: %w` and teardown's error are `internal`.
- `onFatal`'s setter in `RunCleanup` goes.

- [ ] **Step 1: Write the failing tests:**
  - `TestRemoveEachStopsAtTheFirstFailureAndTellsTmux`. With ids `a`, `b`, `c`, and `b` failing with `boom`:
    - `remove` is called for `a` and `b` only;
    - `tell` gets exactly `wisp: couldn't remove B: boom (log: <cleanupLog()>)`;
    - the returned error's text is `boom`.
  - `TestRemoveEachTellsNothingWhenAllGo`.
  - `TestRemoveRejectsArgumentsWithAUsageError` and `TestCleanupOfABadIdIsUsage`.
- [ ] **Step 2:** Run them. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the full suite (golden: unchanged), deplint and lint. Expected: PASS, with every `remove_e2e_test.go` test unchanged. That covers the detached remove of the session you're in.
- [ ] **Step 5:** Commit: `remove: returns errors; _cleanup tells tmux itself`.

### Task 91: `migrate` and `_migrate` return errors; `_migrate` tells tmux itself

**Files:**
- Modify: `command/migrate.go` (`RunMigrate`, `RunMigrateTask`, `spawnMigrate`), `main.go`
- Test: `command/migrate_test.go`, `command/run_test.go`

**Interfaces:**
- Produces:
  ```go
  func RunMigrate(args []string) error
  func RunMigrateTask(args []string) error
  func spawnMigrate(s migrateStep) error
  // tellMigrateFailed sends the clients back to the task (back), then shows
  // "wisp: couldn't migrate: <err> (log: <migrateLog>)" on each client, or
  // on the current one when there are none.
  func tellMigrateFailed(err error, clients []string, back func(), show func(client, text string) error)
  ```
  `RunMigrateTask` calls it for an error from planning or from `migrateOne`, the steps that come after today's `onFatal` assignment. It returns the error, with its step's name kept: `fmt.Errorf("%s: %w", s.name(), err)`.
- Codes and quiet exits:
  - `not a task id: %s` is `usage`;
  - `a wisp migrate is already running …` is `conflict`;
  - `couldn't switch away from %s to move it (%w); …` and `starting the move of %s: %w` are `internal`;
  - `RunMigrate` with `failed > 0` returns `errs.Quiet(errs.Internal)` after its lines as today.

- [ ] **Step 1: Write the failing tests:**
  - `TestTellMigrateFailedGoesBackThenShows`:
    - with clients `c1`, `c2`, `back` runs first, then `show` for `c1` and `c2` with the exact text;
    - with none, `show("", text)` once.
  - `TestMigrateTaskOfABadIdIsUsage`.
  - `TestMigrateWithAFailedStepFailsQuietly` (e2e, using `migrate_e2e_test.go`'s fixture with one step made to fail as an existing test does). Exit 1, the step's `wisp: <name>: …` line, and the closing `run wisp migrate again to finish what failed`.
- [ ] **Step 2:** Run them. Expected: FAIL.
- [ ] **Step 3:** Implement. `onFatal`'s setter in `RunMigrateTask` goes.
- [ ] **Step 4:** Run the full suite (golden: unchanged), deplint and lint. Expected: PASS, with every `migrate_e2e_test.go` and `migrate_fix_e2e_test.go` test unchanged.
- [ ] **Step 5:** Commit: `migrate: returns errors; _migrate tells tmux itself`.

### Task 92: The hook, pane, purge and picker commands return errors

**Files:**
- Modify:
  - `command/status.go` (`RunPane`, `RunHook`);
  - `command/restore.go` (`setResume`);
  - `command/purge.go` (`RunPurge`);
  - `command/pick.go` (`RunPick`);
  - `main.go`: `hook` becomes `return guardHook(func() error { return command.RunHook(rest) }, stderr)`.
- Test: `command/run_test.go`, `command/status_test.go`

**Interfaces:**
- `RunPane`, `RunHook`, `RunPurge` and `RunPick` return `error`; `setResume(target string, args []string) error`.
- Codes and quiet exits:
  - `not in a tmux pane (no $TMUX_PANE); pass --pane` and `…; run set-resume from the agent's pane` are `not_found`;
  - `wisp pick runs inside tmux (…)` is `usage`;
  - `restarting the picker: %w`, a Bubble Tea error and `failed to load config: %w` are `internal`;
  - `RunPurge` with `purgeAll` failing returns `errs.Quiet(errs.Internal)`, since its log has the reason.
- `RunHook` returns an error only for its usage text. Every other path returns nil, as it does today (Review Focus 3).

- [ ] **Step 1: Write the failing tests:**
  - `TestHookOnlyFailsOnItsUsage`:
    - `RunHook(nil)` → `usage`;
    - `RunHook([]string{"claude", "Stop"})` with no `TMUX_PANE` and stdin `{}` → nil;
    - with a `TMUX_PANE` and a state folder that can't be opened → nil.
  - `TestPaneStatusOutsideAPaneIsNotFound`.
  - `TestPickOutsideTmuxIsUsage`: `TMUX` and `WISP_TMUX_SOCKET` unset for the call.
  - `TestPurgeThatFailsIsQuiet`: `isolatedState`, with `purgeAll` stubbed through a package var to fail.
- [ ] **Step 2:** Run them. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the full suite (golden: unchanged), deplint and lint. Expected: PASS. Then `grep -rnE '\bfatal\(|orExit\(|exitOn\(' --include='*.go' command | grep -v _test` prints only `helpers.go`'s definitions.
- [ ] **Step 5:** Commit: `command: hooks, pane, purge and the picker return errors`.

### Task 93: `fatal` goes; a test keeps exits in `main.go`; docs

**Files:**
- Modify: `command/helpers.go` (`fatal`, `onFatal`, `orExit`, `exitOn` go), `main_test.go`, `README.md`, `apps/cli/doc.go`
- Test: `main_test.go`

**Interfaces:**
- Produces, in `main_test.go`:
  ```go
  // TestOnlyMainExits parses every non-test .go file in the module, except
  // tools/ and prototype/ (programs of their own) and folders starting
  // with ".", and fails on a call to os.Exit, syscall.Exit, or the
  // standard library log's Fatal, Fatalf or Fatalln, outside main.go's
  // main. It names each by file:line.
  func TestOnlyMainExits(t *testing.T)
  ```
  It resolves `os`, `syscall` and `log` through each file's imports, so `wisp/log` isn't mistaken for the standard library's.

- [ ] **Step 1: Write the failing test** `TestOnlyMainExits`. Before this task's Step 3 it names `command/helpers.go`'s `fatal`.
- [ ] **Step 2:** Run `go test . -run TestOnlyMainExits -count=1`. Expected: FAIL, naming `command/helpers.go:15`.
- [ ] **Step 3:** Delete `fatal`, `onFatal`, `orExit` and `exitOn`. The compiler names any caller left; there should be none.
- [ ] **Step 4: Docs.**
  - `README.md`'s developer section gains "Errors and exit codes":
    - code below the apps returns `errs` errors with a code, and never exits;
    - `main.go`'s `run` turns them into the exit code and the text through `apps/cli`;
    - every failure exits 1, and why (Decision 3);
    - the exceptions (Decision 4);
    - hooks never exit 2 except a repo hook's own answer.
  - `apps/cli/doc.go` lists the table's role.
- [ ] **Step 5:** Run the full suite (golden: unchanged since Task 77), deplint, `diagram`, lint and `sqlc diff`. Expected: PASS. Then:
  - `grep -rn 'os\.Exit' --include='*.go' . | grep -v _test | grep -v '^./tools/\|^./prototype/'` prints only `main.go`'s one line;
  - `git log --oneline -- command/testdata/exits.golden` prints one commit.
- [ ] **Step 6: Rehearsal.** Build `origin/main` (before 4d) and this branch. In two sandboxes, run every golden case and also:
  - `wisp list --all`, `wisp info P`, `wisp explain P`;
  - `wisp remove P/frontend` from inside `P`'s session, which takes the detached `_cleanup` path.

  Expected: identical stdout, stderr and exit codes. Put the commands and the `diff` output in the report.
- [ ] **Step 7:** Commit: `command: no exits below main; a test keeps it so`. The PR body says:
  - stage 4 is complete;
  - which behaviour changed (Decisions 8 and 11, both in earlier PRs);
  - there's no migration, so rolling back is installing the previous build.

**4d merged and installed completes stage 4.** Stage 5 (the composer) starts from it. Stage 6 adds `parked`, and stage 7 adds `unavailable` and the `wire.Error` ↔ `errs.Error` conversion in `client`.

---

## Appendix A: every exit site on `a1fbdd7`, and what it becomes

"Golden" means Task 77's file pins it. Line numbers are `a1fbdd7`'s.

### A1. `os.Exit` in `command/` (34)

| Site | Function | Today | After | Task | Pinned by |
|---|---|---|---|---|---|
| `add.go:72` | `RunAdd` | usage text, 1 | `usage`, plain | 86 | `add_e2e_test.go`, golden |
| `rename.go:39` | `RunRename` | usage, 1 | `usage` | 88 | golden |
| `resume.go:30` | `RunResume` | usage, 1 | `usage` | 87 | golden |
| `list.go:50` | `RunList` | usage, 1 | `usage` | 84 | golden |
| `db.go:15` | `RunDB` | usage, 1 | `usage` | 85 | golden |
| `hooks.go:42` | `RunInstallHooks` | usage, 1 | `usage` | 85 | golden |
| `about.go:22` | `RunAbout` (closure, 2 calls) | usage, 1 | `usage` | 85 | golden |
| `import.go:27` | `RunImport` | usage, 1 | `usage` | 85 | golden |
| `complete.go:106` | `RunCompletion` | usage, 1 | `usage` | 84 | golden |
| `remove.go:57` | `RunRemove` | usage, 1 | `usage` | 90 | golden |
| `remove.go:226` | `RunCleanup` | usage, 1 | `usage` | 90 | golden |
| `prune.go:53` | `RunPrune` | usage, 1 | `usage` | 85 | golden |
| `archive.go:23` | `RunArchive` | usage, 1 | `usage` | 85 | golden |
| `pick.go:37` | `RunPick` | usage, 1 | `usage` | 92 | golden |
| `migrate.go:75` | `RunMigrate` | usage, 1 | `usage` | 91 | golden |
| `migrate.go:1122` | `RunMigrateTask` | usage, 1 | `usage` | 91 | golden |
| `setup.go:35` | `RunSetup` (closure, 3 calls) | usage, 1 | `usage` | 89 | golden |
| `info.go:27` | `RunInfo` | usage, 1 | `usage` | 84 | golden |
| `done.go:22` | `RunDone` (closure, 3 calls) | usage, 1 | `usage` | 85 | `done_test.go`, golden |
| `title.go:23` | `RunTitle` | usage, 1 | `usage` | 85 | golden |
| `status.go:54` | `RunPane` (closure, 7 calls) | usage, 1 | `usage` | 92 | golden |
| `status.go:263` | `RunHook` | usage, 1 | `usage` | 92 | golden |
| `status.go:622` | `RunExplain` | usage, 1 | `usage` | 84 | golden |
| `restore.go:236` | `setResume` (closure, 4 calls) | usage, 1 | `usage` | 92 | golden |
| `purge.go:101` | `RunPurge` | silent, 1 | `Quiet(internal)` | 92 | none |
| `migrate.go:175` | `RunMigrate` | silent, 1, after step lines | `Quiet(internal)` | 91 | `migrate_e2e_test.go` (output) |
| `setup.go:81` | `rerun` | silent, 1, after each failure | `Quiet(internal)` | 89 | none (Task 89 adds) |
| `setup.go:201` | `runInWindow` | prints, waits for `q`, 1 | `Quiet(internal)` | 89 | none |
| `setup.go:212` | `runInWindow` | after a failed setup not retried, 1 | `Quiet(internal)` | 89 | none |
| `restore.go:597` | `RunWatchAgent` | silent, 1 | `Quiet(usage)` | 84 | golden |
| `move.go:45` | `MoveFromWs` | background: 0, silent | `main.go`'s rule (Decision 4) | 81 | golden |
| `daemon.go:48` | `RunDaemon` | `daemonMain`'s code | `Quiet(internal)` on 1 | 81 | `daemon_test.go`, golden |
| `hook_router.go:31` | `RunHookRouter` | the router's code | returned to `run` | 81 | `hook_router_e2e_test.go`, golden |
| `helpers.go:15` | `fatal` | `wisp: <msg>`, 1 | deleted | 93 | |

### A2. `fatal(` in `command/` (132)

`%v` means `fatal("%v", err)`. It becomes `return err`, and the code is whatever `err` carries (`internal` if none). Codes in **bold** come from lib (Task 79) or target lookup (Task 83).

| File | Function | Lines | Text | After | Task | Pinned by |
|---|---|---|---|---|---|---|
| `about.go` | `RunAbout` | 48 | `%v` (`setAbout`) | internal | 85 | |
| `actor.go` | `refuseAgent` | 32 | the refusal | **refused_for_agent** | 82 | refusal tests, golden |
| `add.go` | `RunAdd` | 83 | `wisp add must be run from within a git repository, …` | usage | 86 | none (Task 86 adds) |
| `archive.go` | `RunArchive` | 34 | `a task is archived whole; …` | usage | 85 | golden |
| | | 40, 53 | `%v` | internal | 85 | |
| | | 47 | `archived, but couldn't switch away …: %v` | internal | 85 | |
| `db.go` | `RunDB` | 26 | `%v` (`BackupToRestore`) | internal | 85 | |
| | | 35 | `restoring %s: %v` | internal | 85 | |
| `done.go` | `RunDone` | 47 | `a task is marked whole; …` | usage | 85 | `done_test.go` |
| | | 66, 70, 76 | `%v` | internal | 85 | |
| | | 73 | `recording %s for %s: %v` | internal | 85 | |
| `hooks.go` | `RunInstallHooks` | 50, 103, 107, 110 | `%v` | internal | 85 | golden (103) |
| | | 54 | `%s: %v` (the settings path) | internal | 85 | |
| | | 99 | `backing up %s: %v` | internal | 85 | |
| | `claudeSettingsPath` | 138 | `%v` | internal | 82 | |
| `import.go` | `RunImport` | 35, 42 | `%v` | internal | 85 | |
| | `adoptWorktrees` | 82 | `adopting worktrees: %v` | internal | 82, 85 | |
| `list.go` | `RunList` | 58 | `failed to list tasks: %v` | internal | 84 | |
| | `printJSON` | 165 | `%v` | internal | 82 | |
| `migrate.go` | `RunMigrate` | 86 | `%v` (the lock: `a wisp migrate is already running …`) | conflict | 91 | |
| | | 92, 170 | `%v` | internal | 91 | |
| | `spawnMigrate` | 1086 | `couldn't switch away from %s to move it (%v); …` | internal | 91 | |
| | | 1094 | `starting the move of %s: %v` | internal | 91 | |
| | `RunMigrateTask` | 1128 | `not a task id: %s` | usage | 91 | |
| | | 1134 | `%v` (the lock) | conflict | 91 | |
| | | 1165 | `%v` (planning) | internal | 91 | |
| | | 1173 | `%s: %v` (the step) | the step's | 91 | |
| `move.go` | `MoveFromWs` | 47 | `couldn't move ws's state from …` | internal | 81 | golden |
| `pick.go` | `RunPick` | 46 | `wisp pick runs inside tmux (…)` | usage | 92 | none (Task 92 adds) |
| | | 67 | `%v` (Bubble Tea) | internal | 92 | |
| | | 73 | `restarting the picker: %v` | internal | 92 | |
| `prune.go` | `RunPrune` | 44 | `%v` (`parseAge`) | usage | 85 | golden |
| | | 60 | `%v` | internal | 85 | |
| `purge.go` | `RunPurge` | 90 | `failed to load config: %v` | internal | 92 | |
| | | 93, 97 | `%v` | internal | 92 | |
| `remove.go` | `RunRemove` | 79 | `%v` (`refuseMainCheckout`) | **conflict** | 90 | |
| | | 86 | `%s has %d %s on a detached HEAD, …` | conflict | 90 | `remove_e2e_test.go` |
| | | 91 | `%v` (`refuseRemove`) | **conflict** | 90 | `remove_e2e_test.go` |
| | | 108 | `failed to switch away from session: %v` | internal | 90 | |
| | `RunCleanup` | 232 | `not a worktree id: %s` | usage | 90 | |
| | `spawnCleanup` | 304, 308 | `failed to spawn cleanup: %v` | internal | 90 | |
| | `cleanup` | 331 | `%v` (`no worktree %s`) | not_found | 90 | |
| | | 335 | `%v` (`refuseOldLayout`) | **conflict** | 90 | |
| | | 338 | `%v` (`refuseMainCheckout`) | **conflict** | 90 | |
| | | 371 | `%v` (teardown) | internal | 90 | |
| | | 386 | `failed to kill tmux session: %v` | internal | 90 | |
| | | 411 | `failed to remove worktree: %v` | internal | 90 | |
| | | 452 | `failed to delete worktree record: %v` | internal | 90 | |
| `rename.go` | `RunRename` | 43 | `%v` (`ValidateName`) | **usage** | 88 | |
| | | 52 | `a task is renamed whole; …` | usage | 88 | |
| | | 58 | `%s is already called %s` | conflict | 88 | |
| | | 63 | `%s is running, and …` | conflict | 88 | golden |
| | | 110 | `can't rename %s to %s:\n  …` | conflict | 88 | `scope_e2e_test.go` |
| | | 117 | `moving %s: %v` | internal | 88 | |
| | | 132, 134 | `git couldn't follow the move of %s…` | internal | 88 | |
| | | 149, 152 | `renaming the records: %v…` | internal | 88 | |
| `restore.go` | `setResume` | 270 | `not in a tmux pane (no $TMUX_PANE); run set-resume …` | not_found | 92 | |
| | | 277, 282, 289, 295, 303 | `%v` | internal | 92 | |
| | `resumeAll` | 776 | `failed to attach to tmux session: %v` | internal | 87 | |
| `resume.go` | `RunResume` | 44 | `the worktree of %s no longer exists` | not_found | 87 | |
| | | 58, 75, 90, 101 | `%v` | internal | 87 | |
| | | 111 | `failed to attach to tmux session: %v` | internal | 87 | |
| `setup.go` | `RunSetup` | 50 | `%v` (`Wait`) | internal | 89 | |
| | `runInWindow` | 160, 215 | `%v` | internal | 89 | |
| | | 163 | `setup run %d isn't %s's` | usage | 89 | |
| | `beginSetup` | 264 | `%v` | internal | 82 | |
| | `loadConfig` | 337 | `failed to load config: %v` | internal | 82 | |
| `status.go` | `RunPane` | 115 | `not in a tmux pane (no $TMUX_PANE); pass --pane` | not_found | 92 | golden |
| | | 119, 123 | `%v` | internal | 92 | |
| | `RunJump` | 601, 606, 613 | `%v` | internal | 84 | |
| | `RunExplain` | 648 | `no panes recorded for %s` | not_found | 84 | |
| | `RunTmuxInit` | 687, 720 | `%v` | internal | 84 | |
| `store.go` | `openStore` | 21, 25 | `%v` | internal | 82 | |
| | | 30 | `importing old records from %s: %v` | internal | 82 | |
| `target.go` | `isRepoName` | 187 | `%v` | internal | 82 | |
| | `mustTarget` | 270 | `%v` (lookup) | **not_found / usage** | 83 | `target_test.go`, golden |
| | `mustChange` | 280 | `%v` (`refuseOldLayout`) | **conflict** | 83 | `remove_e2e_test.go` |
| | `mustWorktree` | 296 | `%s has more than one worktree; name one, as %s` | usage | 83 | golden |
| `task.go` | `addTask` | 242 | `%v` (`ValidateName`) | **usage** | 86 | |
| | | 251 | `reading the brief: %v` | internal | 86 | |
| | | 261 | `%v` (`refuseRepoName`) | **conflict** | 86 | golden |
| | | 273, 284, 332, 363, 370, 390, 398, 431, 448, 454, 470, 473, 478, 486 | `%v` | internal | 86 | |
| | | 280 | `--brief is only for a new task` | usage | 86 | `brief_test.go`, golden |
| | | 288 | `%v` (`refuseOldLayout`) | **conflict** | 86 | |
| | | 292 | `%s exists and isn't a task's folder` | conflict | 86 | golden |
| | | 347 | `%s is in the old layout: run wisp migrate first` | conflict | 86 | |
| | | 350 | `%s already exists` | conflict | 86 | |
| | | 368 | `%v (and removing its record failed: %v)` | internal | 86 | |
| | | 374, 377 | `creating the %s worktree: %v…` | internal | 86 | `remove_test.go` (text) |
| | | 497 | `failed to attach to tmux session: %v` | internal | 86 | |
| `title.go` | `RunTitle` | 27 | `wisp title is for an agent naming its conversation; …` | usage | 85 | golden |
| | | 33 | `wisp title names the conversation of an agent in a wisp task's pane; this isn't one` | not_found | 85 | golden |
| | | 36 | `%v` (`ErrNoConversation`) | **not_found** | 85 | |

### A3. `must*` calls in `command/` (13)

| Calls | Sites | After | Task |
|---|---|---|---|
| `mustChange` | `rename.go:49`, `resume.go:38`, `remove.go:62`, `archive.go:31`, `setup.go:71`, `about.go:45`, `done.go:45` | `lookupChange`, through `orExit` until the command converts | 83, then 85–90 |
| `mustTarget` | `info.go:36`, `status.go:643`, `target.go:278` (in `mustChange`), `target.go:289` (in `mustWorktree`) | `lookupTarget` | 83, then 84 |
| `mustWorktree` | `setup.go:46`, `setup.go:157` | `lookupWorktree` | 83, then 89 |

### A4. `main.go` and `lib/`

| Site | Today | After |
|---|---|---|
| `main.go:69` | no arguments: usage on stdout, 0 | `run` returns 0 (Decision 4) |
| `main.go:138` | `_daemon`: `wispd.ExitCode` | `run` returns it |
| `main.go:144` | unknown command: 1 | `run` returns `cli.Finish(errs.UsageText(…))` after the same stderr, then stdout |
| `lib/domain-platform-policy/check/check.go:13` | `mustLoad()` panics on a bad embedded policy file | stays (Decision 12); `check_test.go` validates the file |
| `lib/common/qid/qid.go:41` | `uuid.MustParse` after the pattern matched | stays |
| `lib/common/qid/qid.go:83, 94` | panic on `crypto/rand` failing | stays |
| `lib/gateway/sqlite/legacy.go:25, 26` | `MustRegister…` at init | stays |
| `regexp.MustCompile` (`task.go:69`, `qid/legacy.go:9`, `qid/qid.go:16`, `claude/claude.go:239`; `taskhook` ×4) | literals at init | stays |
| `lib/common/testenv` | panics in test support | stays |

## Questions only the owner can answer

1. **Distinct exit codes now, or later?** The plan exits 1 for every code (Decision 3). The alternative is giving `usage`, `not_found`, `refused_for_agent` and `conflict` their own codes, avoiding 2.
   - **Recommended: 1 for all now.** Nothing reads more than non-zero today, and the change is one table row whenever a script wants it.
2. **Decision 8:** `wisp resume --all` and `wisp migrate` carry on past a task whose setup run can't be recorded, instead of stopping at it.
   - **Recommended: accept.** It is how both already treat every other failure of one task, and it needs the database itself to fail.
3. **Decision 11:** a panic in `wisp hook` exits 0, writing the panic to stderr, instead of 2, which blocks Claude.
   - **Recommended: accept.** It is the design's "Hooks never block or fail an agent". Other commands keep Go's default, so bugs you hit by hand still show.
