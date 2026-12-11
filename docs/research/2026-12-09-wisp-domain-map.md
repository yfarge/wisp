# A map of wisp as it is today

Date: 2026-12-09. Read the `wisp` Go CLI at `~/.wisp/tasks/wisp/ws`, read only, excluding `prototype/` and the untracked `GLOSSARY.md`. Paths below are relative to that folder. Line numbers are for the tree as it stood on this date.

## Question

What does wisp consist of today: its domain concepts, use cases, I/O boundaries, UI surfaces, package graph and tests? This is the input to redesigning it with domain layers, abstracted I/O and an acyclic package graph. It describes what exists. It doesn't propose the new design.

## Method

Read README.md, main.go, store/ and the schema in full. Four parallel readers then each took one area: core domain packages; status and hooks; lifecycle commands; and the picker plus tests. Each reported with file:line. Counts come from `go list` and greps over non-test `.go` files, outside `prototype/`. A few claims were checked again by hand, such as the 90-day retention, `last_window` being unused, and `pick` not importing `setup`. Counts are of call sites in source, not of calls at run time.

Size: 17,259 lines of non-test Go across 19 packages, plus 13,994 lines of tests. `command/` alone is 7,391 lines, 43% of the source.

The words follow README.md: **task**, **worktree**, **repo**, **session**, **pane**, **agent**, **status**, **conversation**, **outcome line** (`wisp about`), **conversation title** (`wisp title`), **setup**, **lifecycle hooks**, **number**, **port block**, **snapshot**, **resume command**, **picker**, **archive**, **remove**, **dormant**, **trash**, **event log**. "Workspace" is retired. It survives in migration 1's SQL and in the tmux options `@ws_session` and `@ws_pane`.

## Summary

- **Tables.** The state lives in one SQLite file. Seven tables hold it: `tasks`, `worktrees`, `panes`, `status_events`, `setup_runs`, `events` and `migrations`.
- **SQL.** It runs in 8 packages, 100 call sites in all:
  - task 38, status 29, store 13, setup 10, session 4, command 3, event 2, pick 1.
  - No repository interface sits in front of any of it. Every caller takes a `*store.Store` and runs SQL on `st.DB`.
- **The `tasks` row has three Go types.**
  - Its readers are `task.Task`, `session.Row`, the derived fields of `task.Worktree`, and five raw queries.
  - Its writers are task/, session/ and setup/. The task number is allocated in setup/.
- **tmux.** `tmux/` is a thin exec wrapper with no interface.
  - 136 of the 137 call sites into it are in `command/`. The other one is in `pick/data.go`.
  - About half go through the raw `tmux.Run` and `tmux.Output`, with argv and output parsing written inline in `command/`.
- **git.** It is called from `worktree/`, `config/`, `pick/` and 13 inline sites in `command/`.
  - The `git rev-parse --git-common-dir` lookup is written three times.
- **Domain rules in `command/`.** It holds most of them: removal safety, the port block arithmetic, rename collisions, migrate planning, restore orchestration, the status correction policy and notify rules. They sit next to tmux, git, ps, lsof and SQL in the same functions.
- **Fatal exits.**
  - `fatal()` has 134 call sites, all in `command/`; there are also 35 `os.Exit` calls.
  - `fatal` is called from helpers several levels deep, for example `isRepoName`, `beginSetup` and `loadConfig`/`openStore` inside `cleanup`.
- **Pure packages.** `restore/`, `taskhook/` (apart from reading settings files and the home folder) and most of `claude/` are already pure.
  - The pure parts of `status/` (`rank`, `Glyph`, `Describe`) and of `task/` (`Dormant`, `MovePath`) share their package with SQL.
- **The picker.**
  - It reads the store and tmux in-process, once a second.
  - Archive, remove, start, rerun setup and create shell out to the `wisp` binary itself.
  - Switch, leave and the unsaved-work check run tmux and git in-process.
- **Tests.**
  - Real SQLite everywhere.
  - Real tmux on a private socket (`WISP_TMUX_SOCKET`).
  - 117 of the 200 `command` tests build and run the binary inside a sandbox.
  - The only seams the tests use are function variables and function parameters. There is no fake store, fake tmux or fake git.

## 1. Domain concepts

### Tables (store/schema.go)

| Migration | Change |
|---|---|
| 1 `initial` (schema.go:6) | `sessions`, `workspaces`, `panes`, `status_events`, `setup_runs` |
| 2 `tasks-and-worktrees` (:85) | renames `sessions`→`tasks`, `workspaces`→`worktrees`, `session_id`→`task_id` in worktrees and panes |
| 3 `events` (:100) | adds the `events` table, with no foreign keys so it outlives its task; adds `status_events.task` |
| 4 `task-about` (:121) | adds `tasks.about`, the outcome line |
| 5 `migrate-progress` (:125) | adds `tasks.migrate_rebuild`, `migrate_finish`, `migrate_name` |
| 6 `setup-runs-worktree` (:136) | renames `setup_runs.workspace_id`→`worktree_id` |
| 7 `conversation-titles` (:143) | adds `panes.title_pending`, `title_set` |
| 8 `conversation-title-reminders` (:151) | adds `panes.title_goal` |

`migrations` (store/store.go:182) records the applied ids. `checkHistory` refuses a database whose history differs from this build (store.go:202). `NewerSchema` lets the long-running picker notice that a newer wisp migrated the database (store.go:264).

The database opens in WAL mode with `busy_timeout(5000)`, `_txlock=immediate` and foreign keys on (store.go:103-123). Every process opens the database itself, because there is no server (store.go:3).

### Entity list

