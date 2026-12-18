# wisp tasks Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Make every wisp workspace a task (a folder of repo worktrees with one session), let agents add worktrees and start tasks, route each repo's hooks and permissions to work in that repo, record events for metrics, add an outcome line and an agent skill, and migrate today's workspaces.

**Architecture:** The container becomes `task.Task` (today's `sessions` row) holding `task.Worktree` records (today's `workspaces` rows); the old lone-workspace code paths go. New pieces: a target resolver (`<task>`, `<task>/<repo>`), an actor (`user` or `agent`, from `CLAUDECODE`), an append-only `events` table, a `wisp _hook` router that runs each repo's Claude Code hooks and permission rules for calls in that repo, an embedded skill, and a one-off `wisp migrate`.

**Tech Stack:** Go 1.26, SQLite (modernc), tmux 3.8, bubbletea; Claude Code hooks (JSON on stdin, `hookSpecificOutput`).

**Spec:** `docs/design/2026-12-08-wisp-tasks-design.md` (the authority; read it before Task 1).

## Global Constraints

- Repo `~/worktrees/ws/ws`, branch `ws`. Local commits only; never push; no PRs.
- Every commit message ends with `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.
- Each task ends green: `gofmt -l .` prints nothing, `go vet ./...` clean, `go test ./... -count=1` passes.
- Tests that run wisp, git or tmux use the sandbox in `command/sandbox_test.go` (fake `HOME`, `XDG_STATE_HOME` in a temp folder, private tmux socket via `WISP_TMUX_SOCKET`, `WISP_NOTIFIER=off`). Never touch the real tmux server, `~/.config/wisp`, `~/.local/state/wisp`, `~/worktrees`, `~/.wisp` or `~/work` in tests.
- The tmux options `@ws_*` and the notifier bundle id `dev.ws.notifier` keep their names.
- Untracked `GLOSSARY.md` and `prototype/` in the repo are not to be touched.
- Vocabulary in everything a person or agent reads: **task**, **worktree**, **repo** (the repository). The word "workspace" is retired, in code too, except in migration code and messages that name the old layout.
- Schema changes are new entries in `store/schema.go`'s `migrations`; never edit a shipped one.
- Agent detection is exactly `os.Getenv("CLAUDECODE") == "1"`.
- Paths: `tasks_dir` default `~/.wisp/tasks`; trash `<tasks_dir>/.trash`; a task's worktree `<tasks_dir>/<task>/<repo>`; brief `<tasks_dir>/<task>/BRIEF.md`; task settings `<tasks_dir>/<task>/.claude/settings.json`; router log `~/.local/state/wisp/logs/hook.log`; skill `~/.claude/skills/wisp/SKILL.md`.
- Status events kept 90 days; events kept forever.
- Don't install to `~/.local/bin` or run `wisp migrate` on the real machine as part of any task; installation and migration are the user's step after the plan.

## Review Focus

1. **Paths that differ only by symlink** (`/var` vs `/private/var`, a `tasks_dir` given with `~`): the router and `currentTask` must match a hook's `cwd` or `file_path` to a task and worktree after `filepath.EvalSymlinks` on both sides; a miss silently disables a repo's guardrails. Test: `TestRouteMatchesAPathThroughASymlinkedTasksDir` (Task 10).
2. **The router is on every tool call**: with no repo involved it must return without reading any settings file or the database. Test: `TestRouteWithNoRepoReadsNothing` (Task 10).
3. **A migration interrupted halfway** (folder moved, records not updated, or the reverse) must be finished by running `wisp migrate` again, never duplicated or lost. Test: `TestMigrateFinishesAMoveInterruptedAfterTheRename` (Task 13).
4. **wisp processes racing**: an agent's `wisp add --repos` while the user archives the same task, or two `add`s for one task; the second must fail cleanly or join, never leave a worktree without a record. Test: `TestTwoAddsToOneTaskLeaveOneWorktreeEach` (Task 5).
5. **CLAUDECODE leaking into processes that aren't the agent**: windows wisp opens for a task an agent created must not inherit `CLAUDECODE`, or the user's own commands in them would count as an agent's. Test: `TestWindowsOpenedByAnAgentDontCountAsTheAgent` (Task 7).

---

### Task 1: Rename the model in the code: task and worktree

Pure refactor; behaviour unchanged. Every existing test passes with only renames.

**Files:**
- Rename: `workspace/` → `task/` (`workspace.go` → `task.go`, `rename.go`, `import.go`, tests)
- Modify: `store/schema.go` (migration 2), every importer of `wisp/workspace` (33 files), `session/session.go` (table name)
- Test: `store/store_test.go`

**Interfaces:**
- Produces: package `task`; `type Worktree` (was `workspace.Workspace`) with fields renamed `SessionID`→`TaskID`, `Session`→`TaskName`, `WorktreePath`→`Path`; functions keep their names (`task.Create`, `task.CreateInTask`, `task.Resolve`, `task.ResolveSession`→`task.ResolveTask`, `task.SessionWorkspaces`→`task.Members`, `task.List`, `task.Delete`, `task.SetArchived`, `task.Touch`, `task.Dormant`, `task.ValidateName`, `task.Rename`, `task.RenameConflicts`, `task.MovePath`, `task.Import`, `task.Adopt`, `task.LegacyDir`). Tables `tasks` (was `sessions`) and `worktrees` (was `workspaces`), column `task_id` (was `session_id`) in `worktrees` and `panes`; `status_events` unchanged here.

- [ ] **Step 1: Write the failing migration test**

```go
func TestMigration2RenamesSessionsAndWorkspaces(t *testing.T) {
	st := openTemp(t) // existing helper, or store.Open on t.TempDir()
	for _, table := range []string{"tasks", "worktrees"} {
		if !tableExists(st, table) { t.Errorf("no table %s", table) }
	}
	for _, table := range []string{"sessions", "workspaces"} {
		if tableExists(st, table) { t.Errorf("table %s still there", table) }
	}
	if !columnExists(st, "worktrees", "task_id") || !columnExists(st, "panes", "task_id") {
		t.Error("session_id wasn't renamed to task_id")
	}
}
```
Also a test that a database at migration 1 with one session and one workspace row opens with the same rows under the new names (`TestMigration2KeepsTheRows`).

- [ ] **Step 2: Run it; expect FAIL** — `go test ./store -run Migration2 -count=1` → "no table tasks".
- [ ] **Step 3: Add migration `{2, "tasks-and-worktrees", ...}`** using `ALTER TABLE ... RENAME TO` and `ALTER TABLE ... RENAME COLUMN`; update every SQL string that names the old tables or column (`grep -rn "sessions\|workspaces\|session_id" --include=*.go`).
- [ ] **Step 4: Rename the package and identifiers** (`git mv workspace task`; `gofmt -r` / gopls rename for the type and fields above); package doc comment describes a task and its worktrees.
- [ ] **Step 5: Run everything; expect PASS** — `go vet ./... && go test ./... -count=1`.
- [ ] **Step 6: Commit** — `refactor: name the model task and worktree, in code and tables`.

---

### Task 2: Config and layout: tasks_dir, task settings key, old root

**Files:**
- Modify: `config/config.go`, `command/purge.go`, `command/sandbox_test.go` (writes `tasks_dir`), README config section
- Test: `config/config_test.go`, `command/purge_test.go`

**Interfaces:**
- Produces: `Config.TasksDir string \`toml:"tasks_dir"\`` (default `~/.wisp/tasks`, `~` expanded); `Config.OldRoot string` read from `worktree_dir` (no default; empty when unset); `Task.Settings string \`toml:"settings"\``; `Task.ClaudeSettings` kept only to warn. `func trashDirs(cfg *config.Config) []string` returns `<TasksDir>/.trash` and, when `OldRoot` is set, `<OldRoot>/.trash`; `trashDir(cfg)` returns the first.

