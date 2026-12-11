# How the state database is designed

Type: grilling
Status: resolved
Blocked by: 07, 08, 12

## Question

What's the design of `ws.db`?

- **Schema:** workspaces, panes and their stable ids, resume records, status, snapshots, numbers and setup runs.
- **Identity**, from [Names, tasks and task folders](17-names-and-tasks.md): a stable id per workspace, unique repo plus name, a task by shared name, each workspace's own path (task folder or standalone layout), and the tmux tag that links a session to its id. Does a task need a row of its own, for its session and folder?
- **Status**, from [How session status works](07-session-status.md): does pane status live only in tmux options, or in `ws.db` too, so the list and notifications can read it without tmux? How do around 22 Claudes firing hooks every few seconds write to it?
- **Setup runs**, from [How setup works](08-setup.md): each run's result, duration and log path, plus the lockfile hashes behind the *stale* flag.
- **Numbers**, from [How ports and databases are kept apart](09-ports-and-databases.md): unique across repos and shared within a task, with the main checkout as 0. A workspace gets one at its first setup and keeps it until `ws remove`. How is the lowest free number found and reserved safely when two `ws add` runs overlap?
- **Cleanup**, from [When a workspace is stale](10-workspace-cleanup.md):
  - each workspace's last activity: the latest status change, focus or commit
  - an *archived* state
  - a number that stays empty until the first setup
  - adopted records: unrecorded worktrees imported as archived
  - records flagged because their worktree is missing
- **The list**, from [How the workspace list looks and behaves](11-workspace-list.md): each pane's Claude title (`ai-title`) and the reason it needs you, stored by the status command from the hook's `transcript_path`, and the last window used per session.
- **Restore**, from [How restore after a restart works](12-restore-after-restart.md):
  - a snapshot per session: windows in order with name, layout string and the active window and pane; panes with `@ws_pane` id, directory, full command line and resume command
  - a *stopped* mark for sessions that ended while tmux was running, so `ws resume --all` skips them
  - each resume record's owner pid and its start time, and a tried or failed marker per restore
  - writes from the 5-second status check (only when something changed), from tmux hooks, and from `ws pane set-resume`
- **Go driver:** pure Go (modernc.org/sqlite) or cgo (mattn/go-sqlite3).
- **Concurrent writes:** around 22 Claudes firing status hooks.
- **Migrations:** the import of the 30 JSON records and the `workspaces.bak/` backup.
- **Upkeep:** handling a damaged database, compaction, and file permissions.

Inputs: [T3 Code state storage](../../../research/2026-12-05-t3-code-state-storage.md).

## Answer

**`ws.db` is the one source of truth, status included. Every `ws` process opens it directly, with no server, using T3 Code's SQLite settings and migration checks. A session row stands for a lone workspace or a task; panes hold status, agent facts and the resume record together.**

**Where it lives:**

```
~/.local/state/ws/          the state folder, 0700
├── ws.db                   the database, 0600 (with ws.db-wal and ws.db-shm beside it)
├── backups/                daily VACUUM INTO copies, last 7
└── logs/                   setup output
```