| Concept | Go type(s) | Table / columns | Lifecycle and invariants | Written by | Read by |
|---|---|---|---|---|---|
| **Task** | `task.Task` (task/lookup.go:13: ID, Name, Folder, Number, About); `session.Row` (session/session.go:16: ID, Name, Folder, Snapshot, SnapshotAt, Stopped); and the derived fields of `task.Worktree` (TaskName, Folder, InTask, Number via four subqueries, task/task.go:158-163) | `tasks`: id, tmux_name, folder, is_task, number, stopped, last_window, snapshot, snapshot_at, about, migrate_* | Created inside `task.CreateInTask` (task.go:110) or `task.Create` for the old layout (task.go:73). Deleted by `task.Delete` once no worktree points at it (task.go:248). The name rule `^[a-zA-Z0-9_-]+$` is at task.go:60. "No task named like a repo" is enforced in command/ (`refuseRepoName`, command/task.go:524). Archived isn't a task column: a task counts as archived when all its worktrees are (command/list.go:97) | task, session, setup (number), command/about via task.SetAbout | task, session, setup, status (3 joins), pick/data.go:212, command/actor.go:41 |
| **Worktree** | `task.Worktree` (task/task.go:21-37); `Qualified()` repo/name (:40); `Address()` task/repo (:49) | `worktrees`: id, task_id, repo, repo_name, name, path, archived, adopted, missing, created_at, last_activity_at; UNIQUE(repo, name) | Insert in `CreateInTask` before `worktree.CreateIn` runs git. On a git failure it rolls back with `task.Delete` (command/task.go:297-335). Archive with `SetArchived` (task.go:256). `Touch` only moves `last_activity_at` forward (task.go:263). Delete with `task.Delete` (task.go:236), which also deletes `setup_runs` | task | task, pick, command (everywhere) |
| **Repo** | none: `Worktree.Repo` (normalised remote URL) and `RepoName` (short) are strings. `config.RepoConfig` is keyed by the URL (config/config.go:21) | `worktrees.repo`, `repo_name`; `events.repo` | The key comes from `config.NormalizeRemoteURL` (config/remote.go:7), or `repoOf`, which uses origin or else the main checkout path (command/store.go:63). The main checkout is found three ways (see 7) | command | command, config |
| **Number** | `int` on `Worktree.Number` and `Task.Number`; no type | `tasks.number` UNIQUE, NULL until first setup | Allocated as "lowest free" inside `setup.Begin` (setup/setup.go:69-72). Freed only when the tasks row is deleted (task/task.go:248). Passed on as `WISP_NUMBER` (hook/hook.go:77-91; command/setup.go:262) | setup | command/info, command/remove, setup |
| **Port block** | none | none | `20000 + 10*number`, 10 ports. Written twice in command/: `stopListeners` (command/remove.go:465) and `numberLine` (command/info.go:149). It is also in `scripts/setup/*.sh`. README says wisp has no built-in port logic, but `remove` kills listeners in the block | n/a | command |
| **Session snapshot** | `restore.Snapshot`, `Window`, `Pane` (restore/restore.go:18-38) | `tasks.snapshot` (JSON), `snapshot_at`, `stopped` | `session.Save` writes only on a change, or when activity drifted ≥1 min (session.go:27-47); it clears `stopped`. `MarkGone` sets `stopped` only for sessions that the same tmux server ran and no longer runs (session.go:57-71). The snapshot is rewritten by `task.Migrate` (task/migrate.go:91) and `task.Rename` (task/rename.go:109) | session, task | command/restore |
| **Pane / agent** | `status.Pane` (status/status.go:50-60); also `tmux.Pane` (tmux/tmux.go:251), `restore.Pane` (restore/restore.go:33) and `pick.Agent` (pick/data.go:23), four pane shapes in all | `panes` (24 columns: schema.go:37-59, plus migrations 7 and 8) | The pane id is the tmux pane option `@ws_pane`, claimed first-writer-wins by `tmux.ClaimPaneOption` (command/status.go:130). It is registered by `status.Register` (status.go:163) or lazily in `status.Set` (:188). `Detach` (:273) sets the status to none and `tmux_pane` to NULL. Rows go only by FK cascade from `tasks`. Nothing enforces one live row per `%N`: `ByTmuxPane` takes the first match (:249) | status, task (migrate.go:101, rename.go:129 write `resume_cwd`) | status, command, pick |
| **Agent kind** | none: a string | `panes.agent`: claude, omp or NULL | Hard-coded "claude" at command/status.go:251 and :418; `--agent` sets it at :95. `restore.allow` (config) lists the agents that resume | status | restore, pick |
| **Status** | `status.Status` (status/status.go:19-27): "", working, needs_you, done, idle | `panes.status`, `status_since`, `reason`, `seen` | Every write goes through `status.Set` (status.go:175-226). It writes only when the (status, reason) pair changes, and sets `seen = status != done` (:214). It compares-and-sets on `Expect` (status and status_since, :77-94) and inserts a status event, all in one transaction. Transitions come from `claude.Map` (claude/claude.go:63) for hooks, `claude.Correct` (:311) for the 5 s check, `status.Seen` (status.go:230) for focus, and SessionEnd. Ranking is at status.go:106 | status | status, pick, command |
| **Reason** | string constants (status.go:30-35): approval, question, failed, "setup failed" | `panes.reason`, `status_events.reason` | A failed turn's reason is `"failed: <error>"` (claude.go:89-94). It is matched by prefix (command/status.go:333) | status | status, pick |
| **Status event** | `status.Event` (status.go:97) | `status_events`: pane_id, at, from/to, reason, source, task | Source is hook, check, focus or setup (status.go:38-43); the schema comment lists only hook and check (schema.go:69). Retention is **90 days** (status.go:47), pruned on every status-line run. README:257 and schema.go:62 say 7 days | status | `wisp explain`, `status.LastUsed` (restore ordering) |
| **Conversation** | none of its own: fields of `status.AgentInfo` (status.go:439-447); `claude.Input.SessionID` (claude.go:23) | `panes.agent_session_id`, `transcript_path`, `recap`, `recap_at`, `last_prompt`, `last_reply` | `NewConversation` (status.go:474) clears the agent and title columns when the conversation id changes. There are two write rules: `SaveAgent` uses COALESCE, so an empty value keeps the old one (:450); `SaveTranscript` overwrites (:581). The transcript is read by `claude.ReadTranscript` (claude.go:137, the last 512 KiB) | status | pick, command/info, command/restore, command/rename (raw SQL) |
| **Conversation title** | `status.Titles` (status.go:485) | `panes.title`, `title_pending`, `title_set`, `title_goal` | `wisp title` → `AskTitle` (status.go:516). The UserPromptSubmit hook runs `applyTitle` (command/title.go:57-84): it emits `sessionTitle`, or a reminder in `additionalContext` when the goal changed. `title_set` is written (status.go:524) and never read | status | pick, command/title |
| **Outcome line** | `Task.About` (task/lookup.go:18), a string | `tasks.about` | Set by `task.SetAbout`; an empty value becomes NULL (lookup.go:51). Must be one line (command/about.go:70). An agent may set only its own task's line (about.go:45). The `<goal> · <state>` shape is only a SKILL.md convention, but `GetTitles` parses it in SQL (status.go:503) | command/about, command/task (add --about) | pick, list, info, status.GetTitles |
| **Resume command** | `status.Resume` (status.go:607); `restore.Record` (restore/restore.go:47); `restore.Plan` / `Kind` (:172-191) | `panes.resume_command` (JSON argv), `resume_cwd`, `owner_pid`, `owner_started`, `restore_state` | `SetResume` clears `restore_state` (status.go:620). `restore_state` is NULL, tried, failed or declined (status.go:598-604); the schema comment omits declined. The owner is identified by pid plus `ps lstart` in UTC (command/restore.go:54-75). The argv is rebuilt from the ps args, which loses arguments that contain spaces (restore.go:204) | status, task (resume_cwd on migrate and rename) | command/restore |
| **Event (event log)** | `event.Event`, `event.Actor` (event/event.go:18-34) | `events`: at, kind, task, task_id, repo, actor, actor_task, actor_pane, detail | Kinds are 12 untyped string constants (event.go:37-50). Actor kinds `user` and `agent` are strings too (:21-24). Validation: kind is required; task is required unless the kind is router_error; actor is required (:66-74). `RecordIn` takes an `Execer` so it can join a caller's transaction (:59) | event, called from 9 command files and task.Migrate | `agentMayRemove` (command/remove.go:119), migrate |
| **Actor** | `event.Actor`; computed by `currentActor` (command/actor.go:28-47) | `events.actor*` | An agent is a process with `CLAUDECODE=1`. Its pane comes from the tmux option `@ws_pane`; its task comes from raw SQL on panes joined to tasks (actor.go:41) | command | command (agent rules) |
| **Setup run** | `setup.Run` (setup/setup.go:33-41); `setup.State` (:198-206): NotRun, Succeeded, Running, Failed, Died | `setup_runs`: worktree_id, started_at, finished_at, exit_code, log_path, lockfile_hashes | `Begin` allocates the number and inserts a row; `Execute` runs the commands and updates the row; the last 20 are kept (:27). `StateOf` derives the state from the newest row, a `flock` on `logs/setup-<id>.lock` and an injected window check (:218-231). `Stale` compares the pnpm-lock and uv.lock hashes with the last success (:281). Rows are deleted by task.Delete (task.go:242) and rewritten by store.MoveState (store/move.go:139) | setup, task, store | setup, pick (via command), info |
| **Config** | `config.Config` (config/config.go:45-62), `Window` (:13), `RepoConfig` (:21), `Restore` (:27), `Task` (:34) | none: `~/.config/wisp/config.toml` | Defaults: tasks_dir `~/.wisp/tasks`; allow claude and omp; windows editor, claude and terminal (:114-125). Old hook names are rewritten with a warning (:206) | n/a | command (via `loadConfig`), purge, status |
| **Lifecycle hook** | none: names are keys of `map[string]bool` (config.go:185); `hook.Env` (hook/hook.go:14) | none | 11 names (README:213-215). `hook.Run` runs `<exec> sh -c <cmd>` with `WISP_*` set (hook.go:50-96). Call sites are in command/task.go, restore.go, remove.go and rename.go (see 3) | n/a | command |
| **Repo hook / permission rule (router)** | `taskhook.Permissions` (taskhook/permissions.go:16), route types in route.go | none: each worktree's `.claude/settings.json` | `taskhook.Route` (route.go:84) routes one tool call to the repos it targets, runs their hooks and merges the answers deny > ask > allow. It is pure apart from reading settings and resolving symlinks | n/a | command/hook_router |
| **Notification** | `notify.Note` (notify/notify.go:17), mood strings (:25-29) | none | Scheduled by spawning `wisp _notify <pane> <since>` (command/status.go:291). After 2 s it is dropped if the status changed or you're looking (:300-326) | n/a | n/a |
| **Migrate progress** | `task.MigrateState` (task/migrate.go:134) | `tasks.migrate_rebuild`, `migrate_finish`, `migrate_name` | The order SetMigrateName → SetMigrateRebuild → Migrate (sets finish) → FinishMigrate is written down only in a comment (command/migrate.go:647-671) | task | command/migrate |
| **Trash entry** | none: a path `<trash>/<label>-YYYYMMDD-HHMMSS[-N]` (worktree/trash.go:20) | none | A main checkout is never trashed (trash.go:60). `Purge` is serialised by a `.lock` flock (:116) | worktree | worktree |
| **Backup** | none: files | none | `VACUUM INTO` once a day from `openStore`, keeping 7 (store/backup.go:17-76). `wisp db restore` uses the driver's online restore through an anonymous interface assertion (:136) | store | command/db |

