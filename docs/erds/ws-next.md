# [ERD] ws next: status, setup in a window, a live picker and restore

* Author: Yousef Farge
* Date: 2026-12-07
* Status: 🟡 Draft
* Related: [ws next map](../maps/ws-next/map.md) (every decision below links its ticket), the `ws` repo at `~/worktrees/ws/ws` (branch `ws`), its glossary (`GLOSSARY.md` in that repo), and the picker prototype on branch `prototype/ws-pick`

# Problem statement {#problem-statement}

## Framing

* `ws` is a small Go CLI (about 1,000 lines, last changed 2026-03-12) that ties a named **workspace** (one git worktree in one repo) to a tmux **session** with configured windows and nine lifecycle hooks. Yousef works one workspace per ticket, about 15 sessions and 20 Claudes at a time, and moves between them with tmux's `prefix + s`.
* **Nothing shows which agent needs you.** Finding a Claude waiting on an approval means visiting sessions one by one.
* **Setup blocks.** `ws add` waits 20–44 s (backend) or 13–20 s (frontend) for `pnpm install` before the session opens, runs under the caller's Node version, and never reruns a failed setup. Four workspaces were found with neither `node_modules` nor a cert.
* **Two workspaces of a repo can't run side by side.** The backend's port is hard-coded, dev scripts kill whatever holds their port, and every worktree shares the `appdb` database.
* **A restart loses everything.** Windows you added and every Claude conversation are gone; `ws resume` rebuilds only the configured windows.
* **Records have drifted.** 30 records, 83 worktrees with no record, and 3 records pointing at empty folders.

## Assumptions

* Only Yousef uses `ws`, on macOS, in tmux. tmux stays.
* Claude Code is the agent (2.1.337 checked); omp may follow. Claude Code's hooks and `claude agents --json` stay as documented.
* A workspace is a long-lived slot, not a branch: branch switches never break it, and a merge never makes it stale.
* Multi-repo tasks are rare: 1 of 124 workspace names exists in two repos.

## Non-goals