- `ws.db` holds every fact. tmux options (window icons, `@ws_pane`, the session's id tag) are a copy `ws` writes for display and lookup, so the list, notifications and `ws info` read status without tmux, and tmux dying loses nothing.
- `config.toml` stays in `~/.config/ws/`. Logs and caches stay out of the database, as T3 Code keeps settings and logs out of its SQLite.
- The folder is `0700` and the file `0600`: resume commands are saved command lines, and the backups and logs sit in the same folder.

**Tables:**

```
sessions  ── one per lone workspace or task
  id · tmux name · folder (task folder or worktree) · number (unique, nullable)
  stopped · last window · snapshot (JSON) · snapshot_at
     │1
     ├──< workspaces   id · repo · name (unique repo+name) · path · archived · adopted
     │                 missing · created_at · last_activity_at
     │                    └──< setup_runs  started · finished · exit · log path · lockfile hashes
     └──< panes        id (= @ws_pane) · live tmux id · window · agent kind
                       status · reason · status_since · seen
                       title · recap · last prompt · last reply · agent session id · transcript path
                       resume command · resume cwd · owner pid + start · restore tried/failed
                          └──< status_events  at · from · to · reason · source (hook / check)
```

- **sessions:** both a lone workspace and a task get a row holding everything the tmux session is built from: tmux name and id tag, folder, number, the *stopped* mark from [How restore after a restart works](12-restore-after-restart.md), the last window, and the snapshot. A workspace points at its session row. So a task's workspaces share its session and number and a lone workspace has its own, as the glossary says. **A task needs no table:** it's still the workspaces that share a name, and everything it owns sits on its session row. The row outlives the tmux session, which "can die and be recreated".
- **workspaces:** stable id, repo, name (unique per repo), its own path (task folder or standalone layout), and the *archived*, *adopted* and *missing* flags from [When a workspace is stale](10-workspace-cleanup.md).
- **panes:** one row per pane, keyed by its `@ws_pane` id: status and the agent's facts and resume record together. Hooks write only when something actually changes, so most `PostToolUse` calls cost a read.
- **The snapshot** is one JSON column on the session row, written and read whole. Resume commands stay on the pane rows, and restore joins the two.
- **setup_runs:** each workspace's last 20 runs, with start, finish, exit code and log path; older runs and their logs are deleted. Lockfile hashes are stored on each successful run, and *stale* compares against the latest.
- **status_events:** every status change with its source (a hook or the 5-second check), kept 7 days, for the "explain" command and for debugging a stuck status.
- **Last activity:** the time of the last status change or focus is stored. Commit times are read from git only when dormancy is checked, and only for workspaces with no session, since only those can be dormant. No `git log` in 30 worktrees every 5 seconds.
- **Ids:** session, workspace and pane ids are short random strings, such as 8 base32 characters, seen only in tmux options and the database. Names stay the human handle ("Titles are for humans; identity is for machines", agent-deck).

**Running it:**
- **Driver:** `modernc.org/sqlite`, pure Go with no cgo. Measured on 2026-12-07 with a throwaway program: opening the database, writing one pane's status in WAL mode and exiting takes 1–5 ms, and 30 such processes started at once all succeeded.
- **No server:** every `ws` process opens the database itself, with T3 Code's settings: `journal_mode=WAL`, `busy_timeout=5000`, `synchronous=NORMAL`, `checkpoint_fullfsync=ON` (macOS fsync misses drive caches), `foreign_keys=ON`, `temp_store=MEMORY` and `journal_size_limit`. `auto_vacuum` is left out, since the file stays tiny.
- **Writes** are short `BEGIN IMMEDIATE` transactions. The lowest free number is picked and inserted in the same transaction, with a `UNIQUE` constraint behind it, so two overlapping `ws add` runs can't take one number.
- **Migrations, T3's way:** numbered Go migrations recorded in a `migrations` table with id, name and time, each in its own transaction so an interrupted run resumes after the last finished one. `ws` refuses a database whose recorded history doesn't match its own list or holds ids it doesn't know, says which build wrote it, and changes nothing. Any `ws` command migrates when it opens the database.
- **The picker follows schema changes:** the always-running picker in `_ws` checks the schema version on each reload, and replaces itself with the current `ws` binary when the database is newer. That's T3's "don't run old code on a new schema" without its ownership lock, since the picker is `ws`'s only long-running process.
- **The import:** the first run imports the 30 JSON records, then adopts the unrecorded worktrees as archived ([When a workspace is stale](10-workspace-cleanup.md)), then moves `~/.config/ws/workspaces/` to `workspaces.bak/`. It's safe to run twice, and `ws import --dry-run` previews it.
- **Backups:** on the first write each day, `VACUUM INTO` writes a clean copy to `backups/`; the last 7 are kept. T3 Code has none.
- **A damaged database** gives T3-style instructions: move `ws.db` and its `-wal` and `-shm` aside, then `ws db restore` (the newest backup by default). Nothing else is touched.
- **No compaction command:** the database stays well under a megabyte.

**Taken from T3 Code** (read at `a154aa71`, `apps/server/src/persistence/Sqlite.ts`, `Migrations.ts`, `serverOwnership.ts`): the connection settings, the migration table with names and its refusal on a mismatch, one transaction per migration, the damaged-database message, the `0700` state folder, and `VACUUM INTO`. **Left out:** its writer and reader threads, the ownership lock on `server-owner.sqlite`, the offline `doctor` compaction, clearing `sqlite_stat1`, and the event log with projections ([Build or adopt](06-build-or-adopt.md) chose plain tables).