- [ ] **Step 1: Failing tests**

```go
func TestTasksDirDefaultsUnderDotWisp(t *testing.T) // cfg.TasksDir == filepath.Join(home, ".wisp", "tasks")
func TestWorktreeDirIsOnlyTheOldRoot(t *testing.T)  // worktree_dir = "~/worktrees" → OldRoot == home+"/worktrees", TasksDir still the default
func TestClaudeSettingsIsIgnoredWithAWarning(t *testing.T) // stderr contains "claude_settings" and "[task] settings"; Task.Settings == ""
func TestPurgeEmptiesTheOldTrashToo(t *testing.T) // entries in both trashes are deleted by one _purge
```
- [ ] **Step 2: Run; expect FAIL.**
- [ ] **Step 3: Implement** in `config.go` and `purge.go` (Purge runs once per trash dir). Every `cfg.WorktreeDir` use moves to `cfg.TasksDir`, except old-layout detection (Task 4) and migrate (Task 13).
- [ ] **Step 4: Run all; expect PASS.**
- [ ] **Step 5: Commit** — `feat: tasks live in ~/.wisp/tasks; worktree_dir is the old root`.

---

### Task 3: Every add makes a task; one session layout

**Files:**
- Modify: `command/add.go` (delete the lone-workspace path; `RunAdd` always calls `addTask`), `command/task.go`, `command/restore.go` (`buildSession`/`rebuild`: always `taskWindows`), `task/task.go` (`Create` only through `CreateInTask`; `IsTask` always set), `command/pick.go` (`Create`: `c` makes a new task from the selected task's first worktree's repo)
- Test: `command/add_e2e_test.go` (new), existing e2e tests updated to the task layout