* Phone access, including Claude Code Remote Control ([ruled out 2026-12-07](../maps/ws-next/map.md#out-of-scope)).
* Replacing tmux, adopting or forking another tool, or a GUI.
* A Docker stack or hostname per workspace; the workflow engine, queue, cache, search and login cookies stay shared.
* Distributing `ws` to teammates.
* Agents other than Claude Code and omp; cloning `node_modules`; restoring on its own when tmux starts.

## Goals

* `ws add` opens the session at once: **0 s** wait instead of 20–44 s, with setup visible in its own window.
* Every agent's status (*working*, *needs you*, *done*, *idle*) is visible in tmux within **5 s**, with a macOS notification about **2 s** after it needs you.
* `prefix + s` opens a live workspace list in **under 5 ms** (measured 3–4 ms in the prototype) and returns in under 50 ms.
* `ws resume --all` brings back every session that was running before a restart, with each Claude in its exact conversation.
* Two workspaces of one repo can run side by side: a database each now, ports once three small app changes land.
* Every worktree under `~/worktrees` has a record, and `ws prune` puts dormant ones away without losing work.

# Solution space {#solution-space}

The candidates were researched in [Which terminal worktree managers fit](../maps/ws-next/issues/01-terminal-worktree-managers.md), [Which multi-agent tools fit](../maps/ws-next/issues/02-agent-multiplexers.md) and [What Claude Code and omp already cover](../maps/ws-next/issues/03-claude-code-native-worktrees.md), and decided in [Build or adopt](../maps/ws-next/issues/06-build-or-adopt.md).

## Option 1: adopt workmux

workmux (MIT, Rust, active) is the only tool that meets every hard requirement and covers session status by config alone.

Pros

* Status in tmux, a dashboard and resurrect already exist.

Cons

* It assumes one branch per worktree in its cleanup and merge commands; 19 of 30 workspaces were on a branch other than their name.
* No port or database isolation, config per repo, and `resurrect` collapses several Claudes in one directory into the most recent conversation.
* Moving the 30 workspaces and their hooks is a real cost.

## Option 2: fork a tool (workmux or herdr)

Pros

* Starts from working code.

Cons

* Forking a fast-moving Rust tool (workmux v0.1.x) into a Go one drifts from upstream at once. herdr has no setup by config and can't import tmux sessions.

## Option 3: keep `ws` and copy features

Pros

* The features are small and well understood; each one is copied from a tool that has it (below).
* `ws` is shaped to the slot-not-branch workflow and needs no migration.

Cons

* Everything is built and maintained by hand.

## Recommendation

**Option 3.** Ports and databases need hook scripts and app changes under any tool, and owning a small tool shaped to this workflow beats following upstream. Features copied: herdr's four states and roll-up, agent-deck's status-bar queue, workmux's window-option status, Rex's self-reported resume commands and trust rules, Worktrunk's prune with a minimum age and dry run, Conductor's port block, and T3 Code's SQLite practice.

# Implementation {#implementation}

## Overview

```mermaid
flowchart LR
  CC[Claude Code hooks] -->|ws hook claude| WS[ws CLI]
  TM[tmux status-right every 5 s] -->|ws status-line| WS
  TH[tmux hooks: focus, new pane, kill, rename] -->|ws tmux-event| WS
  WS <--> DB[(~/.local/state/ws/ws.db)]
  WS -->|options, icons, queue| T[tmux]
  WS -->|terminal-notifier| N[macOS notification]
  PK[ws pick --serve in session _ws] -->|reads every 1 s| DB
  K[prefix + s] -->|switch-client _ws| PK
```

* **`ws.db` is the one source of truth**, status included. tmux options (window icons, `@ws_pane`, `@ws_session`) are a copy `ws` writes. There's no server: every `ws` process opens the database itself.
* **Vocabulary** follows the `ws` glossary: workspace, task, task folder, session, pane, agent, status, session status, setup, number, archived, dormant, snapshot, resume command.

## Build order

Each milestone is usable on its own. **Milestones 1–4 are the first version** Yousef switches to day to day; 5–8 follow one at a time. The current code is changed in place on the `ws` branch, keeping every command working after each step. The picker is written fresh, using `prototype/ws-pick` only as a reference.

```
                    ┌──────────────► 3 status ──► 4 picker ──┐
 1 ws.db + import ──┤                    │                    ├──► 7 cleanup
                    ├──► 2 setup ────────┤──► 5 restore ──────┘
                    │                    └──► 6 numbers, ports, databases
                    └──────────────────────────────────────────► 8 tasks
```

### 1. Foundation: `ws.db` and the import

From [How the state database is designed](../maps/ws-next/issues/15-state-store.md) and [Names, tasks and task folders](../maps/ws-next/issues/17-names-and-tasks.md).

* `ws.db` in `~/.local/state/ws/` (folder `0700`, file `0600`), opened by every `ws` process with `modernc.org/sqlite` (1–5 ms a write, 30 concurrent writers measured) and T3 Code's settings: WAL, `busy_timeout=5000`, `synchronous=NORMAL`, `checkpoint_fullfsync=ON`, `foreign_keys=ON`, `temp_store=MEMORY`, `journal_size_limit`. Writes are short `BEGIN IMMEDIATE` transactions.
* Numbered Go migrations recorded with id, name and time, one transaction each. `ws` refuses a database whose history doesn't match its own list, and changes nothing.
* Names are unique per repo (`backend/split-billing`); a bare name resolves to the current repo, then to the only match, else fails listing the matches. Each workspace and session has a short random id; the session is tagged `@ws_session` so a rename can't orphan it.
* The first run imports the 30 JSON records, flags those whose worktree is missing, and moves `~/.config/ws/workspaces/` to `workspaces.bak/`. `ws import --dry-run` previews it.
* Daily `VACUUM INTO` backups, 7 kept; a damaged database gives recovery steps and `ws db restore`.

Build slices:

- [ ] `store` package: open with the settings above, state folder permissions, migration table and history check, damaged-database message.
- [ ] Migration 1: the schema below.
- [ ] Ids, `repo/name` resolution and the ambiguity error.
- [ ] `ws import [--dry-run]` for the JSON records, with missing worktrees flagged.
- [ ] Move `add`, `list`, `remove` and `resume` onto the store, and tag sessions with `@ws_session`.
- [ ] Daily backups and `ws db restore`.

### 2. Setup in a window

From [How setup works](../maps/ws-next/issues/08-setup.md).

* `ws add` creates the worktree and opens the session at once. Setup runs as `ws setup` in a `setup` window: a labelled heading per command, output logged to `~/.local/state/ws/logs/`. On success the window closes; on failure it stays with the error and a key to retry.
* A `setup` config key (global and per repo), separate from the nine lifecycle hooks, which stay blocking for quick steps. A global `exec = "mise exec --"` goes in front of every setup command and hook, so each runs with its branch's tool versions.
* Windows can set `wait_for_setup = true` (dev servers, test watchers). Claude and the editor start at once.
* `ws setup [name]` reruns it; `ws resume` reruns it when the last run failed or never finished. Setup is **stale** when `pnpm-lock.yaml` or `uv.lock` changed since the last successful run. A branch switch never reruns it.
* Repo setup lists: backend `pnpm install`, `pnpm --filter @acme/backend run setup:cert`; frontend `pnpm install`, `pnpm setup:cert`, `pnpm setup:precommit-hooks`; tools `mise install`, `uv sync`. `mise trust` is dropped.

Build slices:

- [ ] `setup`, `exec` and `wait_for_setup` config keys; the import moves `after-worktree-create` commands into `setup`.
- [ ] `ws setup [name]` with headings, logs, `setup_runs` rows (last 20 kept) and the retry key.
- [ ] `ws add` opens the session first and starts setup in its window; `wait_for_setup` windows start on success.
- [ ] Lockfile hashes and the *stale* flag; `ws resume` reruns failed setup.
- [ ] Update the three repos' setup lists in `config.toml`.

### 3. Session status

From [How session status works](../maps/ws-next/issues/07-session-status.md).

* Every pane in a `ws` session carries `@ws_pane`, its stable id, set by `ws` on panes it creates and by tmux's `after-new-window` and `after-split-window` hooks on panes you add ([How restore after a restart works](../maps/ws-next/issues/12-restore-after-restart.md)).
* Each agent pane is *working*, *needs you* (with a reason: approval `!`, question `?`, failed turn `✗`, or setup failed), *done* (finished, unseen) or *idle*. A session shows its most urgent pane, in the order *needs you*, *done*, *working*, *idle*.
* Claude Code hooks, installed by `ws install-hooks` in `~/.claude/settings.json`, call `ws hook claude <event>`, which maps the event and calls the agent-agnostic `ws pane status`:

| Hook | Status |
|---|---|
| `UserPromptSubmit`, `PostToolUse` | working |
| `PreToolUse` for `AskUserQuestion` | needs you (question) |
| `PermissionRequest` | needs you (approval) |
| `Notification` with `permission_prompt` or an elicitation type | needs you (backup, about 6 s late) |
| `Stop` | done, or idle if you're looking at the pane |
| `StopFailure` | needs you (failed turn, with the error as reason) |
| `SessionStart` | idle (and records the resume command, milestone 5) |
| `SessionEnd` | clears the pane's status |

* **The 5-second check:** tmux's status bar redraws every 5 s and runs `ws status-line`, which reads `claude agents --json` (0.1 s), joins each Claude's pid to its pane, corrects any status the hooks got wrong (an Esc interrupt fires no hook), and prints the queue.
* **Display:** an icon before each window name, from a tmux option drawn by `window-status-format` (`ws` never renames windows); the right of the status bar names the sessions waiting on you, oldest first; `prefix + N` jumps to the one waiting longest. Focus events mark a *done* pane *idle*.
* **Notifications** for *needs you* and *done* after about 2 s, none for the pane you're looking at, behind a notifier interface with a macOS backend (`terminal-notifier`, `osascript` fallback).
* The setup pane reports through the same status: *working*, then *needs you* (setup failed).
* `ws explain <name or pane>` prints a pane's recent `status_events` with their sources, for a status that looks wrong.
* On `Stop`, the hook reads the transcript's tail (`transcript_path`) and stores the agent's title (`ai-title`), its recap (`away_summary`), and the last prompt and reply, for the picker.

Build slices:

- [ ] `@ws_pane` on created panes, and `ws tmux-init` (sourced from `tmux.conf` with `run-shell`) installing the pane hooks, `focus-events on`, `status-interval 5`, the window format and `prefix + N`.
- [ ] `ws pane status` writing the pane row, a `status_events` row and the tmux icon, only on change.
- [ ] `ws hook claude <event>` and `ws install-hooks`.
- [ ] `ws status-line`: the agents join, corrections and the queue.
- [ ] Notifier interface, macOS backend, 2 s debounce and focus suppression.
- [ ] Title, recap and last exchange from the transcript on `Stop`.
- [ ] `ws explain`, and `status_events` kept 7 days.

### 4. The picker

From [How the workspace list looks and behaves](../maps/ws-next/issues/11-workspace-list.md). Prototype: branch `prototype/ws-pick`, layout H.

* `ws pick --serve` runs all the time in a hidden session, `_ws`, with no status bar, reading `ws.db` every second. `prefix + s` records the client and where it came from, resets the picker and switches the client to `_ws`, full screen (3–4 ms). Enter switches on via the previous session so `prefix + L` still works; Esc, `q` or `prefix + s` go back (16–43 ms). A popup was rejected: a nested client in a popup delays every Esc by 500 ms.
* Left: workspaces in status sections, `repo/name` and time in state (right-aligned, no agent count); sessionless and archived ones collapsed behind `.`. Right: the selected workspace's facts and one block per agent with title, window, status, what it waits on, and its recap or last exchange.
* Keys: Enter switches (or resumes, or starts); `→` moves into the agents, where Enter switches to that agent's window; `n` goes to the longest wait; `/` filters the focused side; Esc clears a filter first. Actions: `a` archive, `x` remove, `s` rerun setup, `c` create.
* One bottom line of keys for where the focus is, Enter labelled by the row, `s rerun setup` only when setup failed or is stale, `? keys · esc back` always on the right.
* The picker checks the schema version on each reload and replaces itself with the current binary when the database is newer.
* `ws info <name>` shows what the list leaves out (number, ports, windows, setup duration). `ws list` prints a table, for scripts and outside tmux.

Build slices:

- [ ] `pick` package: rows, sections, detail blocks and the cursor following the selected workspace.
- [ ] Keys, scoped filters, the bottom line and `?` help.
- [ ] Serve mode in `_ws`, the `prefix + s` binding in `ws tmux-init`, and switching via the previous session.
- [ ] Self-restart on a newer schema.
- [ ] `ws info` and the `ws list` table.
- [ ] README rewritten for `ws` (it still describes `wt`).

### 5. Restore after a restart

From [How restore after a restart works](../maps/ws-next/issues/12-restore-after-restart.md).

* **Snapshot** per session (one JSON document on its row): windows in order with names and layout strings, the active window and pane, and each pane's id, directory and full command line. Saved by the 5-second check when something changed and at once by tmux hooks on create, kill and rename; never while tmux is down. A session that disappears while tmux runs was stopped on purpose and is marked *stopped*.
* **Resume commands:** `ws hook claude` on `SessionStart` (no matcher: start, `/clear`, `/resume`, compaction, fork) records `claude --resume <session_id>` with only session-shaping flags (`--permission-mode`, `--model`, `--effort`, `--add-dir`, `--mcp-config`, `--settings`, `--plugin-dir`, `--dangerously-skip-permissions`) through `ws pane set-resume [--pid] [--cwd] -- <command…>`. `CwdChanged` keeps the directory current. When the owner exits while tmux runs, the record is cleared.
* **Restoring:** commands on `restore.allow` (default `claude`, `omp`) run; `[[windows]]` commands run again; anything else gets a shell in its directory with the old command typed but not run.
* `ws resume --all` restores the sessions running when tmux died, most recently active first, agents 4 at a time, then switches to the session you were in and prints a summary. Missing worktree: skipped. Missing directory: worktree root. Missing transcript: a fresh agent. Two panes on one conversation: the more recent resumes. Each record is tried once.
* `ws resume <name>` switches to a running session, or rebuilds it from its snapshot (or `[[windows]]`), reruns failed setup and switches.
* `cleanupPeriodDays` is 180 in `~/.claude/settings.json` (set 2026-12-07), so transcripts outlive archive.

Build slices:

- [ ] Snapshot capture in `ws status-line` and the tmux hooks; the *stopped* mark.
- [ ] `ws pane set-resume` and `--clear`, owner tracking and clearing on exit.
- [ ] `SessionStart` and `CwdChanged` in `ws hook claude`, with the flag keep-list and the subagent and `-p` skips.
- [ ] Rebuild one session from its snapshot (`ws resume <name>`), with `restore.allow` and typed-not-run commands.
- [ ] `ws resume --all` with ordering, the 4-at-a-time limit, fallbacks, one try and the summary.

### 6. Numbers, ports and databases

From [How ports and databases are kept apart](../maps/ws-next/issues/09-ports-and-databases.md).

* A workspace gets the lowest free **number** at its first setup (picked and inserted in one transaction) and keeps it until `ws remove`. `ws` passes `WS_NUMBER` to setup, hooks and the session; nothing about ports is built into `ws`.
* Ports: a block of 10 at `20000 + 10 × number`: API +0, consumer +1, Vite +2, Storybook +3. The main checkout keeps today's ports.
* Per-repo scripts in `~/.config/ws/scripts/` write ports, the database name and an async-off setting into the worktree's untracked `mise.local.toml`. Backend setup clones `appdb_<name>` from `appdb_template` and runs the branch's migrations; remove drops it `WITH (FORCE)`.
* At most one backend worker runs at a time, normally the main checkout's.

Build slices:

- [ ] Number allocation at first setup and `WS_NUMBER` in setup, hooks and the session environment.
- [ ] Backend script: database clone, migrations and `mise.local.toml`; drop on remove.
- [ ] Frontend script: Vite and Storybook ports and the API URL.
- [ ] The `appdb_template` refresh script.
- [ ] The app prerequisites (appendix), as PRs in the app repos.

### 7. Cleanup

From [When a workspace is stale](../maps/ws-next/issues/10-workspace-cleanup.md).

* `ws archive` saves the snapshot and stops the session, keeping the worktree, record, database and number; the workspace is hidden from the default list and `ws resume` brings it back.
* `ws remove` stops the session, runs the hooks, stops whatever listens in the workspace's port block, removes the worktree **and its folder**, frees the number and deletes the rows. It refuses uncommitted changes or unpushed commits without `--force`, and keeps the branch unless `--delete-branch` (merged only).
* **Dormant:** no session and no activity for 30 days, shown as ☾. Activity is the last status change or focus, or the last commit (read from git only for sessionless workspaces).
* `ws prune` lists dormant workspaces with uncommitted changes, unpushed commits, age and disk size ("about"), and offers to archive or remove each. Dry run unless `--yes`; `--older-than` changes the 30 days.
* The import adopts the worktrees under `~/worktrees/<repo>/` with no record as archived, with no session, setup or number.

Build slices:

- [ ] `ws archive`.
- [ ] `ws remove`: folder removal, safety checks, `--force`, `--delete-branch`, freeing the number, stopping dev servers in the port block.
- [ ] Dormancy and ☾ in the picker and `ws list`.
- [ ] `ws prune` with `--yes` and `--older-than`.
- [ ] Adopting unrecorded worktrees as archived.

### 8. Tasks

From [Names, tasks and task folders](../maps/ws-next/issues/17-names-and-tasks.md).

* A **task** is made on purpose, never by a shared name alone. `ws add split-billing --repos backend,frontend` makes one, and `ws add split-billing` run from another repo adds that repo to it. Two workspaces that merely share a name, such as `backend/fix-tests` and `frontend/fix-tests`, stay apart (decided 2026-12-07, see the [implementation review](../research/2026-12-07-implementation-review.md)).
* `ws add split-billing --repos backend,frontend` creates a task folder (`~/worktrees/split-billing/<repo>`, real worktrees, not symlinks), one session with a Claude at the task folder and each repo's windows named `backend:server`, and a setup window per repo running in parallel. A repo can be added to a running task.
* `ws` links a hand-written parent Claude config (such as `~/work/.claude/settings.json`) into each task folder, so repo guardrails apply.
* Archiving applies to the whole task; removing one workspace needs its qualified name, and `--task` removes all of them.
* `ws rename` moves the folder and the session, renames the database, renames the branch only with `--branch`, and checks every collision before changing anything. The picker leaves renaming out.

Build slices:

- [ ] `ws add <name> --repos …`, the task folder and the one session with per-repo windows and setup windows.
- [ ] Adding a repo to a running task.
- [ ] Linking the parent Claude config.
- [ ] `--task` on remove, and archiving a whole task.
- [ ] `ws rename` with `--branch` and collision checks.

### Later, with no milestone

* An optional sidebar pane showing the picker all the time (the view already narrows to icon, name and age).
* A Linux notifier backend (`notify-send`).
* Generating a task folder's Claude settings from each repo's hooks and permission rules.

## Data model

```sql
CREATE TABLE migrations (
  id         INTEGER PRIMARY KEY,
  name       TEXT NOT NULL,
  applied_at TEXT NOT NULL
);

-- One per lone workspace or task: everything its tmux session is built from.
CREATE TABLE sessions (
  id          TEXT PRIMARY KEY,           -- short random id, also tmux @ws_session
  tmux_name   TEXT NOT NULL UNIQUE,       -- backend/split-billing, or split-billing for a task
  folder      TEXT NOT NULL,              -- the worktree, or the task folder
  is_task     INTEGER NOT NULL DEFAULT 0,
  number      INTEGER UNIQUE,             -- NULL until first setup; freed by remove
  stopped     INTEGER NOT NULL DEFAULT 0, -- ended while tmux was running
  last_window TEXT,
  snapshot    TEXT,                       -- JSON: windows, layouts, panes
  snapshot_at TEXT
);

CREATE TABLE workspaces (
  id               TEXT PRIMARY KEY,
  session_id       TEXT NOT NULL REFERENCES sessions(id),
  repo             TEXT NOT NULL,         -- github.com/acme/backend
  repo_name        TEXT NOT NULL,         -- backend: the qualifier in backend/NAME
  name             TEXT NOT NULL,
  path             TEXT NOT NULL,
  archived         INTEGER NOT NULL DEFAULT 0,
  adopted          INTEGER NOT NULL DEFAULT 0,
  missing          INTEGER NOT NULL DEFAULT 0,
  created_at       TEXT NOT NULL,
  last_activity_at TEXT,
  UNIQUE (repo, name)
);

CREATE TABLE panes (
  id               TEXT PRIMARY KEY,      -- tmux @ws_pane
  session_id       TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
  tmux_pane        TEXT,                  -- %N while live
  window           TEXT,
  agent            TEXT,                  -- claude | omp | NULL
  status           TEXT,                  -- working | needs_you | done | idle
  reason           TEXT,
  status_since     TEXT,
  seen             INTEGER NOT NULL DEFAULT 1,
  title            TEXT,
  recap            TEXT,
  recap_at         TEXT,
  last_prompt      TEXT,
  last_reply       TEXT,
  agent_session_id TEXT,
  transcript_path  TEXT,
  resume_command   TEXT,                  -- JSON argv
  resume_cwd       TEXT,
  owner_pid        INTEGER,
  owner_started    TEXT,
  restore_state    TEXT                   -- NULL | tried | failed
);

CREATE TABLE status_events (               -- kept 7 days
  id          INTEGER PRIMARY KEY,
  pane_id     TEXT NOT NULL,
  at          TEXT NOT NULL,
  from_status TEXT,
  to_status   TEXT,
  reason      TEXT,
  source      TEXT NOT NULL                 -- hook | check
);
CREATE INDEX status_events_at ON status_events(at);

CREATE TABLE setup_runs (                   -- last 20 per workspace
  id              INTEGER PRIMARY KEY,
  workspace_id    TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
  started_at      TEXT NOT NULL,
  finished_at     TEXT,
  exit_code       INTEGER,
  log_path        TEXT NOT NULL,
  lockfile_hashes TEXT                      -- JSON, on success
);
```

A task has no table of its own: it's a `sessions` row with `is_task = 1`, holding its session, folder and number, and the workspaces that point at it. Sharing a name doesn't put workspaces in one.

## Sequences

**A Claude asks for approval:**

```mermaid
sequenceDiagram
  participant C as Claude Code
  participant H as ws hook claude
  participant D as ws.db
  participant T as tmux
  participant N as notifier
  C->>H: PermissionRequest (JSON on stdin, $TMUX_PANE)
  H->>T: read @ws_pane of $TMUX_PANE
  H->>D: BEGIN IMMEDIATE; status changed? update pane, add status_event; COMMIT
  H->>T: set window icon "!"
  H->>N: detached ws notify, waits 2 s
  N->>D: still needs you and not focused?
  N-->>N: terminal-notifier, click jumps to the pane
  Note over T,D: every 5 s, ws status-line joins claude agents --json to panes,<br/>corrects statuses, saves snapshots, prints the queue
```

**`ws add` with setup:**

```mermaid
sequenceDiagram
  participant U as You
  participant W as ws add
  participant D as ws.db
  participant G as git
  participant T as tmux
  participant S as ws setup (setup window)
  U->>W: ws add split-billing
  W->>D: insert session and workspace rows
  W->>G: git worktree add
  W->>T: new-session, windows, @ws_session, @ws_pane; editor and claude start
  W->>U: switch to the session (no wait)
  T->>S: setup window runs ws setup
  S->>D: first setup: take the lowest free number
  S->>S: exec + each setup command, logged with headings
  S->>D: setup_run row, lockfile hashes
  S->>T: success: close window, start wait_for_setup windows<br/>failure: needs you (setup failed), retry key
```

**Opening the picker:**

```mermaid
sequenceDiagram
  participant U as You
  participant T as tmux
  participant P as ws pick --serve (_ws)
  U->>T: prefix + s
  T->>T: record client, session, last session
  T->>P: send F12 (reset)
  T->>T: switch-client -t _ws (3–4 ms)
  U->>P: Enter on a workspace or agent
  P->>T: switch-client via the previous session, then to the target
```

**`ws resume --all` after a restart:**

```mermaid
sequenceDiagram
  participant U as You
  participant W as ws resume --all
  participant D as ws.db
  participant T as tmux
  U->>W: ws resume --all
  W->>D: sessions running at the crash (not stopped, not archived), newest first
  loop each session
    W->>T: new-session, windows, layouts, @ws_pane per pane
  end
  loop agents, 4 at a time
    W->>T: run resume command in its pane (cwd, kept flags)
    W->>D: mark tried; exits within 2 s → fresh agent, mark failed
  end
  W->>T: other panes: shell in cwd, old command typed, not run
  W->>U: switch to the last session; summary
```

## Commands

| Command | Milestone | What it does |
|---|---|---|
| `ws add <name> [--repos a,b]` | 1, 2, 8 | Create a workspace (or task), open its session at once, start setup |
| `ws resume <name>` / `--all` | 1, 5 | Switch to, or rebuild, one session; restore every session running before a restart |
| `ws setup [name]` | 2 | Run setup again in the setup window |
| `ws list` | 1, 4 | Plain table of workspaces |
| `ws info <name>` | 4 | Number, ports, windows, setup duration |
| `ws pick [--serve]` | 4 | The live list; `--serve` is the always-running copy in `_ws` |
| `ws explain <name or pane>` | 3 | Recent status changes and their sources |
| `ws archive <name>` | 7 | Save the snapshot, stop the session, hide it |
| `ws remove <name> [--force] [--delete-branch] [--task]` | 1, 7 | Remove for good, refusing to lose work |
| `ws prune [--yes] [--older-than 30d]` | 7 | Offer to archive or remove dormant workspaces |
| `ws rename <old> <new> [--branch]` | 8 | Rename folder, session and database |
| `ws import [--dry-run]` | 1, 7 | Import JSON records; adopt unrecorded worktrees |
| `ws db restore [backup]` | 1 | Replace `ws.db` with a backup |
| `ws install-hooks` | 3 | Write Claude Code hooks into `~/.claude/settings.json` |
| `ws tmux-init` | 3 | tmux options, hooks and key bindings, run from `tmux.conf` |
| `ws hook claude <event>` | 3, 5 | Claude Code adapter: status and resume records |
| `ws pane status <state> [--reason]` | 3 | Agent-agnostic status report for `$TMUX_PANE` |
| `ws pane set-resume [--pid] [--cwd] -- <cmd…>` / `--clear` | 5 | Agent-agnostic resume command for `$TMUX_PANE` |
| `ws status-line` | 3, 5 | The 5-second check, run by tmux's status bar |

## Configuration

```toml
# ~/.config/ws/config.toml
worktree_dir     = "~/worktrees"
default_base_ref = "main"
exec             = "mise exec --"        # before every setup command and hook

[[windows]]
name    = "editor"
command = "nvim ."

[[windows]]
name    = "claude"
command = "claude --permission-mode=auto"

[[windows]]
name           = "server"
command        = "pnpm dev"
wait_for_setup = true

[restore]
allow = ["claude", "omp"]

[task]
claude_settings = "~/work/.claude/settings.json"   # linked into each task folder

[repos."github.com/acme/backend"]
setup = [
  "pnpm install",
  "pnpm --filter @acme/backend run setup:cert",
  "~/.config/ws/scripts/backend.sh",      # database clone, ports, mise.local.toml
]

[repos."github.com/acme/backend".hooks]
before-workspace-remove = ["~/.config/ws/scripts/backend-remove.sh"]

[repos."github.com/acme/frontend"]
setup = ["pnpm install", "pnpm setup:cert", "pnpm setup:precommit-hooks", "~/.config/ws/scripts/frontend.sh"]

[repos."github.com/acme/tools"]
setup = ["mise install", "uv sync"]
```

`tmux.conf` gains one line, `run-shell "ws tmux-init"`. `~/.claude/settings.json` gains the hooks `ws install-hooks` writes, and `cleanupPeriodDays: 180` (already set).

## Appendix: app prerequisites

From [How ports and databases are kept apart](../maps/ws-next/issues/09-ports-and-databases.md). Needed only for several backends at once; no tickets filed.

1. **Backend:** read the listen port from the environment (a literal port in `app.listen` today), and have `dev` free only that port.
2. **Frontend:** read the dev API and WebSocket URLs from the environment (still pinned to the main API port).
3. **Backend tests:** stop the test script from sourcing `.env.test` over database settings that are already exported.

## Appendix: open facts to check while building

* Whether any hook fires when a permission dialog is dismissed with Esc, and whether `PermissionRequest` fires when auto mode's classifier approves ([How session status works](../maps/ws-next/issues/07-session-status.md)). The 5-second check covers both.
* Whether compaction keeps the session id, and whether `claude agents --json` updates `sessionId` after `/clear` ([session restore research](../research/2026-12-05-session-restore-across-tools.md)). The `SessionStart` overwrite covers both.