### Concepts that exist only as SQL columns or strings

- `tasks.last_window` is in the schema (schema.go:15). No Go code reads or writes it.
- `tasks.is_task` is read only as `Worktree.InTask`, through a subquery. `task.Task` has no field for it.
- `tasks.stopped` is read only through `session.Row.Stopped`. `task.Task` doesn't have it.
- `worktrees.adopted` and `worktrees.missing` are set once, at import or adopt (task/import.go:104, :176), and never updated. Commands check the disk instead (command/list.go:96; command/info.go:99-101).
- `panes.title_set` is written and never read.
- `panes.restore_state` values, event kinds, actor kinds, status event sources, the agent kind, hook names and reasons are untyped strings.
- The port block, the trash entry and the BRIEF.md file have no type at all.

### Same name, different meanings

`SessionID` means the **task id** in `status.Pane` (status.go:52), `status.Change` (:66) and `status.Resume` (:609). It means the **Claude conversation id** in `status.AgentInfo` (:440), `claude.Input` (claude.go:23) and `claude.Agent` (:288). "Session" also means the tmux session, which is named after the task.

## 2. Use cases

Dispatch is a `switch` in main.go:58-125. Before it, every run calls `log.Init`, then `command.MoveFromWs` (command/move.go:20), which moves `~/.config/ws` and the old state folder, then `command.HandleComplete` (Tab completion when `COMP_LINE` is set).

Commands you type call `openStore()` (command/store.go:19). It opens and checks the database, imports the old JSON records once, adopts old-root worktrees and writes the daily backup. Background commands use `quietStore()` (command/status.go:33), which only opens the database.

### Commands you type