**Interfaces:**
- Consumes: `task.Worktree`, `Config.TasksDir` (Tasks 1–2).
- Produces: `addTask(name string, repos []string, baseRef string, opt addOptions)` with `type addOptions struct{ NoAttach bool; About, Brief string }` (later tasks fill About/Brief). A task's tmux session is named `<task>`; agent windows open at the task folder; other windows `<repo>:<window>`; setup in `<repo>:setup`.

- [ ] **Step 1: Failing e2e tests**

```go
func TestAddFromARepoMakesATaskWithOneWorktree(t *testing.T) {
	s := newSandbox(t, agentAndShellConfig) // a claude-like agent window + a shell window
	s.repo("backend")
	s.wisp(s.path("src/backend"), "add", "feat", "--no-attach")
	// worktree at tasks/feat/backend on branch feat; session "feat";
	// agent window's pane cwd is tasks/feat; shell window named "backend:terminal"
}
func TestAddFromAnotherRepoJoinsTheTask(t *testing.T) // second repo → tasks/feat/frontend, windows frontend:* in session feat
```
- [ ] **Step 2: Run; expect FAIL** (worktree lands at `worktrees/backend/feat`).
- [ ] **Step 3: Implement.** Delete code only reachable for lone workspaces (`SessionName()`'s `repo/name` form, `InTask` branches in `buildSession`, `refuseTaskFolder`). Keep `refuseRepoName`.
- [ ] **Step 4: Update existing e2e tests** that assert the lone layout to the task layout; don't weaken what they check.
- [ ] **Step 5: Run all; expect PASS. Commit** — `feat: every wisp add makes or joins a task`.

---

### Task 4: Addressing and the commands on tasks; the old-layout gate

**Files:**
- Create: `command/target.go`, `command/target_test.go`
- Modify: `command/store.go` (`resolve`, `currentWorkspace` → use `resolveTarget`), `remove.go`, `setup.go`, `info.go`, `list.go`, `archive.go`, `resume.go`, `rename.go`, `prune.go`, `pick.go`, `complete.go`
- Test: `command/target_test.go`, e2e in `command/remove_e2e_test.go`, `command/list_test.go`

**Interfaces:**
- Produces:

```go
// target.go
type target struct {
	Task     *task.Task
	Members  []*task.Worktree
	Worktree *task.Worktree // nil: the whole task
}
// resolveTarget reads "<task>", "<task>/<repo>", a bare "<repo>" when cwd is
// inside a task holding it, or "" for the task cwd is in.
func resolveTarget(st *store.Store, cfg *config.Config, arg, cwd string) (target, error)
func currentTask(st *store.Store, cfg *config.Config, cwd string) (*task.Task, error) // by folder, symlinks resolved
func isOldLayout(cfg *config.Config, w *task.Worktree) bool // its path isn't under TasksDir
```
- Error text for the old order: `backend/feat is the old order: use feat/backend`.
- Old-layout gate: every command except `list`, `pick`, `hook`, `status-line`, `pane`, `jump`, `explain`, `info`, `migrate`, `db`, `import`, `_purge` refuses an old-layout target with `<name> is in the old layout: run wisp migrate first`.

- [ ] **Step 1: Failing unit tests for `resolveTarget`**: whole task; `<task>/<repo>`; bare repo from inside `tasks/feat/backend/lib`; `""` from inside a task; old order → the hint; unknown task → `no task called x`; repo not in task → `feat has no backend worktree`.
- [ ] **Step 2: Failing e2e tests**

```go
func TestRemoveTaskRemovesEveryWorktreeAndTheFolder(t *testing.T)
func TestRemoveOneWorktreeKeepsTheTask(t *testing.T)
func TestRemovingTheLastWorktreeRemovesTheTask(t *testing.T)
func TestListShowsOneRowPerTaskWithItsRepos(t *testing.T) // "feat  backend, frontend"
func TestCommandsOnAnOldLayoutWorktreeSayMigrate(t *testing.T) // a record whose path is under OldRoot: remove → "run wisp migrate first"; list still shows it
```
- [ ] **Step 3: Run; expect FAIL.**
- [ ] **Step 4: Implement.** `wisp remove <task>` no longer needs `--task` (accept and ignore it). `setup <task>` reruns every worktree's setup; `setup <task>/<repo>` one. `list --json` emits one object per task: `{"name","folder","repos":[{"repo","path","branch","missing"}],"archived","live","dormant"}`. `info` shows the task, or one worktree. Completion lists task names and `<task>/<repo>`.
- [ ] **Step 5: Run all; expect PASS. Commit** — `feat: address tasks and their worktrees; old-layout records say migrate`.

---

### Task 5: Finding repos; add inside a task

**Files:**
- Modify: `command/task.go` (`findRepo`, `addTask`), `command/add.go` (flags)
- Test: `command/task_test.go` (unit), `command/add_e2e_test.go`

**Interfaces:**
- Produces: `func findRepo(name, cwdRepo string, memberRepos []string, known map[string]string, isRepo func(string) bool) (string, error)` — order: `cwdRepo` if its base is `name`; sibling of `cwdRepo`; sibling of each member's main checkout; `known[name]`. Error: `can't find the frontend repo: looked beside <dirs>`.
- `wisp add --repos x` with no name, run inside a task, adds to that task.

- [ ] **Step 1: Failing tests**

```go
func TestFindRepoBesideATaskMembersMainCheckout(t *testing.T) // cwdRepo "", memberRepos ["/src/backend"], isRepo("/src/frontend") → "/src/frontend"
func TestAddReposFromTheTaskFolderAddsToThatTask(t *testing.T) // run in tasks/feat: `wisp add --repos frontend --no-attach` → tasks/feat/frontend exists, windows frontend:* in session feat
func TestTwoAddsToOneTaskLeaveOneWorktreeEach(t *testing.T) // two concurrent `add --repos frontend`: one succeeds, the other says it's already there or fails; exactly one record, one folder
```
- [ ] **Step 2: Run; expect FAIL. Step 3: Implement** (take the existing store write lock around the check-and-create in `addTask`). **Step 4: PASS. Step 5: Commit** — `feat: add finds repos beside the task's, and works from inside a task`.

---

### Task 6: The event log and actors

**Files:**
- Create: `event/event.go`, `event/event_test.go`, `command/actor.go`, `command/actor_test.go`
- Modify: `store/schema.go` (migration 3), `status/status.go` (status event task column; retention), every command that changes a task (add, remove, archive, resume, rename, setup completion)
- Test: as listed

**Interfaces:**
- Produces:

```go
// event/event.go
type Actor struct{ Kind, Task, Pane string } // Kind "user" | "agent"
type Event struct {
	At time.Time; Kind, Task, TaskID, Repo string
	Actor Actor; Detail map[string]any
}
const (TaskCreated = "task_created"; WorktreeAdded = "worktree_added"; WorktreeRemoved = "worktree_removed"
	TaskArchived = "task_archived"; TaskResumed = "task_resumed"; TaskRenamed = "task_renamed"; TaskRemoved = "task_removed"
	SetupFinished = "setup_finished"; AboutSet = "about_set"; HookBlocked = "hook_blocked"; RouterError = "router_error"; Migrated = "migrated")
func Record(st *store.Store, e Event) error
func Find(st *store.Store, kind, task, repo string) ([]Event, error) // newest first

// command/actor.go
func currentActor(st *store.Store) event.Actor // CLAUDECODE=1 → agent; Task/Pane from TMUX_PANE's @ws_pane and its task
func isAgent() bool
```
- Migration 3: `events(id INTEGER PRIMARY KEY, at TEXT NOT NULL, kind TEXT NOT NULL, task TEXT NOT NULL, task_id TEXT, repo TEXT, actor TEXT NOT NULL, actor_task TEXT, actor_pane TEXT, detail TEXT)` with indexes on `(task, at)` and `(kind, at)`; `status_events` gains `task TEXT`. No foreign keys from `events`.
- Note the name clash: `isAgent(command, allow)` in `task.go` (window commands) is renamed `isAgentCommand` here.

- [ ] **Step 1: Failing tests**

```go
func TestEventsOutliveTheTask(t *testing.T)            // add, remove → Find(st, TaskCreated, "feat", "") still returns 1, actor "user"
func TestAnAgentsAddIsRecordedAsTheAgents(t *testing.T) // env CLAUDECODE=1, TMUX_PANE of task other's agent pane → actor {agent, other, <pane id>}
func TestSetupFinishedRecordsExitAndDuration(t *testing.T)
func TestStatusEventsAreKept90Days(t *testing.T)       // an event 89 days old survives the prune; 91 days old goes
```
- [ ] **Step 2: FAIL. Step 3: Implement. Step 4: PASS. Step 5: Commit** — `feat: a durable event log with who did what`.

---

### Task 7: Agent mode

**Files:**
- Modify: `command/add.go`, `command/task.go`, `command/remove.go`, `command/archive.go`, `command/rename.go`, `command/resume.go`, `command/pick.go`, `command/migrate.go` (when it exists; Task 13 adds its check), `command/task.go` (`openWindows`: never pass `CLAUDECODE` on)
- Test: `command/agent_e2e_test.go` (new)

**Interfaces:**
- Consumes: `isAgent()`, `currentActor`, `event.Find` (Task 6).
- Produces: `func refuseAgent(what string)` printing `agents can't <what>; ask the user` and exiting 1.

- [ ] **Step 1: Failing e2e tests** (sandbox with `CLAUDECODE=1` added to the command's env)

```go
func TestAnAgentsAddNeverSwitchesTheClient(t *testing.T) // attached client stays on "keep" after agent's add of a new task without --no-attach
func TestAgentsCantArchiveRemoveRenameResumeOrPick(t *testing.T) // each exits 1 with "agents can't"
func TestAnAgentCanRemoveOnlyAWorktreeItAdded(t *testing.T) // added by the agent → removed; added by the user → refused
func TestAnAgentCantAddIntoAnotherExistingTask(t *testing.T) // archived task trim-logs → "trim-logs already exists; ask the user"
func TestAnAgentsAddSaysWhatToDoNext(t *testing.T) // output contains the folder, "frontend:setup" and "wisp setup --wait"
func TestWindowsOpenedByAnAgentDontCountAsTheAgent(t *testing.T) // a window of the new task: `env` has no CLAUDECODE
```
- [ ] **Step 2: FAIL. Step 3: Implement.** Own task = the task `currentActor().Task`; an agent's remove of `<task>/<repo>` needs an `worktree_added` event for it whose actor is an agent of that task, and is never forced. **Step 4: PASS. Step 5: Commit** — `feat: agents can add worktrees and start tasks, within limits`.

---

### Task 8: The outcome line

**Files:**
- Create: `command/about.go`
- Modify: `store/schema.go` (migration 4: `tasks.about TEXT`), `task/task.go`, `main.go`, `command/list.go`, `command/info.go`, `pick/data.go`, `pick/view.go`, `pick/model.go` (search), `command/complete.go`
- Test: `command/about_test.go`, `pick/view_test.go`, `command/list_test.go`

**Interfaces:**
- Produces: `task.SetAbout(st *store.Store, taskID, about string) error`; `Task.About string`; `pick.Item.About string`; `func aboutOrFallback(it *pick.Item) (text string, dimmed bool)` (empty → first agent's `Title`, dimmed).
- `wisp about [<task>] "<outcome>"`, `wisp about [<task>] --clear`; `wisp add --about "<outcome>"`; records `about_set` with the new text.

- [ ] **Step 1: Failing tests**

```go
func TestAboutSetsTheOutcomeAndRecordsIt(t *testing.T)
func TestPickerRowShowsTheOutcomeAfterTheName(t *testing.T)   // row line contains "feat" and "Retire the exclusion"
func TestPickerRowFallsBackToTheAgentTitleDimmed(t *testing.T)
func TestPickerSearchMatchesTheOutcome(t *testing.T)
func TestAnAgentCanSetOnlyItsOwnTasksOutcome(t *testing.T)
```
- [ ] **Step 2: FAIL. Step 3: Implement. Step 4: PASS. Step 5: Commit** — `feat: each task has a one-line outcome`.

---

### Task 9: Starting a task with a brief

**Files:**
- Modify: `command/add.go` (`--brief <file>`), `command/task.go` (first agent window's command)
- Test: `command/add_e2e_test.go`

**Interfaces:**
- Consumes: `addOptions.Brief`, `task.SetAbout` (Task 8).
- Produces: the brief copied to `<task>/BRIEF.md`; the first agent window runs `<agent command> <shell-quoted brief text>`; the outcome line is the brief's first non-empty line (leading `#` and spaces stripped) unless `--about` is given. `--brief` on an existing task: error `--brief is only for a new task`.

- [ ] **Step 1: Failing tests**

```go
func TestABriefStartsTheAgentOnIt(t *testing.T) // agent window command is a fake agent script that writes its argv to a file; file holds the brief text
func TestABriefsFirstLineBecomesTheOutcome(t *testing.T)
func TestBriefOnAnExistingTaskIsRefused(t *testing.T)
```
- [ ] **Step 2: FAIL. Step 3: Implement. Step 4: PASS. Step 5: Commit** — `feat: wisp add --brief starts the task's agent on a brief`.

---

### Task 10: The hook router: settings, routing, running repo hooks

**Files:**
- Create: `taskhook/settings.go`, `taskhook/route.go`, `taskhook/route_test.go`, `taskhook/settings_test.go`, `command/hook_router.go`
- Modify: `main.go` (`_hook`), `command/task.go` (write settings on create; replace a symlinked `settings.json`), `command/resume.go` (rewrite on resume)
- Test: as listed, plus `command/hook_router_e2e_test.go`

**Interfaces:**
- Produces:

```go
// settings.go
// TaskSettings is <task>/.claude/settings.json: base (the [task] settings
// file, may be nil) plus one router entry per event, matcher "*".
func TaskSettings(base []byte, exe string) ([]byte, error)

// route.go
type RepoDir struct{ Name, Dir string } // a worktree of the task
type Runner func(command, dir string, stdin []byte, timeout time.Duration) (exit int, stdout, stderr []byte)
type Result struct {
	Exit           int    // 0 or 2
	Stdout, Stderr []byte // Stdout: hookSpecificOutput JSON when there's a decision
	Blocks         []Block
}
type Block struct{ Repo, Hook, Target string }
// Route decides one hook call. repos are the task's worktrees; settings
// reads a worktree's .claude/settings.json.
func Route(event string, input []byte, repos []RepoDir, settings func(dir string) ([]byte, error), run Runner) Result
func Targets(input map[string]any, repos []RepoDir) []RepoDir // which repos a call is about
```
- `wisp _hook <PreToolUse|PostToolUse>`: reads stdin; finds the task from `cwd` (Task 4's `currentTask`); calls `Route`; writes stdout/stderr; exits with `Result.Exit`.
- Targets rules are the design's section 4 step 2. Matchers are regexes on `tool_name`; `""`, missing or `"*"` match all.
- Combining: first exit-2 hook blocks (stderr prefixed `backend: `); JSON `permissionDecision` deny > ask > allow; `additionalContext` joined with newlines.

- [ ] **Step 1: Failing unit tests**

```go
func TestTargetsAFileToolByItsPath(t *testing.T)            // file_path tasks/feat/frontend/src/a.ts → [frontend]
func TestTargetsBashByItsCwd(t *testing.T)                  // cwd tasks/feat/backend/lib → [backend]
func TestTargetsBashFromTheTaskFolderByNamedFolders(t *testing.T) // "git -C backend status && cd frontend" → [backend frontend]
func TestTargetsNothingForAnMCPTool(t *testing.T)
func TestRouteRunsOnlyTheTargetReposHooks(t *testing.T)     // backend PreToolUse Write|Edit hook exits 2; an Edit in frontend → Exit 0, runner never called for backend
func TestRouteBlocksWithTheReposMessage(t *testing.T)       // Edit in backend → Exit 2, Stderr "backend: no casting"
func TestRouteRunsHooksInTheirRepo(t *testing.T)            // runner got dir == backend dir; CLAUDE_PROJECT_DIR == backend dir
func TestRouteDropsSessionLevelHooks(t *testing.T)          // UserPromptSubmit hooks in a repo are never run (router only registered for tool events; Route ignores other events)
func TestRouteWithNoRepoReadsNothing(t *testing.T)          // settings func and runner never called
func TestRouteMatchesAPathThroughASymlinkedTasksDir(t *testing.T)
func TestTaskSettingsHasOnlyTheBaseAndTheRouter(t *testing.T)
```
- [ ] **Step 2: FAIL. Step 3: Implement** (`Runner` in `command/hook_router.go` sets `CLAUDE_PROJECT_DIR` and `cwd`, honours `timeout` seconds, default 60). **Step 4: e2e** `TestATasksSettingsAreWrittenOnAddAndResume` (file exists, is a regular file, contains `_hook PreToolUse`). **Step 5: PASS. Step 6: Commit** — `feat: route each repo's hooks to work in that repo`.

---

### Task 11: The router: permissions, failure modes, events

**Files:**
- Create: `taskhook/permissions.go`, `taskhook/permissions_test.go`
- Modify: `taskhook/route.go`, `command/hook_router.go`
- Test: as listed

**Interfaces:**
- Produces: `func Decide(settings []byte, toolName string, input map[string]any, repoDir string) string` → `"deny"`, `"allow"` or `""`. Rule forms: `Bash(cmd)` (exact), `Bash(prefix:*)` (prefix), `Read(path)`/`Edit(path)` (gitignore-style glob relative to `repoDir`; `Edit` covers `Write`, `MultiEdit`, `NotebookEdit`). deny checked before allow. Unknown forms are ignored.
- `Route` on `PreToolUse`: when no hook decided, `Decide` per target repo; any deny → deny; all allow → allow; else no decision.
- Failure modes: a target repo's settings that exist but don't parse → Exit 2, `backend: can't read .claude/settings.json: <err>`; an error in the router itself → Exit 0, a line in `hook.log`, a `router_error` event.
- Every block (hook exit 2, deny) → `hook_blocked` event with `{event, tool, hook, repo, target}`.

- [ ] **Step 1: Failing tests**

```go
func TestDecideAllowsAPrefixRule(t *testing.T)   // Bash(pnpm --filter @acme/* run jest:*) vs "pnpm --filter @acme/core run jest x" → allow
func TestDecideDenyBeatsAllow(t *testing.T)
func TestDecideEditRuleCoversWrite(t *testing.T)
func TestRouteAllowsByTheTargetReposRules(t *testing.T) // `sqlfluff lint x` in tools → allow; same in backend → no decision
func TestUnreadableRepoSettingsBlockThatRepo(t *testing.T)
func TestARouterErrorLetsTheCallThroughAndIsLogged(t *testing.T)
func TestBlocksAreRecorded(t *testing.T)
```
- [ ] **Step 2: FAIL. Step 3: Implement. Step 4: PASS. Step 5: Commit** — `feat: route each repo's permissions; record blocks`.

---

### Task 12: The wisp skill

**Files:**
- Create: `skill/SKILL.md`, `skill/skill.go` (`//go:embed SKILL.md`), `skill/skill_test.go`
- Modify: `command/hooks.go` (`install-hooks` installs the skill; `--remove` removes it)
- Test: `command/hooks_test.go`

**Interfaces:**
- Produces: `skill.Text []byte`; `func installSkill(home string) error` — writes `~/.claude/skills/wisp/SKILL.md` when absent or when its frontmatter has `managed-by: wisp`; otherwise warns and leaves it.
- Write `SKILL.md` following `mattpocock-skills:writing-for-agents`; content is the design's section 6 plus the outcome line. Frontmatter: `name: wisp`, a `description` that triggers when working inside `~/.wisp/tasks` or on adding repos/starting tasks, and `managed-by: wisp`.

- [ ] **Step 1: Failing tests**

```go
func TestSkillNamesEveryAgentCommand(t *testing.T) // Text contains "wisp add --repos", "wisp setup --wait", "wisp about", "--brief", "wisp remove"
func TestInstallHooksInstallsTheSkill(t *testing.T)
func TestInstallHooksLeavesASkillThatIsntWisps(t *testing.T)
```
- [ ] **Step 2: FAIL. Step 3: Write the skill and installer. Step 4: PASS. Step 5: Commit** — `feat: a wisp skill for agents, installed with the hooks`.

---

### Task 13: wisp migrate

**Files:**
- Create: `command/migrate.go`, `command/migrate_e2e_test.go`, `command/migrate_test.go`
- Modify: `main.go`, `command/rename.go` (share `claudeProjectLink`)

**Interfaces:**
- Produces:

```go
type migrateStep struct {
	Task      string
	Worktrees []*task.Worktree
	From, To  string // the old folder (lone worktree or task folder) and the new task folder or worktree
	Skip      string // why it's skipped, "" to move
	Live      bool
}
func migratePlan(st *store.Store, cfg *config.Config, statusOf func(*task.Worktree) []string) ([]migrateStep, error)
func migrateOne(st *store.Store, cfg *config.Config, s migrateStep) error // idempotent: finishes a half-done move
```
- `wisp migrate` prints the plan; `--yes` runs it. Refused for agents. Steps per the design's section 7; a step records a `migrated` event. Same-named lone worktrees in different repos: the step is skipped with `two workspaces called x: rename one first`. Old trash entries move into the new trash. Unmanaged folders under `OldRoot` are listed. The task the command runs in goes last, through `spawnCleanup`'s detached pattern, and the client is switched back to it.

- [ ] **Step 1: Failing tests**

```go
func TestMigratePlanSkipsTasksWithAgentsWorkingOrWaiting(t *testing.T)
func TestMigrateMovesALoneWorkspaceIntoATask(t *testing.T) // worktrees/backend/feat → tasks/feat/backend; git worktree list shows the new path; record path updated; session "feat" running if it was
func TestMigrateMovesATaskFolder(t *testing.T)
func TestMigrateResumesAgentsInTheirConversations(t *testing.T) // claude project folder for tasks/feat links to the old one
func TestMigrateFinishesAMoveInterruptedAfterTheRename(t *testing.T) // folder already at the new path, record still old → second run fixes the record and repairs git
func TestMigrateStopsOnTwoWorkspacesWithOneName(t *testing.T)
func TestMigrateIsRefusedForAgents(t *testing.T)
```
- [ ] **Step 2: FAIL. Step 3: Implement. Step 4: PASS. Step 5: Commit** — `feat: wisp migrate moves workspaces into tasks`.

---

### Task 14: Words everyone reads

**Files:**
- Modify: `README.md`, `main.go` (help), `command/complete.go`, `pick/view.go`, every user-facing message (`grep -rn -i "workspace" --include=*.go`), `docs/` in the repo if any page describes commands
- Create: a "For contributors" note in README mapping the code's `task.Task`/`task.Worktree` to the words

**Interfaces:** none new.

- [ ] **Step 1: Failing test**

```go
func TestNoUserFacingTextSaysWorkspace(t *testing.T) // help output, `wisp list` header, picker view of sample(): no "workspace" (case-insensitive) except migrate's messages
```
- [ ] **Step 2: FAIL. Step 3: Reword** README (tasks, worktrees, repos; new commands `about`, `migrate`, `add --repos/--brief/--about`, `_hook`, `[task] settings`, `tasks_dir`; agents section pointing at the skill), help, picker, messages. **Step 4: PASS. Step 5: Commit** — `docs: tasks, worktrees and repos everywhere a person reads`.

---

## After the plan (the user's steps)

1. Install: build to `~/.local/bin/wisp` (aside, then move), copy changed `scripts/` to `~/.config/wisp/scripts`.
2. Add `[task] settings` to `~/.config/wisp/config.toml` if wanted (for example, backend's Linear-skill reminder).
3. Run `wisp install-hooks` (installs the skill).
4. Run `wisp migrate`, read the plan, then `wisp migrate --yes`. Restart any Claude session started by hand in a moved folder.
5. Remove `worktree_dir` from the config once `~/worktrees/.trash` is empty.
