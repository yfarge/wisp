# wisp stage 3e-2, step 1: agents, conversations and statuses

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Give every table a singular name. Then split today's `panes` row into `pane`, `agent`, `conversation` and `status`, and key status history to the agent, with each table written only by its owning folder.

**Architecture:** Migration 9 renames today's tables to singular names. Migration 10 creates and fills the new tables, and the code moves onto them. Migration 11 then drops the moved columns and `status_events`. Callers keep passing a pane id for now. Each domain resolves it to the pane's current agent, the agent whose `ended_at` is NULL. A new agent starts only where the design says a new agent starts, at Claude's `SessionStart`. Moving callers onto agent ids comes with the daemon stage.

**Tech Stack:** Go 1.26, `modernc.org/sqlite`, the existing `gateway/sqlite` migration list.

**Spec:** `docs/design/2026-12-09-wisp-layered-architecture-design.md` ("Agents and harnesses", "Data model"). The draft is `2026-12-10-wisp-stage-3e-schema-split-plan.md` (step 1, plus "Decided by the owner"). The column inventory is `/private/tmp/claude-501/s/345525796130/scratchpad/pane-inventory.md`, copied into this plan's workspace as `pane-inventory.md`.

**Starts after:** PRs #11–#18 are merged and installed. Branch `arch/3e2-1-agents` from `origin/main`.

## Global Constraints