| Command | Entry | What it does | Concepts | I/O |
|---|---|---|---|---|
| `add <task> [base] [--repos] [--about] [--brief] [--no-attach]` | add.go:37 → `addTask` task.go:182 | Creates a task, or adds repos to one. For each repo: before-hook, DB row, git worktree, events, after-hook. Then BRIEF.md, the outcome line and `.claude/settings.json`. Then builds the session, runs setup and attaches. Agents are forced to `--no-attach` and may only add to their own task (task.go:206-222) | task, worktree, repo, number, event, outcome line, setup run | SQL via task, event, setup; git via config.DetectRepoName and worktree; tmux new-session, new-window and options; fs (task folder, BRIEF.md, settings link); lifecycle hooks; plain stdout |
| `remove <task>[/<repo>] [--force] [--delete-branch]` | remove.go:38 → `cleanup` :248 | Checks every worktree first: main checkout, unsaved work, detached HEAD, agent rules. Then hooks, close windows or kill the session, kill port listeners, trash the worktree, prune the branch, delete logs and rows, record events, start purge. If its own window would close, it spawns `_cleanup` | task, worktree, number, port block, event, trash | git ×4 inline; lsof and SIGTERM; tmux; SQL via task, setup, event; fs (trash, RemoveAll); `wisp _purge` spawned |
| `archive [<task>]` | archive.go:16 | Marks worktrees archived, records an event, saves the snapshot, switches away and kills the session | task, worktree, snapshot, event | SQL via task, session, event; ps; tmux |
| `resume <task>` | resume.go:16 | Rewrites the task settings, unarchives, rebuilds the session from its snapshot and resume commands if it isn't running, starts agents, reruns a failed setup, attaches | task, snapshot, resume command, setup run, event | SQL; tmux (~24 ops through `buildSession`); ps; fs (transcript stat) |
| `resume --all` | restore.go:675 | Picks the sessions lost with the last tmux server (`restorable` :639), orders them by activity, rebuilds them and resumes agents 4 at a time | snapshot, resume command, status event (LastUsed) | SQL; tmux; ps; spawns `wisp _watch-agent` |
| `rename <old> <new> [--branch]` | rename.go:25 | Checks collisions in the DB, folder, session and branch. Moves the folder, runs `git worktree repair` with rollback, rewrites rows, renames branches, links Claude project folders, runs after-worktree-rename | task, worktree, snapshot, resume command, conversation | git ×5 inline; SQL via task.Rename plus raw SQL (rename.go:189); fs (rename, symlinks under `~/.claude/projects`); tmux |
| `prune [--yes] [--older-than]` | prune.go:35 | Lists dormant tasks and tasks whose worktree is gone, with unsaved work and disk use. `--yes` asks for each one and re-runs `wisp archive` or `wisp remove` | task, dormant | SQL via task; tmux list-sessions; git; `du`; exec of wisp itself; tabwriter |
| `setup [<task>[/<repo>]]` | setup.go:31 → `rerunOne` :82 | Reruns setup: in its setup window if the session runs, otherwise inline | setup run, number | SQL via setup; tmux; exec of the setup commands |
| `list [--all] [--json]` | list.go:45 | One row per task. Calls `pick.Load` for conversation titles, `pick.Branch`, `pick.LastCommit` and `task.Dormant` | task, worktree, outcome line, conversation title, dormant | SQL via task and pick; tmux; git log; fs (.git read); tabwriter or JSON |
| `info [<task>[/<repo>]]` | info.go:21 | Paths, branches, windows, agents, setup state and port block | task, worktree, number, port block, pane, setup run | SQL via task, status, setup; tmux list-windows; fs |
| `about [<task>] "<outcome>" \| --clear` | about.go:17 | Sets the outcome line and records `about_set` | outcome line, event, actor | SQL via task, event; tmux (actor) |
| `title "<name>"` | title.go:18 | Agents only: stores a pending conversation title for the next UserPromptSubmit | conversation title | SQL via status; env (CLAUDECODE, TMUX_PANE) |
| `pick` | pick.go:33 | The picker. See section 4 | all | see section 4 |
| `jump` | status.go:536 | Switches to `Queue[0]`, the agent waiting longest | status | SQL via status; tmux |
| `explain <task \| %N>` | status.go:557 | Prints a pane's last 15 status events | status event | SQL via status; tmux |
| `install-hooks [--remove]` | hooks.go:34 | Rewrites `~/.claude/settings.json` (or the one under `$CLAUDE_CONFIG_DIR`) with 11 `wisp hook claude` hooks, keeping key order and writing a `.wisp-bak` backup and an atomic rename. Installs or removes `skills/wisp/SKILL.md` | none | fs only |
| `tmux-init` | status.go:611 | Sets about 15 tmux options, hooks and keys, the status-right line and the picker binding. Starts purge | none | tmux; config; spawns `_purge` |
| `import [--dry-run]` | import.go:15 | Imports the old JSON records and adopts old-root worktrees | worktree | raw `store.Open`; fs; git (repoOf) |
| `migrate [--yes] [--name o=n]` | migrate.go:63 | Plans and moves the old layout into tasks_dir, crash-safe through `tasks.migrate_*`. The task it runs from moves last, via `_migrate` | task, worktree, snapshot, migrate progress, event | flock; tmux (26 call sites); git worktree repair; lsof; ps; fs renames; SQL via task, event |
| `db restore [backup]` | db.go:11 | Puts a backup back. It avoids `openStore` on purpose | backup | SQLite online restore; fs |
| `completion <zsh\|bash>` | complete.go:99 | Prints `complete -C <exe> wisp ws` | none | none |

### Commands you don't type (hooks, tmux hooks, detached work)