- This step adds no new user-visible behaviour, except that a fresh start in a pane gets a fresh status history (the design's rule). The picker, `wisp info`, `wisp explain`, notifications, restore and conversation names behave as before.
- Migrations are appended to `migrations` (the Go list) in `gateway/sqlite/schema.go`. Never edit or renumber an earlier one. There are no down-migrations; rollback means restoring the backup wisp takes before migrating, and installing the previous build.
- Each table is written only by its owner:
  - `pane`: `domain-session/pane`;
  - `agent`: `domain-agent/agent`;
  - `conversation`: `domain-agent/conversation`;
  - `status` and `status_history`: `domain-status/status`.
  
  Reads across tables are allowed in SQL until the composer exists (stage 5). Each such join gets a comment saying so.
- Ids for new agents come from `qid.NewDisplayID()`. A migrated agent's id is its pane's id, so old history maps without a lookup table.
- `deplint lint`, `deplint diagram` (no tracked change), `go test ./... -count=1` and `golangci-lint` (2.15.0) pass at every commit.
- Never run against `~/.local/state/wisp`. Migration tests run on fixtures, and once on a copy made with `sqlite3 ~/.local/state/wisp/wisp.db ".backup <scratch>/real.db"`, opened read-write only in the scratchpad.

## Table names

Every table name is singular (the owner's decision):
- today's tables are renamed: `tasks` to `task`, `worktrees` to `worktree`, `panes` to `pane`, `events` to `event`, `setup_runs` to `setup_run`;
- the runner's own table, `migrations`, becomes `migration`;
- `status_events` isn't renamed, because migration 11 drops it.

Every new table gets a singular name too, including later stages' tables: `task_member`, `port_block`, `session`, `snapshot`, `pending_notification`, `event_consumer`, `workflow_run`, `workflow_activity`, `workflow_lock`.

## Tables (migration 10)

```sql
CREATE TABLE agent (
  id TEXT PRIMARY KEY, task_id TEXT NOT NULL REFERENCES task(id) ON DELETE CASCADE,
  pane_id TEXT REFERENCES pane(id) ON DELETE SET NULL, harness TEXT NOT NULL,
  owner_pid INTEGER, owner_started TEXT, resume_command TEXT, resume_cwd TEXT,
  restore_state TEXT, started_at TEXT NOT NULL, ended_at TEXT);
CREATE UNIQUE INDEX agent_open_pane ON agent(pane_id) WHERE ended_at IS NULL;
CREATE TABLE conversation (
  agent_id TEXT NOT NULL REFERENCES agent(id) ON DELETE CASCADE, session_id TEXT NOT NULL,
  transcript_path TEXT, name TEXT, name_pending TEXT, name_set TEXT, name_checked_goal TEXT,
  last_prompt TEXT, last_reply TEXT, recap TEXT, recap_at TEXT, started_at TEXT NOT NULL,
  PRIMARY KEY (agent_id, session_id));
CREATE TABLE status (
  agent_id TEXT UNIQUE REFERENCES agent(id) ON DELETE CASCADE,
  setup_run_id INTEGER UNIQUE REFERENCES setup_run(id) ON DELETE CASCADE,
  status TEXT NOT NULL, reason TEXT, since TEXT NOT NULL, seen INTEGER NOT NULL DEFAULT 1,
  CHECK ((agent_id IS NULL) <> (setup_run_id IS NULL)));
CREATE TABLE status_history (
  id INTEGER PRIMARY KEY, agent_id TEXT, setup_run_id INTEGER, pane_id TEXT, task TEXT,
  at TEXT NOT NULL, from_status TEXT, to_status TEXT, reason TEXT, origin TEXT NOT NULL);
CREATE INDEX status_history_at ON status_history(at);
CREATE INDEX status_history_agent ON status_history(agent_id, at);
```

The copy, in the same migration (source tables have their singular names by then):
- **Agents:** every pane with `agent IS NOT NULL AND agent <> 'setup'` becomes one agent:
  - `id` = pane id, `pane_id` = pane id, `harness` = `agent`;
  - the five resume columns are copied as they are;
  - `started_at` = the pane's earliest `status_events.at`, or the migration's time if there is none;
  - `ended_at` = NULL when `tmux_pane` is set, otherwise the migration's time. That keeps resume records for stopped tasks: restore reads them through the pane, as today.
- **Conversations:** one per migrated agent with `agent_session_id` set:
  - `title` becomes `name`, `title_pending` becomes `name_pending`, `title_set` becomes `name_set`, `title_goal` becomes `name_checked_goal`;
  - the other columns keep their meaning.
- **Statuses:** one per migrated agent whose pane has `status` set.
- **Setup windows' statuses are not copied.** On the owner's database, all 8 setup panes have no status. A setup window that is running when the migration happens reports again at its next change.
- **Status history:** every `status_events` row is copied:
  - `agent_id` = `pane_id` when that pane became an agent, otherwise NULL;
  - `pane_id` and `task` are kept;
  - `source` becomes `origin`.
  
  On the owner's database, 799 of the 2,820 rows belong to deleted panes. They keep their pane id with no agent (the owner's decision).

## Review Focus

1. **A copy of the owner's real database** migrates and opens. Every claude pane has an agent, every agent with a session id has a conversation, and the counts match `pane`.
2. **Restore after a reboot** still finds every recorded resume, including tasks stopped before the migration (agents with `ended_at` set but a resume command).
3. **`/clear`, compaction and `--resume`** keep the same agent and its status history. Only a fresh start (`SessionStart` with source `startup`) in a pane that already has an open agent ends that agent and starts a new one.
4. **A setup window's status** shows in the picker and raises "needs you" on failure, keyed to its setup run.
5. **The picker** lists the same rows with the same fields as before the split. The list test from 3e-1 (M1) still passes with all fields asserted.

---

### Task 28: Migration 9 gives every table a singular name

**Files:**
- Modify: `gateway/sqlite/schema.go` (append migration 9, `singular-table-names`), `gateway/sqlite/store.go` (the runner's own table)
- Modify: every SQL string naming `tasks`, `worktrees`, `panes`, `events` or `setup_runs`, in 38 Go files. Find them with `grep -rln 'tasks\|worktrees\|panes\|events\|setup_runs' --include='*.go'`, then check each match is a table name.
- Test: `gateway/sqlite/store_test.go`

**Interfaces:**
- Produces: tables `task`, `worktree`, `pane`, `event` and `setup_run`, and the runner's table `migration`. Indexes keep their names. No Go signature changes.

- [ ] **Step 1:** Write `TestMigration9GivesTablesSingularNames`. It opens a store built at migration 8 that holds one row in each table, migrates to the latest, and asserts:
  - `sqlite_master` lists the singular names and none of the plural ones;
  - each row survives;
  - `PRAGMA foreign_key_check` is empty, and the worktree's and pane's foreign keys now name `task`.
  
  Also write `TestOpenMovesTheRunnersTable`: a database whose runner table is still called `migrations` opens, and its history is kept under `migration`.
- [ ] **Step 2:** Run both. Expected: FAIL.
- [ ] **Step 3:** Implement:
  - Append migration 9 with `ALTER TABLE … RENAME TO …` for the five tables. SQLite rewrites foreign keys that point at a renamed table, as long as `legacy_alter_table` is off, which is the default. The test proves it.
  - In `store.go`, before reading history: if `migrations` exists and `migration` doesn't, rename it. Then `CREATE TABLE IF NOT EXISTS migration`.
  - Update every SQL string.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS. Then run `grep -rn 'FROM tasks\|INTO tasks\|UPDATE tasks\|JOIN tasks\|REFERENCES tasks' --include='*.go' .`, and the same for the other four names, outside `schema.go`'s earlier migrations. Expected: no matches.
- [ ] **Step 5:** Commit: `sqlite: tables get singular names`.

### Task 29: Migration 10 creates and fills the new tables

**Files:**
- Modify: `gateway/sqlite/schema.go` (append migration 10, `agent-conversation-status`)
- Test: `gateway/sqlite/store_test.go`

**Interfaces:**
- Produces: the four tables above, filled. No Go code reads them yet.

- [ ] **Step 1:** Write `TestMigration10SplitsPanes`. It builds a store at migration 9 using the existing test helper that migrates to a given id (add `migrateTo(t, n)` if there isn't one). It inserts:
  - a live claude pane with session id `s1`, status `done`, `seen` 0, a resume command, and two `status_events`;
  - a stopped claude pane (`tmux_pane` NULL) with a resume command and no status;
  - a setup pane with status `working`;
  - a plain shell pane (`agent` NULL);
  - one `status_events` row for a pane id that doesn't exist.
  
  It then migrates to the latest and asserts:
  - 2 agents, with ids equal to the pane ids. The stopped one has `ended_at` set and keeps its resume command.
  - 1 conversation, `(live pane, s1)`, with the name copied.
  - 1 status: done, unseen, keyed to the live agent.
  - 0 statuses for the setup run.
  - 3 history rows. The orphan row has a NULL `agent_id` and keeps its pane id.
- [ ] **Step 2:** Run `go test ./gateway/sqlite -run TestMigration10 -count=1`. Expected: FAIL (no such table: agent).
- [ ] **Step 3:** Append migration 10 with the DDL and the `INSERT … SELECT` copies described above.
- [ ] **Step 4:** Run the test and the full suite. Expected: PASS.
- [ ] **Step 5:** In the scratchpad, copy the owner's database with `.backup`. Open the copy with a test build (`go run ./tools/…` or a test reading `WISP_TEST_DB`), then check the counts with `sqlite3`:
  - agents = 17;
  - conversations = 17;
  - statuses = the number of claude panes with a status;
  - `status_history` = 2,820, or the count of the copy.
  
  Put the commands and their output in the report. Never touch the original.
- [ ] **Step 6:** Commit: `sqlite: migration 10 splits pane rows into agent, conversation and status`.

### Task 30: Agent and conversation records move onto their tables

**Files:**
- Modify: `domain-agent/agent/records.go`, `domain-agent/agent/doc.go`, `domain-agent/conversation/conversation.go`, `domain-agent/README.md`
- Modify: `command/status.go`, `command/title.go`, `command/restore.go`, `command/rename.go` (`sessionTranscripts`)
- Test: `domain-agent/agent/records_test.go`, `domain-agent/conversation/conversation_test.go`, `command/status_test.go`

**Interfaces:**
- Produces:
  - `agent.Start(st *sqlite.Store, paneID, taskID, harness, source, sessionID string) (id string, err error)`: the design's identity rules. `source` is Claude's `SessionStart` source.
    - `clear`, `compact` and wisp's own restore (`source == "restore"`) keep the pane's open agent.
    - `resume` with a session id whose conversation belongs to an ended agent reopens that agent in this pane.
    - `startup`, a `resume` of a conversation whose agent is still open elsewhere, or a pane with no open agent, ends the pane's open agent (if any) and starts a new one.
    - The harness is recorded on the agent.
  - `agent.Current(st, paneID) (id string, ok bool, err error)`: the pane's open agent.
  - Every existing `agent.*` function keeps its signature (pane id in) and reads or writes `agent`, finding the agent through `Current`. Where there is no open agent, it uses the pane's most recent agent, which keeps restore working for stopped tasks.
  - `conversation.*` keeps its signatures. It writes the conversation `(Current(pane), session id)`, creating it on first write. `conversation.GetTitles(st, paneID, goal string)` takes the task's outcome line as a parameter, and `command/title.go` reads it through `domain-task`. This closes 3e-1's I2.
  - `agent.Save` stops writing conversation columns and calls nothing in `conversation` (agent can't import its own sibling folder upward). `command/status.go` calls `conversation.SaveTranscript` where `agent.Save` used to carry them. This closes 3e-1's I1.
  - `agent.List` keeps its `Listed` fields. It joins panes, open agents, their latest conversation, and statuses, with a comment saying the composer replaces it in stage 5.
- Consumes: migration 10.

- [ ] **Step 1: Write the failing tests.**
  - `TestStartKeepsTheAgentOnClearAndCompact`;
  - `TestStartBeginsANewAgentOnAFreshStart`, which asserts the old agent has `ended_at` set and the new one has a different id;
  - `TestStartReopensAnEndedAgentOnResume`;
  - `TestStartBeginsANewAgentWhenTheResumedConversationIsOpenElsewhere`;
  - `TestRestoreFindsResumesOfStoppedTasks`;
  - `TestGetTitlesUsesTheGivenGoal`;
  - the existing records and conversation tests, with their fixtures moved onto the new tables.
- [ ] **Step 2:** Run `go test ./domain-agent/... ./command -count=1`. Expected: the new tests FAIL.
- [ ] **Step 3:** Implement. `command/status.go` calls `agent.Start` on `SessionStart` with the hook's `source`, and restore passes `"restore"`. `status.Set` stops writing `pane.agent` (3e-1's M4): `report` calls `agent.Start` when a hook names a harness and the pane has no open agent.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `agent: agent and conversation live in their own tables`.

### Task 31: Status is keyed to the agent or the setup run

**Files:**
- Modify: `domain-status/status/status.go`, `domain-status/status/doc.go`, `domain-status/README.md`
- Modify: `command/status.go`, `command/setup.go`, `command/info.go`, `command/restore.go` (`LastUsed`), `pick/data.go` if fields move
- Test: `domain-status/status/status_test.go`, `command/status_test.go`, `command/setup_test.go`

**Interfaces:**
- Produces:
  - `status.Change` gains `SetupRunID int64`. When it's set, the status is the setup run's; otherwise it belongs to `agent.Current(PaneID)`. `status` may import `domain-agent`, since it sits above agent.
  - `status.Set`, `Seen`, `Get`, `ByTmuxPane`, `Live`, `Placed`, `SessionPanes`, `WindowIcon`, `Queue`, `Events`, `LastUsed` and `PruneEvents` keep their signatures and read or write `status` and `status_history`.
  - `Pane.Status` is the open agent's status, or for a setup window, its latest run's.
  - `Events(paneID)` returns the pane's current agent's history, falling back to rows keyed by pane id for panes with no agent.
- `command/setup.go`'s `runInWindow` passes the run's id. It already has `id`.

- [ ] **Step 1:** Write the failing tests:
  - `TestSetRecordsTheStatusOnTheCurrentAgent`;
  - `TestAFreshStartHasAFreshHistory`: after `agent.Start` with `startup`, `Events` returns only the new agent's rows;
  - `TestSetupStatusIsKeyedToTheRun`: a failing run shows needs you through `Get` on the setup pane and in `Queue`;
  - `TestStatusesAcceptOneOwner`: inserting a row with both or neither key fails the CHECK.
- [ ] **Step 2:** Run them. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the full suite, deplint and lint. Then run a sandboxed smoke test, with `HOME`, `XDG_STATE_HOME` and `WISP_TMUX_SOCKET` all pointing into the scratchpad: `wisp list`, then `wisp explain <task>` on a migrated copy of the owner's database. Expected: the history prints.
- [ ] **Step 5:** Commit: `status: statuses and their history belong to the agent or the setup run`.

### Task 32: Migration 11 drops the moved columns

**Files:**
- Modify: `gateway/sqlite/schema.go` (migration 11, `pane-columns-moved`)
- Modify: the test fixtures that insert pane rows by SQL. The inventory lists 8 helpers and the `failResumeMoves` trigger. Retarget that trigger to `agent`.
- Modify: `docs/design/2026-12-10-wisp-stage-3e-schema-split-plan.md` (mark step 1 done), the domain READMEs
- Test: `gateway/sqlite/store_test.go`

- [ ] **Step 1:** Write `TestMigration11LeavesPanesWithItsOwnColumns`. After migrating, `PRAGMA table_info(pane)` lists exactly `id, task_id, tmux_pane, window`, and `status_events` doesn't exist.
- [ ] **Step 2:** Run it. Expected: FAIL.
- [ ] **Step 3:** Rebuild `pane` the SQLite way: create `pane_new`, copy, drop, rename, recreate the `panes_task` index. Drop `status_events`. Run `PRAGMA foreign_key_check` in the test.
- [ ] **Step 4:** Run the full suite. Expected: PASS. Then grep for any remaining reads of the old column names (`title_pending`, `agent_session_id`, `status_since`, `resume_command`) outside `schema.go` and the migration tests. Expected: none.
- [ ] **Step 5:** Commit: `sqlite: migration 11 drops pane columns that moved to their owners`.