| Command | Called by | What it does | I/O |
|---|---|---|---|
| `hook claude <event>` | Claude Code hooks (11 events, command/hooks.go:15-27) | `RunHook` (status.go:205): reads the stdin JSON, needs `$TMUX_PANE`, runs `ps -A` to skip `claude -p`, maps the event with `claude.Map`, then `report()`: `status.Set`, `task.Touch`, the window icon, `_notify`. It never fails the hook | stdin JSON; ps; tmux PaneInfo 3-4 times per call; SQL; spawns `_notify` |
| · SessionStart | | `recordClaude` saves the resume command; idle unless the source is compact; reads the transcript; `NewConversation` | ps lstart; transcript |
| · UserPromptSubmit | | Sets working; `applyTitle` writes hook JSON (`sessionTitle` or `additionalContext`) to stdout | stdout JSON |
| · PreToolUse (AskUserQuestion), PermissionRequest, Notification | | needs_you with question or approval; elicitation responses set working (claude.go:78-86) | |
| · PostToolUse, PostToolUseFailure | | Sets working, except on an interrupt | |
| · Stop / StopFailure | | done (idle if you're looking) and saves recap and last prompt from the transcript / needs_you with `failed: <err>` | transcript |
| · SessionEnd | | Status none | |
| · CwdChanged | | `SetResumeCwd` only | |
| `_hook PreToolUse\|PostToolUse` | each task folder's `.claude/settings.json` (matcher `*`, timeout 1800 s, taskhook/settings.go:28-76) | The router (hook_router.go:52): finds the task from the cwd, calls `taskhook.Route` to pick the target repos, run their hooks and apply their permission rules. Writes `{"hookSpecificOutput":{…}}` and exits 0 or 2. Logs to `hook.log` and records `hook_blocked` and `router_error` events | stdin/stdout JSON; `sh -c` repo hooks in their own process group; store opened twice; tmux (actor) |
| `pane status <s> [--reason --agent --pane]` | other agents | `report` with source hook | as above |
| `pane register` / `pane seen` | tmux hooks after-new-window and after-split-window / pane-focus-in, client-session-changed, session-window-changed (status.go:619-623) | Registers a pane / marks it seen; done becomes idle | tmux; SQL |
| `pane set-resume [--pid --cwd] -- cmd \| --clear` | other agents | `SetResume` or `DeclineResume` | ps; SQL |
| `status-line` | tmux status-right `#(wisp status-line)`, every 5 s | `check` (status.go:379): list-panes, `claude agents --json` (3 s timeout), `ps -A`; detaches gone panes, applies `claude.Correct` after a 3 s settle, learns unknown Claudes, prunes events. Then `keepRestore` (snapshots and exited owners), then prints the queue | tmux list-panes ×2; ps up to ×3; claude CLI; SQL; transcripts |
| `snapshot` | 7 tmux hooks (status.go:628-630) | `captureSnapshots`: ps, tmux list-panes with a 12-field format, `session.Save`, `MarkGone` | ps; tmux; SQL |
| `_notify <pane> <since>` | spawned by `report` | Sleeps 2 s, checks again, then posts through `notify.FromEnv()` | SQL; tmux; notifier exec |
| `_watch-agent` | spawned by restore (restore.go:551) | Polls `#{pane_current_command}`; on a failed resume, marks it failed and types a fresh agent command | tmux; SQL |
| `_cleanup` | spawned by remove | Runs `cleanup()` with `onFatal` set to a tmux `display-message -d 0` (remove.go:232); logs to cleanup.log | as remove |
| `_purge` | `startPurge` (purge.go:68), under setsid, and `taskpolicy -b` when present | `worktree.Purge` for each trash folder; logs to purge.log | fs; config |
| `_migrate` | `spawnMigrate` | Moves the task migrate was run from | as migrate |
| `pick --serve` | the `_wisp` tmux session | The always-open picker | see section 4 |

## 3. I/O boundaries

### I/O matrix (call sites in non-test source)

| I/O kind | Packages that touch it directly (count) | What sits in between |
|---|---|---|
| **SQLite** (`Exec`, `Query`, `QueryRow`) | task 38, status 29, store 13, setup 10, session 4, command 3 (actor.go:41, rename.go:189, target.go:185), event 2, pick 1 (data.go:212). Total 100 | Nothing. Each caller gets `*store.Store` and uses `st.DB`. `event.Execer` (event.go:59) is the one interface, there so an event can join a transaction. Stores are opened by `openStore` (22 command files), `quietStore`, and raw `store.Open` (import.go:28, hook_router.go:140 and :222, command/store.go:20) |
| **tmux** | command 136 call sites into `tmux/` (migrate 26, restore 24, status 20, pick.go 19, task 15, remove 9, resume 6, archive 4, setup 4, info 3, rename 2, list/prune/target/actor 1 each); pick 1 (data.go:228); `tmux/` itself has 1 exec site (tmux.go:19) and 1 `syscall.Exec` attach (:189); notify builds a tmux argv for the click action (notify.go:78-83) | `tmux/` is a function wrapper, with no interface. About 50 of the 137 calls use the raw `tmux.Run` (22) or `tmux.Output` (28), so the argv and output parsing live in command/ (for example the 12-field list-panes parse at restore.go:77-126). The only stand-ins are `wsPaneOf` (actor.go:50) and the picker's `Actions` interface |
| **git** | worktree 7 exec sites (worktree.go:59, :124, :156; branch.go:20, :64, :90, :124); command 13 inline (remove.go:178, :183, :195, :456; rename.go:114, :118, :135, :152, :184; store.go:64; pick.go:341; migrate.go:761, :813); config 1 (repo.go:13); pick 1 (data.go:137 `git log`) plus `pick.Branch`, which reads `.git` and HEAD without git (data.go:287) | Nothing. The `git rev-parse --git-common-dir` lookup appears three times (remove.go:456, pick.go:341, config/repo.go:13). Gitdir-file parsing appears twice (pick/data.go:289, command/migrate.go:585) |
| **Filesystem writes** (os.MkdirAll, Rename, Remove, RemoveAll, WriteFile, Symlink, OpenFile, Chmod…) | command 37, store 25, setup 7, worktree 7, config 2, notify 1, task 1 | Nothing |
| **Filesystem reads** (Stat, ReadFile, ReadDir, Getwd, UserHomeDir, EvalSymlinks…) | command 40, worktree 16, store 7, task 7, config 6, taskhook 6, claude 3, notify 2, pick 2, setup 1 | `restore.PlanPane` takes an `exists` func; `task.Import` and `task.Adopt` take `isWorktree` and `repoOf` funcs |
| Task folder | command/task.go:311 (create), :321, remove.go:506 (remove), rename.go:106 and migrate.go:805/:893 (move), `.claude/settings.json` (task.go:485-519), BRIEF.md (:337) | none |
| State folder | store (db, `-wal`, backups, move), setup (logs, `setup-<id>.lock`), command (`logs/{cleanup,purge,migrate,hook}.log` via `stateLog` purge.go:53; migrate.lock) | Path functions: `store.DefaultPath`, `setup.LogDir`. `configPath()` hard-codes the config path again (migrate.go:274) |
| Config | config.Load / LoadFromPath (config.go:64, :110); `config.MoveDir` (:159); `loadConfig` in command | none |
| Legacy JSON | task/import.go (reads, flock, renames to `.bak`) | none |
| **Claude Code: transcripts** | claude (ReadTranscript, FindTranscript, claude.go:137, :364); command/status.go (finds `projects` under `$CLAUDE_CONFIG_DIR` or `~/.claude`, :499-505); command/rename.go:210-242 (symlinks under `~/.claude/projects`); command/restore.go:346 (stat) | Path rules live in two resolvers (status.go:500, hooks.go:104). The cwd-mangling regexp is written twice (claude.go:359, command/rename.go:227) |
| **Claude Code: settings.json and skill** | command/hooks.go (user settings, `skills/wisp/SKILL.md` from `skill.Text`); command/task.go (task settings, built by `taskhook.TaskSettings`); taskhook route.go:602 (reads each worktree's settings) | `hookSettings` func var (hook_router.go:43) |
| **Claude Code: hook stdin/stdout** | command/status.go `RunHook` (stdin → `claude.Input`); command/title.go (stdout JSON); command/hook_router.go (stdin → taskhook → stdout JSON and exit code) | `hookRouter(args, stdin, stdout, stderr)` takes its streams as parameters; `RunHook` reads `os.Stdin` |
| **Claude Code: CLI** | command/status.go:510 `claude agents --json` | none (tests put a fake `claude` on PATH) |
| **Notifier** | notify/ (`FromEnv`, notify.go:39-50: off, `log:<path>`, macOS); the macOS backend tries `Wisp.app/…/wisp-notifier`, then `terminal-notifier`, then `osascript` (:77-96); `notifier/main.swift` posts the note and runs the tmux `switch-client` argv on click (main.swift:96-114) | `notify.Notifier` interface (notify.go:32), but chosen from the environment at the call site (command/status.go:325), not injected |
| **Lifecycle hooks and setup commands** (`exec`, usually `mise exec --`) | hook/hook.go:52 (`<exec> sh -c`); setup via `hook.Command` (setup.go:111); command `runHooks` (restore.go:788) | none |
| **Repo hooks (router)** | command/hook_router.go:249-251 (`sh -c` or exec form, own process group, killed on timeout) | `taskhook.Runner` parameter |
| **Other processes** | command: `ps` (status.go:519; restore.go:34, :63), `lsof` (remove.go:466; migrate.go:999), `du` (prune.go:137), `stty` (setup.go:204), `taskpolicy` (purge.go:60), SIGTERM (remove.go:472) | `processes()` result passed as `[]restore.Proc` into the pure restore functions |
| **wisp itself** (`exe()`, command/setup.go:284) | command: spawned (`_purge`, `_cleanup`, `_migrate`, `_notify`, `_watch-agent`), run and waited for (pick.go:244, :345, :372 `runWs`, used by the picker and prune), typed into panes (`setup --wait`, `setup --run`), written into task settings and the completion script | none |
| **Environment** | tmux 7 reads (WISP_TMUX_SOCKET on every call, TMUX, TMUX_PANE); notify 4 (WISP_NOTIFIER, WISP_NOTIFIER_APP, WISP_TMUX_SOCKET, `__CFBundleIdentifier`); command 15 (TMUX_PANE ×3, CLAUDECODE, CLAUDE_CONFIG_DIR, COMP_LINE, COMP_POINT…); store (XDG_STATE_HOME); task (WISP_STATE_DIR); worktree (branch.go, sets GIT_TERMINAL_PROMPT); hook (filters WISP_*); main (COMP_LINE) | none. Children get `WISP_*` through `hook.Env.Vars()` and `passThroughEnv` (command/setup.go:273-281) |
| **Clock** | `time.Now()` or `store.Now()` in 21 files across claude, command (10 files), event, notify, pick, session, setup, status, store, task, worktree | Injected only in `resumeFailed` (restore.go:601), `worktree.Trash(now)`, `store.Backup(now)`, `task.Dormant(now)`, `check(now)` (but `report` inside it calls `time.Now()`) and the picker's `Options.Now` (but `pick.Load` calls `time.Now()` at data.go:277) |
| **Locks** | flock in task/import.go:63, setup (per-worktree lock), worktree/trash.go:116, store/move.go:38, command/migrate.go:264 | none |

### Package by I/O kind

| Package | SQL | tmux | git | fs | exec other | env | clock |
|---|---|---|---|---|---|---|---|
| command | 3 (+ every call into task/status/setup/session/event) | 136 | 13 | 77 | ps, lsof, du, stty, claude, wisp, sh | 15 | 10 files |
| task | 38 | – | – | 8 | – | 1 | 1 |
| status | 29 | – | – | – | – | – | 1 |
| store | 13 | – | – | 32 | – | 1 | 2 |
| setup | 10 | – | – | 8 | setup commands via hook | – | 3 |
| session | 4 | – | – | – | – | – | 1 |
| event | 2 | – | – | – | – | – | 1 |
| pick | 1 | 1 | 1 (+ .git reads) | 2 | – | – | 2 |
| worktree | – | – | 7 | 23 | – | 2 | 2 |
| tmux | – | (is it) | – | – | – | 7 | – |
| notify | – | argv only | – | 3 | notifier app, terminal-notifier, osascript | 4 | 1 |
| config | – | – | 1 | 8 | – | – | – |
| claude | – | – | – | 3 | – | – | 1 |
| taskhook | – | – | – | 6 | – | – | – |
| hook | – | – | – | – | `sh -c` | 1 | – |
| restore, skill, log | – | – | – | – | – | – | – |

## 4. UI surfaces (the driving side)

### CLI output

Commands print plain text with `fmt.Print*` straight to `os.Stdout`, and errors through `fatal()` to stderr with the `wisp:` prefix (command/helpers.go:9-16). Tables use `text/tabwriter` (list.go:128, prune.go:147). `info` uses `%-10s` rows. Only `list` has `--json` (list.go:161, indented). No command returns data to a caller: each `Run*` function takes `[]string` and prints. `add` prints paths for an agent (`tellAgent`, task.go:470), otherwise it attaches with `syscall.Exec` of `tmux attach` (tmux.go:189).

How commands get their data: they call package functions (`task.List`, `status.SessionPanes`, `setup.StateOf`) and tmux in-process. `list` reuses the picker's loader, `pick.Load` (list.go:65), for conversation titles. `list`, `info`, `remove`, `rename` and `prune` use `pick.Branch` or `pick.LastCommit`, so command/ depends on the UI package for git helpers.

### The picker (pick/, command/pick.go)

- **Model and view.** `pick.Model` (model.go) and `view.go` are a bubbletea program.
  - The model is pure. It gets everything through `Options` (model.go:51-64): Load, SetupState, Actions, From, Restart and Now.
  - Actions run as background `tea.Cmd`s, and `inFlight` counts them (model.go:552).
- **Data.** `pick.Load(st)` (data.go:202-284) is not pure. It runs:
  - `task.List` and `task.Abouts`;
  - its own `SELECT id, tmux_name FROM tasks` (:212);
  - one tmux `list-windows -a` (:228), which decides Live and the window names;
  - `worktree.IsWorktree` for each repo;
  - `pick.Branch`, which reads files;
  - `status.Agents`;
  - `git log -1` for items with no session, cached for 5 minutes in a package global (:119-146);
  - `task.Dormant`.

  Setup badges come from `pickActions.setupState`, cached 3 s, which calls `setup.StateOf` plus a tmux `WindowExists` and `setup.Stale`.
- **Refresh.** A 1-second tick reloads everything (model.go:134). When no action is in flight, the picker restarts itself with `syscall.Exec(self)` (command/pick.go:69-75) if any of these holds:
  - `st.NewerSchema()` is true;
  - the binary's modification time changed;
  - the database was replaced.
- **Actions** (`pick.Actions`, model.go:20; implemented by `pickActions`, command/pick.go:100):

| Key | Path |
|---|---|
| enter on a running task / on an agent | `Switch`: in-process tmux select-window, select-pane, switch-client (pick.go:184-263) |
| enter on a stopped task | `Start`: shells out `wisp resume --no-attach <key>` (pick.go:244) |
| s | `Rerun`: works out which repos need setup in-process, then shells out `wisp setup <task>/<repo>` (pick.go:302-318) |
| c | `Create`: in-process `git rev-parse --git-common-dir`, then shells out `wisp add --no-attach <name>` from the repo's main checkout, then `Switch` (pick.go:339-351) |
| a | `Archive`: shells out `wisp archive <key>` (pick.go:295) |
| x | `Unsaved`: in-process `gitUnsaved` and `onBranch` from command/remove.go. Then `Remove` shells out `wisp remove --allow-unpushed <key>` (pick.go:283-293, :353-369) |
| esc, q | `Leave`: in-process tmux (pick.go:268-279) |
| →, n, /, ., ? | model only |

- **Session and clients.**
  - The picker lives in tmux session `_wisp`, running `wisp pick --serve`. `pickBinding` (pick.go:395-411) binds prefix + s.
  - It records the global options `@ws_pick_client`, `@ws_pick_prev` and `@ws_pick_last`, which `pickOpener` reads back (pick.go:134).
  - There is one opener for all clients.
  - `wisp jump` reuses `switchFrom` when it runs on the picker (pick.go:437-450).

### Hook handlers

- **`wisp hook claude <event>`**: stdin JSON in. Mostly nothing out, except UserPromptSubmit, which writes hook JSON through `applyTitle`. It always exits 0.
- **`wisp _hook PreToolUse|PostToolUse`**: stdin JSON in. Out goes `hookSpecificOutput`, with permissionDecision, permissionDecisionReason and additionalContext, on stdout; block messages on stderr; exit 0 or 2 (taskhook/route.go:351-373). It writes the answer before it logs or records events (hook_router.go:80-82). A router failure lets the call through.
- Both find their task differently:
  - `RunHook` uses `$TMUX_PANE` → `@ws_pane` → panes row.
  - The router uses the cwd → `currentTask` → `task.Members`.

### Tmux surfaces

- The window icon is the `@ws_icon` window option (command/status.go:179-186).
- The status-right queue is printed by `wisp status-line`.
- Messages use `display-message`.

All are set by `tmux-init`.

### Notifications

`report` spawns `wisp _notify`, which waits 2 s and checks again. It then calls `notify.FromEnv().Notify(note)`. The Swift app shows the note, one per pane (grouped `wisp-%N`). A click runs `tmux [-L sock] switch-client -t %N` and activates the terminal. The package doc at notify.go:1-3 is stale: it says terminal-notifier comes first, but the Wisp app does.

## 5. Package graph

From `go list -f '{{.ImportPath}}: {{join .Imports " "}}' ./...`, internal imports only. It is acyclic, as Go requires. Depth is the longest path to a leaf.

```
depth 5   main ─────────────► command, log

depth 4   command ──► claude config event hook log notify pick restore session
                      setup skill status store task taskhook tmux worktree   (all 18)

depth 3   setup ────► hook, store, task
          pick ─────► status, store, task, tmux, worktree

depth 2   task ─────► event, restore, store
          claude ───► status                       (types only, but pulls in store)

depth 1   event ────► store
          session ──► restore, store
          status ───► store

depth 0   store  tmux  worktree  config  hook  notify  restore  taskhook  log  skill
```

Test-only: `scripts/setup` has only a test file. `command` tests also import everything above. `session` and `status` tests import `task`.

### What each package is

| Package | Lines | Kind | Notes |
|---|---|---|---|
| restore | 383 | domain, pure | "Nothing here touches tmux or the database" (restore.go:3). Snapshot types, resume flag rules, `PlanPane`, `Dedupe`, `Order` |
| taskhook | 2,713 | domain, almost pure | Route and permission policy, plus a shell parser (permissions.go:1231-1960). Reads settings files and `os.UserHomeDir`; takes a `Runner` |
| claude | 379 | domain plus file reads | `Map` and `Correct` are pure. Reads transcripts. Imports status for its types |
| hook | 101 | env rules plus exec | `Env.Vars` is pure; `Run` executes |
| config | 316 | configuration plus fs and git | `DetectRepoName` runs git (repo.go:13) |
| store | 858 | I/O | connection, migrations, backup, the ws→wisp state move |
| tmux | 403 | I/O | thin exec wrapper with no interface |
| worktree | 509 | I/O plus safety rules | git and fs; the "never trash a main checkout" rule lives here |
| notify | 157 | I/O | `Notifier` interface plus backends |
| log, skill | 34 | infra | global slog logger; embedded SKILL.md |
| event | 131 | **mixed** | validation plus INSERT/SELECT |
| session | 137 | **mixed** | "write on change / mark gone" rules plus SQL |
| status | 722 | **mixed** | status rules (`Set`'s change-only and seen rules, `Seen`, `Queue`, `WindowIcon`, `rank`, `Glyph`) in the same functions as SQL on panes and status_events |
| task | 873 | **mixed** | name and dormant rules, uniqueness, move and rename path rewriting, as SQL in the same functions (`CreateInTask`, `Migrate`, `Rename`, `RenameConflicts`, `Import`) |
| setup | 405 | **mixed** | number allocation, state machine and staleness, mixed with SQL, flock, exec, log files and hashing (`Begin`, `Execute`, `StateOf`, `Stale`) |
| pick | 1,536 | **mixed UI** | pure bubbletea model, but `data.go` runs SQL, tmux and git, and `Branch` and `LastCommit` serve command/ as library helpers |
| command | 7,391 | **everything** | CLI parsing, use-case orchestration, domain rules, tmux argv and parsing, git, ps, lsof, SQL, fs, output, process exit |

### Where layers mix

- **`status.Set`** (status/status.go:175-226): the transition rules (change-only, `seen`, compare-and-set) and the event insert are one SQL transaction. `GetTitles` parses the outcome line's goal in SQL (:503). `LastUsed` puts "activity is hook or focus" in a WHERE clause (:402).
- **`setup.Begin`** (setup/setup.go:54): the task number, a task concept, is allocated by raw SQL on `tasks` inside the setup package.
- **`task.Migrate` and `task.Rename`** (task/migrate.go:50, task/rename.go:64): path rewriting, snapshot JSON rewriting and SQL on `tasks`, `worktrees` and `panes`, one function each. Both write `panes`, which status/ otherwise owns.
- **`command/status.go`**:
  - `report` (:156-177) holds "done while looking is idle" and the notify rule, next to tmux, SQL, `task.Touch` and a spawn.
  - `check` (:379-496) holds the correction policy next to tmux, ps, the claude CLI and SQL.
- **`command/remove.go`**: the removal safety rules (`refuseRemove` :154, `agentMayRemove` :119, `insideRoots` :417, `holdsOtherWork` :518) sit beside inline git and lsof.
- **`command/restore.go`**: restore orchestration (`restorable` :639, `rebuild` :389, `buildSession` :746, `resumeFailed` :587-634) sits beside tmux argv building and the 12-field list-panes parse.
- **`command/migrate.go`** (1,224 lines): planning (`migratePlanNamed` :289, `migrateSkip` :506, `agentSkip` :490) sits beside execution with tmux, git, lsof and fs.
- **`pick`**: command/ imports pick for `Branch`, `LastCommit` and `Load`. pick's own actions live in command/pick.go and call command/remove.go's `gitUnsaved`. The UI package is a dependency of the use cases, and the use cases implement the UI's interface.

## 6. Tests

| Package | Tests | How |
|---|---|---|
| command | 200 | 117 use the sandbox, which builds the binary once (`builtWisp`, sandbox_test.go:38) and runs it with a fake HOME, its own `XDG_STATE_HOME`, a private tmux server (`WISP_TMUX_SOCKET=wisp-sb-<pid>-<n>`, a `keep` session) and `WISP_NOTIFIER=off` (`newSandbox`, :71-120). About 83 run in-process with a real store. The sandbox skips under `-short` or without tmux (:73-78) |
| taskhook | 50 | pure JSON in and out (`input`, route_test.go:180); permission probes against real temp files (`probeRepo`, permissions_test.go:436) |
| pick | 45 | pure: `fakeActions` (model_test.go:16), `newModel` (:70), rendered-string checks; no store, no tmux |
| task | 36 | real SQLite (`testStore`, task_test.go:12); legacy JSON fixtures |
| worktree | 31 | real git repos and bare remotes in TempDir (remote_test.go:13, :26); overrides `retryDelay` and `finishing` |
| store | 28 | real SQLite files; concurrent writers in backup_test (:150) |
| config | 21 | temp files, HOME through `t.Setenv`, real `git init` |
| status | 19 | real SQLite (`newFixture`, status_test.go:17) |
| scripts | 18 | runs the bundled setup scripts against stub psql and pnpm |
| claude | 16 | pure, plus fake transcripts |
| setup | 12 | real SQLite plus real `sh` commands (`newFixture`, setup_test.go:23) |
| tmux | 12 | a real tmux server per test (`privateServer`, tmux_test.go:42-47). It doesn't skip when tmux is missing |
| restore | 11 | pure |
| hook | 10 | real `sh` |
| notify | 6 | argv builders; `off` and `log:` backends; fake `WISP_NOTIFIER_APP` |
| session | 5 | real SQLite |
| event | 4 | real SQLite |
| main | 3 | usage text against the dispatch; `-v`; a scan for "workspace" |
| log, skill | 3 | pure |

Command sandbox helpers:

- Running wisp and tmux: `s.wisp`, `s.run`, `s.try`, `s.tmux`, `wispWith` (actor_test.go:93).
- Fixtures: `s.repo` (a bare origin plus a clone, sandbox_test.go:180), `s.attach` (a real client via `script`, :191), `s.sql` (opens the sandbox database, :269).
- Polling and inspection: `waitFor` (15 s poll, :230), `hasRecord`, `hasSession`.
- Acting as an agent: `asAgent` (agent_e2e_test.go:18), which sets `CLAUDECODE=1` and `TMUX_PANE`.
- Calling hooks: `claudeHook` (title_test.go:28) and `hook` (hook_router_e2e_test.go:74).
- Fake Claude: `noClaude` and `fakeClaude` put stub `claude` binaries on PATH (status_test.go:243; migrate_e2e_test.go:211).
- Derived sandboxes: `taskSandbox`, `migrateSandbox`, `pickerSandbox` and others.

Seams used by tests:

- `wsPaneOf` (actor_test.go:38).
- `lookupHookTask`, `hookSettings` and `hookRecord` (hook_router_test).
- `retryDelay` and `finishing` (trash_test).
- Function parameters: `pruneCandidates`, `resumeFailed`, `setup.StateOf(windowOpen)` and `task.Import`/`Adopt`.

`onFatal` and `handStartedClaudes` are function variables that no test overrides. There is no fake store, tmux, git or clock anywhere. The time cost is the binary build plus a tmux server per sandbox test.

## 7. Pain points visible in the code

### The same table, several writers and readers

- **`tasks`**:
  - Go views: `task.Task`, `session.Row`, `task.Worktree`'s subqueries and `task.MigrateState`.
  - Raw readers: lookup.go:24 and :38, session.go:86, setup.go:75, pick/data.go:212, command/actor.go:41, and status.go:221, :330 and :499.
  - Writers:
    - `snapshot`: session.go:47, task/migrate.go:91, task/rename.go:109.
    - `stopped`: session.go:38, :47 and :66, plus task inserts.
    - `number`: setup.go:69.
    - `about`: lookup.go:51.
- **`panes`**: owned by status/ (26 table references). Also written by task/migrate.go:101 and task/rename.go:129 (resume_cwd). Also read raw by command/rename.go:189 (transcripts) and command/actor.go:41.
  - Within status/, `query` (:282), `Agents` (:551), `GetAgent` (:533), `resumes` (:701), `Set` (:183) and `GetTitles` (:499) each select their own column list with their own COALESCE rules.
  - A pane's task name is found three ways: a subselect (status.go:221), a join (:330) and raw SQL in actor.go:41.
- **`setup_runs`**: owned by setup/. Also deleted by `task.Delete` (task.go:242), which only works if `setup.RemoveLogs` runs first. Also updated by `store.MoveState` on a raw handle (move.go:139).
- **`worktrees`**: the INSERT is copied verbatim at task.go:93 and :138. The "exists" COUNT appears at task.go:81 and :117 with one predicate, rename.go:35 with another and command/target.go:185 with a third (by `repo_name`). "Is this a repo name" is answered both by that COUNT and by a `task.List` scan (command/task.go:524).
- **Migrate and rename** are two copies of the same select-rewrite-update over tasks, worktrees and panes (task/migrate.go:57-104, task/rename.go:71-132).

### The same fact read differently

- **Archived** is read five ways:
  - every member archived (list.go:97, info.go:117);
  - `members[0]` (resume.go:50);
  - `old[0]` from a scan (task.go:369);
  - last row wins in a map (restore.go:646);
  - the per-worktree column.
- **Dormant**: `list` passes a zero `lastCommit` (list.go:111). `pick` and `prune` pass the real one (pick/data.go:114, prune.go:104-111). So `list` and the picker can disagree about ☾.
- **Number**: `t.Task.Number` (info.go:47) against `w.Number`, copied through a subquery (setup.go:262, remove.go:329).
- **Missing**: the column is set only at import. `info` checks the column and the disk; `list` checks only the disk.
- **Transcript path**: raw SQL (rename.go:189) against `status.GetAgent` (restore.go:342).
- **Task name in events**: `SessionName()` (archive.go:38), `TaskName` (resume.go:77, remove.go:390) and the raw argument (task.go:327).

### Fatal exits

- **Counts.** 134 `fatal()` call sites, all in `command/`:
  - task.go 32, remove 15, status 12, rename 10, migrate 8, hooks 7, restore 6, resume 6, and fewer elsewhere.
  - 35 `os.Exit` calls: 33 in command/, 2 in main.go.
- **Deepest ones.**
  - `isRepoName` (target.go:186) exits from a yes/no question. Migrate planning reaches it through `migrateSkip` (migrate.go:528).
  - `beginSetup` (setup.go:239) exits from inside `buildSession`, which otherwise returns errors. A `setup.Begin` failure kills `resume --all` partway.
  - `loadConfig` and `openStore` exit and are called from helpers: `currentTaskName` (add.go:21), `adoptWorktrees` (import.go:71), and `cleanup` once per name (remove.go:249).
  - `mustTarget`, `mustChange` and `mustWorktree` exit (target.go:258-297). So do `refuseAgent` (actor.go:19) and `claudeSettingsPath` (hooks.go:114-120).
- **No return path.** The only way to see a fatal from outside is the global `onFatal` (helpers.go:20). It is reassigned in a loop in `RunCleanup` (remove.go:232) and set in `RunMigrateTask` (migrate.go:1112).
- **panic.** `store.NewID` panics if the random source fails (store.go:157).

### Globals and function variables

- `onFatal`, `wsPaneOf` (actor.go:50), `handStartedClaudes` (migrate.go:964).
- `lookupHookTask`, `hookSettings` and `hookRecord` (hook_router.go:41-45).
- `worktree.retryDelay` and `finishing` (trash.go:210, :214).
- `pick.commitCache` (data.go:119).
- `log.logger` (log.go:8), `skill.Text`.
- The rest are constant maps and regexps.

### Environment reads scattered

- `TMUX_PANE` is read in three command files and in tmux.
- `CLAUDE_CONFIG_DIR` has two resolvers (status.go:500, hooks.go:104).
- `WISP_TMUX_SOCKET` is read by tmux and by notify.
- `CLAUDECODE` is read in actor.go and stripped in tmux.go:28.
- `WISP_STATE_DIR` is read only in task/import.go:20.
- `COMP_LINE` is read in main.go and complete.go.

### Repeated work and repeated code

- **One Claude hook call** runs `ps -A`, three to four tmux `PaneInfo` lookups (two execs each) and opens the database.
- **One status-line run** can call `ps -A` three times and `list-panes` twice.
- **The router** opens the store twice when it records a block.
- **`add`** opens two stores (add.go:21, task.go:186).
- **Duplicated code:**
  - git common-dir lookup ×3;
  - gitdir parsing ×2;
  - port block ×2;
  - Claude folder-name regexp ×2;
  - wait_for_setup wrapper ×2 (task.go:55, restore.go:500);
  - switch-clients-back loop ×2 (migrate.go:881, :1105);
  - four "exists" helpers (restore.go:381, migrate.go:559, store.go:56, `worktree.Exists`).

### Docs that disagree with the code

- Status event retention: README:257 and schema.go:62 say 7 days. The code keeps 90 (status.go:47).
- `restore_state` can be `declined`; the schema comment (schema.go:58) omits it.
- Status event sources include `focus` and `setup`; the schema comment (schema.go:69) lists only hook and check.
- notify.go:1-3 names the wrong first backend.
- claude.go:3 says the package touches no database, but it imports status, which imports store.

### Other surprises

- **Shelling out to itself.** The picker and `prune --yes` run the `wisp` binary for archive, remove, start, setup and add instead of calling the use case. A picker action therefore opens a second database connection and repeats `openStore`'s import, adopt and backup checks.
- **Every typed command does more than its job.** `openStore()` runs the one-time legacy import, the adopt and the daily backup before the command's own work (command/store.go:19-53). `MoveFromWs` runs before dispatch on every invocation, hooks included (main.go:48).
- **The pane's identity lives in tmux.** It is the `@ws_pane` pane option, not a database key the pane can be found by. Finding the row for `%N` needs a tmux call first, and `ByTmuxPane` trusts the first match.
