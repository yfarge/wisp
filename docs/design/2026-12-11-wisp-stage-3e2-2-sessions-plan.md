# wisp stage 3e-2, step 2: sessions, snapshots, port blocks and panes

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Move the tmux session, its snapshot and the task's port block out of `task` into `session`, `snapshot` and `port_block`, and key each pane to its session. Each table is written only by its owning folder, and the commands compose them in one transaction.

**Architecture:** Migration 12 creates and fills `session`, `snapshot` and `port_block`, and adds `pane.session_id` and `pane.created_at`. Then the code moves onto them, one domain per task: session and snapshot, then ports, then panes, then the old-layout check. Migration 13 then rebuilds `task` and `pane` without the moved columns, and gives `task` its own `name`. Both migrations ship in one build, so the backup taken before migrating is `wisp-before-13.db`. This merges tasks 2 and 3 of the parent plan, because the design's `pane.session_id` needs a session table first.

**Tech Stack:** Go 1.26, `modernc.org/sqlite` (SQLite 3.51), the existing `gateway/sqlite` migration list.

**Spec:** `docs/design/2026-12-09-wisp-layered-architecture-design.md` ("Domains and what each owns", "Ids", "Data model": the `session`, `pane`, `snapshot` and `port_block` rows). The parent plan is `2026-12-10-wisp-stage-3e-schema-split-plan.md` ("Tasks, in order", tasks 2 and 3). The previous step is `2026-12-10-wisp-stage-3e2-1-agents-plan.md`. The SQL inventory is the appendix at the end of this plan.

**Starts after:** PRs #21 and #22 are merged (`origin/main` at `fbe63f5`) and installed; the owner's database is at migration 11. Branch `arch/3e2-2-sessions` from `origin/main`.

## Global Constraints

- This step adds no user-visible behaviour. The picker, `wisp list`, `wisp info`, `wisp explain`, notifications, rename, migrate, remove, restore and `WISP_NUMBER` behave as before.
- Migrations are appended to `migrations` in `gateway/sqlite/schema.go`. Never edit or renumber an earlier one. There are no down-migrations. Rollback means installing the previous build and restoring `backups/wisp-before-13.db`, which holds the database at migration 11.
- Each table is written only by its owner:
  - `session`: `domain-session/session`;
  - `snapshot`: `domain-session/snapshot`;
  - `pane`: `domain-session/pane`;
  - `port_block`: `domain-setup/ports`;
  - `task`: `domain-task/task`.

  Reads across tables are allowed in SQL until the composer exists (stage 5). Each such join gets a comment saying so.
- `session.key` and `port_block.task_id` hold a task's id with no foreign key: a lower domain stores a higher domain's id without interpreting it (design, "Ids").
- **A session's id is its key in this step.** A migrated session's id is its task's id, so existing `@ws_session` tags keep working. A new session gets its task's id too. Hooks read `@ws_session` and pass it as the task id (`agent.Start`, `task.Touch`, `applyTitle`), and restore tags sessions with `w.TaskID`. Those callers stay correct without a lookup. Sessions get ids of their own with the qid step.
- **The task's name stays the task's.** The design gives `task` its own `name`. Until migration 13 the task code reads and writes it as `task.tmux_name`, as it does today. Migration 13 copies it into `task.name TEXT NOT NULL UNIQUE`, and from then on the task code reads and writes `task.name`. The task code never reads `session.tmux_name`. `session.tmux_name` is the session's own tmux name: domain-session writes it, and the composing command renames it in the same transaction as the task's name.
- **Old columns stay written until migration 13.** `pane.task_id` is `NOT NULL` until Task 38 drops it. So until then:
  - `task.Create`, `CreateInTask` and `Migrate` keep writing `is_task`, and `task.Create` keeps writing `stopped`;
  - `pane.Register` and `pane.Insert` keep writing `pane.task_id`, equal to the session id.

  After Task 37 nothing reads them. Task 38 removes the writes with the columns.
- Who composes: `command/` composes each multi-domain write in one transaction, as `renameRecords` and `migrateRecords` already do. Workflows move these into `domain-orchestration` in stage 6.
- `deplint lint`, `deplint diagram` (no tracked change), `go test ./... -count=1` and `golangci-lint` (2.15.0) pass at every commit.
- Never touch `~/.local/state/wisp`, except to read it with `sqlite3 -readonly`. The real-data checks run on a copy made with `sqlite3 -readonly ~/.local/state/wisp/wisp.db ".backup <scratch>/real.db"`, in `/private/tmp/claude-501/s/345525796130/scratchpad`, opened read-write only there.
- **Only read commands run against a copy of the real database:** `wisp list`, `wisp info` and `wisp explain`. Its worktree paths and task folders are the owner's real folders, so rename, migrate, remove, resume and setup would move or delete real work.
- Never signal a process you didn't start, and never run tmux against the default server. Sandboxes set `HOME`, `XDG_STATE_HOME` and `WISP_TMUX_SOCKET` inside the scratchpad.

## Tables (migration 12)

```sql
CREATE TABLE session (
  id          TEXT PRIMARY KEY,               -- tmux option @ws_session
  key         TEXT NOT NULL UNIQUE,           -- the owning task's id; no foreign key
  tmux_name   TEXT NOT NULL UNIQUE,
  stopped     INTEGER NOT NULL DEFAULT 0,     -- ended while tmux was running
  last_window TEXT);
CREATE TABLE snapshot (
  session_id TEXT PRIMARY KEY REFERENCES session(id) ON DELETE CASCADE,
  layout     TEXT NOT NULL,                   -- JSON: windows, layouts, panes
  taken_at   TEXT NOT NULL);
CREATE TABLE port_block (
  task_id     TEXT PRIMARY KEY,               -- no foreign key
  number      INTEGER NOT NULL UNIQUE,        -- WISP_NUMBER
  assigned_at TEXT NOT NULL);
ALTER TABLE pane ADD COLUMN session_id TEXT;  -- its foreign key comes with migration 13
ALTER TABLE pane ADD COLUMN created_at TEXT;
CREATE INDEX pane_session ON pane(session_id);
```

The copy, in the same migration. The migration's time is written the way `Stamp` writes times, as migration 10 does (`strftime('%Y-%m-%dT%H:%M:%f', 'now') || '000000Z'`).
- **Sessions:** one per task row: `id` = `key` = the task's id; `tmux_name`, `stopped` and `last_window` are copied.
- **Snapshots:** one per task with `snapshot` set: `layout` = `snapshot` byte for byte, `taken_at` = `snapshot_at`, else the migration's time.
- **Port blocks:** one per task with `number` set. `assigned_at` = the migration's time, since wisp never recorded when a number was given.
- **Panes:** `session_id` = `task_id`, `created_at` = the migration's time.
- Nothing is dropped.

On the owner's database (read on 2026-12-10): 10 tasks, all `is_task = 1`; 10 snapshots; 8 numbers (`cut-noise` and `fix-paths` have none); no task stopped; `last_window` NULL everywhere; 72 panes; no broken references.

## Tables (migration 13)

```sql
CREATE TABLE task (                            -- built as task_new, then renamed
  id TEXT PRIMARY KEY, name TEXT NOT NULL UNIQUE, folder TEXT NOT NULL, about TEXT,
  migrate_rebuild INTEGER NOT NULL DEFAULT 0, migrate_finish INTEGER NOT NULL DEFAULT 0, migrate_name TEXT,
  created_at TEXT NOT NULL);
CREATE TABLE pane (                            -- built as pane_new, then renamed
  id TEXT PRIMARY KEY,                         -- tmux option @ws_pane
  session_id TEXT NOT NULL REFERENCES session(id) ON DELETE CASCADE,
  tmux_pane TEXT, window TEXT, created_at TEXT NOT NULL);
CREATE INDEX pane_session ON pane(session_id);
```

- `task.name` = `tmux_name`. It is the task's name: a task's own (`split-billing`), or an old-layout record's `repo/name`, as today.
- `task.created_at` = the oldest `created_at` of the task's worktrees, else the migration's time. The `migrate_*` columns stay until stage 6.
- `is_task` goes. Whether a worktree is in a task is derived: its task's folder isn't the worktree itself (`task.folder <> worktree.path`). An old-layout record's folder is its worktree (`task.Create`); a task's worktrees sit inside its folder. On the owner's database no row contradicts `is_task` under this rule.
- Rows keep their rowids: the picker lists panes in rowid order.

**What references `task(id)` and `pane(id)` today, and how each survives the rebuild:**

| Reference | On delete | After migration 13 |
|---|---|---|
| `worktree.task_id` → `"task"(id)` | NO ACTION | Unchanged; resolves to the new `task`. A task with a worktree still can't be deleted. |
| `pane.task_id` → `task(id)` | CASCADE | Gone with the column; `pane.session_id` → `session(id)` CASCADE replaces it. |
| `agent.task_id` → `task(id)` | CASCADE | Unchanged; resolves to the new `task`. |
| `agent.pane_id` → `pane(id)` | SET NULL | Unchanged; resolves to the new `pane`. |

This holds only with SQLite's documented order: create `task_new`, copy, `DROP TABLE task`, `ALTER TABLE task_new RENAME TO task`. Never rename the old table out of the way (`task` → `task_old`): with `legacy_alter_table` off, SQLite would rewrite `worktree`'s and `agent`'s references to point at `task_old`, and dropping it would leave them dangling. The runner has foreign keys off during a migration, so `DROP TABLE task` deletes nothing through `agent`'s CASCADE. Before committing, it fails the migration on any reference it broke (`store.go`, `apply` and `checkForeignKeys`). Migration 11 rebuilt `pane` the same way with `agent.pane_id` pointing at it. A rehearsal of both migrations on a scratch copy of the owner's database left `foreign_key_check` empty and `worktree`'s reference still naming `task` with NO ACTION.

## Review Focus

1. **Rename and migrate on stopped tasks.** A task whose session is stopped (`session.stopped = 1`, a snapshot, no tmux session) is renamed or migrated. Afterwards the task has its new `name`, its session has the new tmux name and is still stopped, and its snapshot's pane folders (and, for migrate, window names) moved in the same transaction. `wisp resume <new name>` rebuilds it from that snapshot. A failure in any part leaves task, session, snapshot and agents as they were.
2. **Restore after a reboot.** With no tmux server running, `restorable` finds every session whose snapshot came from the server that died last and isn't stopped, including snapshots migrated from `task.snapshot`. Rebuilding tags the session with its old `@ws_session` and registers each pane once under its old id and its session.
3. **A task whose setup never ran** has no port block. `wisp info` shows no number, its scripts and sessions get no `WISP_NUMBER`, remove stops no listeners and frees nothing, and rename and migrate don't touch ports. Its first setup takes the lowest free number. Two of the owner's tasks are like this.
4. **Two hooks registering panes at once.** Two processes registering the same new pane (tmux hooks and wisp itself, `registerPane`) leave one row, with its session and its first `created_at`. A `status.Set` that registers a pane it hasn't seen, racing a `pane.Register`, also leaves one row. Neither fails on the session's foreign key while the session exists.
5. **Rollback via `wisp-before-13.db`.** Opening a database at 11 with this build leaves `backups/wisp-before-13.db` at migration 11. The previous build refuses the migrated database and names migrations 12 and 13. Its `wisp db restore`, given no path, picks `wisp-before-13.db`, and the restored database lists the same tasks with the same numbers. Anything written after migrating is lost; the PR says so.
6. **A copy of the owner's real database** migrates and opens. Session, snapshot and port block counts match the task columns they came from, every task has a session, every pane's session exists, and `foreign_key_check` is empty.

---

### Task 33: Migration 12 creates and fills session, snapshot and port_block

**Files:**
- Modify: `gateway/sqlite/schema.go` (append migration 12, `session-snapshot-port-block`)
- Test: `gateway/sqlite/store_test.go`, new `gateway/sqlite/real_test.go`

**Interfaces:**
- Produces: the three tables and two pane columns above, filled. No Go code reads them yet.

- [ ] **Step 1:** Write `TestMigration12CopiesSessionsSnapshotsAndPortBlocks`. It builds a store at migration 11 with `openAt(t, p, 11)` and inserts:
  - task `a`: number 3, stopped, `last_window` `@2`, a snapshot with `snapshot_at`, and two panes;
  - task `b`: no number, no snapshot, one pane.

  It migrates to the latest and asserts:
  - 2 sessions, each with `id` = `key` = the task's id, and `tmux_name`, `stopped` and `last_window` copied;
  - 1 snapshot, for `a`, whose `layout` equals `task.snapshot` byte for byte, and whose `taken_at` equals `snapshot_at`;
  - 1 port block, `(a, 3)`, with `assigned_at` set;
  - each pane's `session_id` equals its `task_id`, and its `created_at` is set;
  - `task` still has all its columns, and `PRAGMA foreign_key_check` is empty.

  Also write:
  - `TestMigration12DatesASnapshotWithoutATimeByTheMigration`: a snapshot with `snapshot_at` NULL gets a `taken_at`;
  - `TestSessionKeyAndTmuxNameAreUnique`: inserting a second session with the same key, or the same tmux name, fails;
  - `TestPortBlockNumbersAreUnique`.
- [ ] **Step 2:** Run `go test ./gateway/sqlite -run 'TestMigration12|TestSessionKey|TestPortBlock' -count=1`. Expected: FAIL (no such table: session).
- [ ] **Step 3:** Append migration 12 with the DDL and the `INSERT … SELECT` copies described above. Its comment says why `key` and `port_block.task_id` have no foreign key.
- [ ] **Step 4:** Run the full suite. Expected: PASS.
- [ ] **Step 5:** Write `TestRealDatabaseMigrates` in `real_test.go`. It skips unless `WISP_TEST_DB` names a file. It copies that file into `t.TempDir()` (never opening the named file read-write), opens the copy, and logs the counts below. In the scratchpad, copy the owner's database with `.backup`, then run `WISP_TEST_DB=<scratch>/real.db go test ./gateway/sqlite -run TestRealDatabaseMigrates -count=1 -v`. Then check with `sqlite3 -readonly` against the migrated copy:
  - sessions = tasks (10 on 2026-12-10);
  - snapshots = tasks with a snapshot (10);
  - port blocks = tasks with a number (8), with the same numbers;
  - panes with no `session_id` = 0;
  - `PRAGMA foreign_key_check` is empty.

  Put the commands and their output in the report. Never touch the original.
- [ ] **Step 6:** Commit: `sqlite: migration 12 copies sessions, snapshots and port blocks out of task`.

### Task 34: Sessions and snapshots live in their own tables

**Files:**
- Modify: `domain-session/session/session.go`, `doc.go`; `domain-session/snapshot/snapshot.go` (or a new `store.go` beside it), `doc.go`; `domain-session/.deplint.rules.yml`; `domain-session/README.md`
- Modify: `domain-task/task/task.go` (`Create`, `CreateInTask`, `Delete` take the caller's transaction), `domain-task/task/import.go` (`Import`, `Adopt` take a save function)
- Modify: `command/task.go` (add, and its rollback; `session.Get` at :392), `command/import.go`, `command/store.go`, `command/remove.go` (:373), `command/rename.go` (`renameRecords`), `command/migrate.go` (`migrateRecords`, :899), `command/resume.go` (:62), `command/restore.go` (:128, :131, `restorable`)
- Test: `domain-session/session/session_test.go`, new `domain-session/snapshot/store_test.go`, `domain-task/task/*_test.go`, `command/rename_test.go`, `command/migrate_test.go`, `command/restore_test.go`, `command/remove_e2e_test.go`

**Interfaces:**
- Produces, in `domain-session/session` (session no longer imports snapshot):
  ```go
  type Session struct {
      ID, Key    string
      Name       string // tmux name
      Stopped    bool
      LastWindow string
  }
  func Create(tx sqlite.Execer, key, tmuxName string) (id string, err error) // id = key in this step
  func Get(st *sqlite.Store, id string) (Session, error)                   // zero Session when there's none
  func All(st *sqlite.Store) ([]Session, error)
  func Rename(tx sqlite.Execer, id, tmuxName string) error
  func SetStopped(tx sqlite.Execer, id string, stopped bool) error
  func Delete(tx sqlite.Execer, id string) error // its snapshot goes with it, and its panes after migration 13
  ```
  `Row`, `Save`, `MoveSnapshotDirs`, `MarkGone` and `LastDeadServer` leave `session`.
- Produces, in `domain-session/snapshot` (snapshot imports session; rules `session: ['-']`, `pane: [session]`, `snapshot: [session]`, `config: ['-']`):
  ```go
  func Get(st *sqlite.Store, sessionID string) (*Snapshot, error)        // nil when there's none
  func All(st *sqlite.Store) (map[string]Snapshot, error)                // by session id
  func Save(st *sqlite.Store, sessionID string, snap Snapshot) (bool, error)
  func MarkGone(st *sqlite.Store, live map[string]bool, server string) error
  func LastDeadServer(snaps map[string]Snapshot, current string) string
  func MoveDirs(tx sqlite.Tx, sessionID string, move func(dir string, agent bool) string,
      agentWindow func(window string) bool, window func(name string) string) (map[string]bool, error)
  ```
  - `Save` keeps today's rules: it writes only when the snapshot changed, and clears stopped (`session.SetStopped`), both in one transaction.
  - `MarkGone` reads `session.All` and the snapshots, and marks stopped through `session.SetStopped`.
  - `MoveDirs` is today's `MoveSnapshotDirs`; a session with no snapshot stays with none.
- Changes in `domain-task/task`:
  ```go
  func Create(tx sqlite.Tx, w *Worktree) error
  func CreateInTask(tx sqlite.Tx, w *Worktree, folder string) (newTask bool, err error)
  func Delete(tx sqlite.Tx, w *Worktree) (taskGone bool, err error)
  func Import(st *sqlite.Store, dir string, worktreeExists func(string) bool, save func(*Worktree) error, dryRun bool) (ImportReport, error)
  func Adopt(st *sqlite.Store, root string, isWorktree func(string) bool, repoOf func(string) string, save func(*Worktree) error, dryRun bool) (AdoptReport, error)
  ```
  They still write the task's name to `task.tmux_name`, and `is_task` and `stopped`, until Task 38 (Global Constraints).
- Produces, in `command/`, each one transaction:
  ```go
  func addRecords(st *sqlite.Store, w *task.Worktree, folder string) error // task.CreateInTask, then session.Create when newTask
  func saveOldLayout(st *sqlite.Store) func(*task.Worktree) error        // task.Create, session.Create(w.TaskID, w.Qualified()), SetStopped(w.Archived)
  func deleteRecords(st *sqlite.Store, w *task.Worktree) error            // task.Delete, then session.Delete when taskGone
  ```
  - `renameRecords` keeps `task.Rename`, which writes the task's name, and adds `session.Rename(tx, taskID, newSession)` for the session's tmux name. It calls `snapshot.MoveDirs`.
  - `migrateRecords` keeps `task.Migrate`, which writes the task's name, and adds `session.Rename(tx, taskID, m.Name)`. It calls `snapshot.MoveDirs`.
  - Remove and add's rollback call `deleteRecords`.
  - Import and Adopt get `saveOldLayout(st)`.
  - Restore, resume, add and migrate read snapshots through `snapshot.Get` or `snapshot.All`. `restorable` pairs `session.All` with `snapshot.All`.

- [ ] **Step 1: Write the failing tests.**
  - session: `TestCreateGivesTheSessionItsKeyAsItsID`, `TestCreateRefusesATakenTmuxName`, `TestRenameChangesOnlyTheTmuxName`, `TestSetStoppedAndGet`, `TestDeleteTakesTheSnapshotWithIt`.
  - snapshot: move `TestSaveWritesOnlyWhenTheSnapshotChanged`, `TestStoppedOnlyWhenTheSameServerLostTheSession`, `TestARenamedSessionIsntStopped`, both `TestLastDeadServer…` tests and the three `TestMoveSnapshotDirs…` tests (renamed `TestMoveDirs…`) from `session_test.go`, with fixtures that create the session through `session.Create`. Add `TestSaveClearsStopped` and `TestGetIsNilWithoutASnapshot`.
  - task: `TestCreateInTaskSaysWhenItMadeTheTask` (true for the first repo, false for the second); `TestDeleteSaysWhenTheTaskWentWithItsLastWorktree`.
  - command:
    - `TestRenameKeepsAStoppedSessionStoppedWithItsSnapshot`;
    - `TestMigrateMovesAStoppedTasksSnapshotUnderItsNewName`;
    - `TestAddingASecondRepoKeepsTheTasksOneSession`;
    - `TestRemovingTheLastWorktreeDeletesTheSessionAndSnapshot`;
    - `TestRemovingOneOfTwoWorktreesKeepsTheSession`;
    - `TestImportGivesEachOldRecordASessionStoppedWhenArchived`;
    - extend `TestRenameRollsBackWhenAPartFails` and `TestMigrateRollsBackWhenAPartFails` so a failure leaves `session` and `snapshot` as they were.
- [ ] **Step 2:** Run `go test ./domain-session/... ./domain-task/... ./command -count=1`. Expected: the new tests FAIL.
- [ ] **Step 3:** Implement. Change the rules file, then run `deplint diagram` to regenerate the README graph.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS. Then `grep -rn 'snapshot_at\|SET snapshot\|SET stopped\|SELECT snapshot' --include='*.go' .` outside `schema.go` and migration tests. Expected: no matches.
- [ ] **Step 5:** Commit: `session: sessions and snapshots live in their own tables`.

### Task 35: Port blocks belong to domain-setup/ports

**Files:**
- Create: `domain-setup/ports/ports.go`; modify `domain-setup/ports/doc.go`
- Modify: `domain-setup/runs/runs.go` (`Begin`, :59–82), `domain-setup/runs/doc.go`, `domain-setup/README.md`
- Modify: `domain-task/task/task.go` (`columns`, :153), `domain-task/task/lookup.go` (:24, :38): the number is read from `port_block`, with a comment saying it reads ports' table until the composer (stage 5)
- Modify: `command/remove.go` (`deleteRecords` frees the block)
- Test: new `domain-setup/ports/ports_test.go`, `domain-setup/runs/runs_test.go` (:282, :287, :315), `domain-task/task/lookup_test.go` (:12), `command/remove_e2e_test.go` (:41), `command/info_test.go`, `command/setup_test.go`

**Interfaces:**
- Produces:
  ```go
  // Take is the task's number, giving it the lowest free one first if it has
  // none, in the caller's transaction.
  func Take(tx sqlite.Tx, taskID string, now time.Time) (int, error)
  // Free gives the task's block back; a task with none is fine.
  func Free(tx sqlite.Execer, taskID string) error
  ```
  `ports` imports nothing in the domain (rule `ports: ['-']`).
- `runs.Begin` calls `ports.Take(tx, t.TaskID, now)` in its transaction and stops writing `task.number`. `Target.Number` is filled from it.
- `task.Worktree.Number` and `task.Task.Number` keep their meaning: 0 until the task's first setup.
- `deleteRecords` calls `ports.Free(tx, w.TaskID)` when `taskGone`.

- [ ] **Step 1:** Write the failing tests:
  - `TestTakeGivesTheLowestFreeNumber`: tasks get 1 and 2; after `Free` of 1, a third task gets 1;
  - `TestTakeKeepsATasksNumber`: a second `Take` returns the same number and keeps `assigned_at`;
  - `TestFreeWithoutABlockIsFine`;
  - `TestTwoTakesAtOnceGetDifferentNumbers`: two stores on one file, two tasks, at once;
  - `TestRemovingTheLastWorktreeFreesThePortBlock` and `TestRemovingOneOfTwoWorktreesKeepsThePortBlock`;
  - `TestATaskWhoseSetupNeverRanHasNoNumber`: `GetTask` and `Members` give 0, `numberLine(0)` prints as today, `sessionEnv` has no `WISP_NUMBER`.

  Move `TestFirstSetupTakesTheLowestFreeNumber` and the fixtures that set `task.number` onto `port_block`.
- [ ] **Step 2:** Run `go test ./domain-setup/... ./domain-task/... ./command -count=1`. Expected: the new tests FAIL.
- [ ] **Step 3:** Implement. SQLite needs a `WHERE` on an `INSERT … SELECT` that has an upsert clause (`WHERE true`).
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS. `grep -rnE 'UPDATE task SET number|number FROM task|FROM task WHERE number' --include='*.go' .` outside `schema.go` and the migration tests. Expected: no matches.
- [ ] **Step 5:** Commit: `ports: a task's number is its port block`.

### Task 36: Panes belong to sessions

**Files:**
- Modify: `domain-session/pane/pane.go` (`Register` :14, `Insert` :27), `domain-session/pane/doc.go`
- Modify: `domain-status/status/status.go` (`Set` history :237, `SessionPanes` :314, `query` :356, `Queue` :414), `domain-status/status/doc.go`
- Modify: `domain-agent/agent/records.go` (`List` :249, `SessionResumes` :429, `resumes` :436)
- Modify: `command/actor.go` (:48)
- Test: new `domain-session/pane/register_test.go`, `domain-status/status/status_test.go`, `domain-agent/agent/records_test.go`, `command/actor_test.go`, `command/status_test.go`

**Interfaces:**
- `pane.Register(st, p Pane) error` and `pane.Insert(tx, p Pane) error` keep their signatures.
  - They write `session_id` = `p.SessionID` and `created_at` = now on insert. Until Task 38 they also write `task_id` with the same value.
  - Registering again updates only `tmux_pane` and `window`. `session_id` and `created_at` keep their first values.
- Every reader that keys panes by task reads `p.session_id`:
  - `status.Pane.SessionID` and `agent.Listed.SessionID` are the pane's session;
  - `status.SessionPanes(st, sessionID)` and `agent.SessionResumes(st, sessionID)` filter on it. Their callers pass a task id, which is the session id in this step.
- The tmux name in `status_history.task`, in `status.Queue` and in `currentActor` comes from `session.tmux_name`, joined on `p.session_id`, with the cross-owner comment.

- [ ] **Step 1:** Write the failing tests:
  - `TestRegisterRecordsThePanesSessionAndCreationTime`;
  - `TestRegisteringAgainKeepsTheSessionAndCreationTime`;
  - `TestTwoRegistrationsOfOnePaneAtOnceLeaveOneRow`: two stores on one file, a goroutine each, registering the same new pane id 20 times; no error, one row, one `created_at`;
  - `TestSetAndRegisterOfANewPaneAtOnceLeaveOneRow`: `status.Set` with a `SessionID` for an unregistered pane, racing `pane.Register`;
  - `TestSessionPanesFollowsTheSessionColumn` and `TestSessionResumesFollowsTheSessionColumn`: a fixture whose pane has `task_id` ≠ `session_id` (two tasks), so only a reader of `session_id` passes;
  - `TestHistoryNamesThePanesSession`, `TestQueueNamesThePanesSession` and `TestActorTaskIsThePanesSessionName`: the session's tmux name differs from `task.tmux_name` in the fixture.
- [ ] **Step 2:** Run `go test ./domain-session/... ./domain-status/... ./domain-agent/... ./command -count=1`. Expected: the new tests FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS. `grep -rn 'p\.task_id\|pane.*task_id' --include='*.go' .` outside `schema.go`, the migration tests and `pane.go`'s interim write. Expected: no matches.
- [ ] **Step 5:** Commit: `pane: a pane belongs to its session`.

### Task 37: Old-layout records are told apart without is_task

**Files:**
- Modify: `domain-task/task/task.go` (`columns` :157; `CreateInTask`'s check :119–130), `domain-task/task/rename.go` (`RenameConflicts` :49), `domain-task/task/migrate.go` (delete `MigrateUnfinished`, :125–142, which has no callers), `domain-task/task/doc.go`, `domain-task/README.md`
- Modify: `pick/data.go` (:213)
- Test: `domain-task/task/task_test.go`, `rename_test.go`, `multi_test.go`

**Interfaces:**
- No signature changes. Behind them:
  - `Worktree.InTask` is `task.folder <> worktree.path`.
  - "A session called X exists and isn't a task" (`CreateInTask`) and "a task called X exists, and the bare name would mean it" (`RenameConflicts`) use the same rule.
  - The task's name is still read from `task.tmux_name` (Global Constraints); Task 38 moves it to `task.name`.
- `pick.Load` builds its session id → tmux name map from `session` (`id`, `tmux_name`): it matches live tmux sessions, so it wants the session's name. pick may not import `domain-session` (root rules), so it keeps its raw SQL, with the cross-owner comment.
- After this task nothing reads `task.is_task`, `task.stopped`, `task.number`, `task.snapshot`, `task.snapshot_at`, `task.last_window` or `pane.task_id`. The task code still reads `task.tmux_name` as the task's name.

- [ ] **Step 1:** Write the failing tests. Each fixture makes `is_task` disagree with the folder rule, so only a reader of the rule passes:
  - `TestAWorktreeIsInATaskWhenItsFolderIsntTheTasks`: `is_task` = 0, folder ≠ path → `InTask`;
  - `TestAnOldLayoutRecordIsNotInATask`: `is_task` = 1, folder = path → not `InTask`;
  - `TestRenameConflictsSeesATaskNamedLikeTheBareName`: the named task has `is_task` = 0 and a folder that isn't its worktree;
  - `TestCreateInTaskRefusesASessionThatIsntATask`: the existing record has `is_task` = 1 and its worktree as its folder;
  - `TestLoadNamesSessionsByTheirTmuxName`: `session.tmux_name` differs from `task.tmux_name`, and the picker shows the session's.
- [ ] **Step 2:** Run `go test ./domain-task/... ./pick ./command -count=1`. Expected: the new tests FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS. The list test from 3e-1 (M1) still passes with all fields asserted. Then `grep -rnE 'is_task|snapshot_at' --include='*.go' . | grep -v _test.go` outside `schema.go`. Expected: only the interim writes in `task.go` and `migrate.go`.
- [ ] **Step 5:** Commit: `task: tell old-layout records apart by their folder`.

### Task 38: Migration 13 rebuilds task and pane

**Files:**
- Modify: `gateway/sqlite/schema.go` (append migration 13, `task-pane-columns-moved`)
- Modify: `domain-task/task/task.go` (`Create` :83, `CreateInTask` :119–123, `columns` :155), `domain-task/task/lookup.go` (:24, :38), `domain-task/task/rename.go` (`RenameConflicts` :42, :49; `Rename` :65–91), `domain-task/task/migrate.go` (`Migrate` :61), `domain-session/pane/pane.go` (the interim `task_id` write)
- Modify: `command/rename.go` (`renameRecords`' call to `task.Rename`)
- Modify: every test fixture in the appendix's last table
- Test: `gateway/sqlite/store_test.go`, `gateway/sqlite/real_test.go`, `gateway/sqlite/backup_test.go`

**Interfaces:**
- Changes:
  ```go
  func Rename(tx sqlite.Tx, taskID, newName, newTaskName, oldFolder, newFolder string) error // newSession becomes newTaskName
  ```
  - `Rename` writes `task.name` = `newTaskName` and `folder`. `renameRecords` passes the same value to `session.Rename` in its transaction, as since Task 34.
  - `Create` inserts `(id, name, folder, created_at)` with `name` = `w.Qualified()`, and `CreateInTask` with `name` = `w.Name`. `created_at` = `Stamp(w.CreatedAt)`: a task is as old as its first worktree, the rule the migration fills by.
  - `Migrate` sets `name` = `m.Name`, `folder` and `migrate_finish`.
  - Every read of the task's name reads `task.name`: `columns` (`Worktree.TaskName`), `GetTask`, `FindTask`, `CreateInTask`'s lookup and both `RenameConflicts` checks.
  - `pane.Register` and `Insert` stop writing `task_id`.
- Produces: the `task` and `pane` tables above.

- [ ] **Step 1:** Write the failing tests:
  - `TestMigration13LeavesTaskAndPaneWithTheirOwnColumns`: `PRAGMA table_info` lists exactly `id, name, folder, about, migrate_rebuild, migrate_finish, migrate_name, created_at` for `task` and `id, session_id, tmux_pane, window, created_at` for `pane`;
  - `TestMigration13KeepsTheReferencesToTask`:
    - `PRAGMA foreign_key_list(worktree)` names `task(id)` with NO ACTION;
    - `agent`'s names `task(id)` with CASCADE and `pane(id)` with SET NULL;
    - deleting a task that still has a worktree fails;
    - deleting a task with no worktree deletes its agents;
    - `foreign_key_check` is empty;
  - `TestMigration13CopiesEachTasksName`: `task.name` equals the old `tmux_name`, for a task and an old-layout record (`backend/feat`); a second task with the same name fails the UNIQUE;
  - `TestRenameWritesTheTasksNameAndTheSessionsTmuxName`: after `renameRecords`, `task.name` and `session.tmux_name` both hold the new name, and a failure in either leaves both as they were;
  - `TestMigration13DatesEachTaskByItsOldestWorktree`: two worktrees give the older time; a task with none gets the migration's time;
  - `TestMigration13KeepsPaneRowOrder`: rowids survive;
  - `TestDeletingASessionTakesItsPanes`: the panes go, and their agents' `pane_id` becomes NULL;
  - `TestMigration13TopsUpWhatMigration12Missed`: on a store at 12, add a task with no session row, a snapshot only in `task.snapshot`, a number only in `task.number`, and a pane with NULL `session_id` and `created_at`, as a build from the middle of this branch could. After 13 each is in its new table;
  - `TestOpeningAt11BacksUpBefore13`: opening a store at 11 leaves `backups/wisp-before-13.db`, whose newest migration is 11.
- [ ] **Step 2:** Run `go test ./gateway/sqlite -run 'TestMigration13|TestDeletingASession|TestOpeningAt11' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Append migration 13:
  - First, top up: the copies of migration 12, each limited to rows missing from the new table (`WHERE NOT EXISTS`), and `UPDATE pane SET session_id = COALESCE(session_id, task_id), created_at = COALESCE(created_at, <now>)`.
  - Then rebuild `task`, then `pane`, each the SQLite way: create `<name>_new`, copy with rowids, `DROP TABLE <name>`, `ALTER TABLE <name>_new RENAME TO <name>`.
  - Then recreate `pane_session`.
  - The comment names the four references in the table above, and why the old table is never renamed away.

  Then change the task and pane code above, and move every fixture in the appendix onto `session`, `port_block` and `pane.session_id`.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS. Then grep for the dropped columns outside `schema.go` and the migration tests: `tmux_name` on `task` (only `name` now), `is_task`, `snapshot_at`, `task.number`, `p.task_id`, `INSERT INTO pane (id, task_id`. Expected: none.
- [ ] **Step 5:** On a fresh `.backup` copy of the owner's database, run `TestRealDatabaseMigrates` (extended to 13) and check with `sqlite3 -readonly`:
  - 10 tasks, each with a session (`SELECT COUNT(*) FROM task WHERE id NOT IN (SELECT key FROM session)` = 0), and each `task.name` equal to its session's `tmux_name`;
  - pane count as before, each with an existing session;
  - `task.created_at` equal to each task's oldest worktree's;
  - `foreign_key_check` empty, and `worktree`'s foreign key naming `task`.

  Put the commands and output in the report.
- [ ] **Step 6:** Commit: `sqlite: migration 13 drops the task and pane columns that moved to their owners`.

### Task 39: Rehearsal on the real database, rollback and docs

**Files:**
- Modify: `README.md` (Install: the rollback example names `wisp-before-13.db`; State: tasks, their tmux sessions and snapshots, each task's port block)
- Modify: `domain-session/README.md`, `domain-setup/README.md` (drop "Until the schema split, the port block is the task table's number column"), `domain-task/README.md`, and each touched folder's `doc.go`
- Modify: `docs/design/2026-12-10-wisp-stage-3e-schema-split-plan.md` (mark tasks 2 and 3 done, naming this plan), in the docs repo, committed on its own

- [ ] **Step 1: Same output before and after.** In the scratchpad, take two `.backup` copies of the owner's database. Build the previous build from `origin/main` into the scratchpad (`git archive origin/main | tar -x -C <scratch>/old`, then `go build` there), and build this branch. In a sandbox (`HOME`, `XDG_STATE_HOME`, `WISP_TMUX_SOCKET` in the scratchpad, `WISP_NOTIFIER=off`), run `wisp list --all`, then `wisp info <task>` for each of the 10 tasks: the old build on copy A, the new build on copy B. Expected: `diff` is empty, apart from live tmux state, which is empty in both sandboxes. Run nothing else on these copies (Global Constraints).
- [ ] **Step 2: Restore after a reboot.** On copy B, run `restorable` through a test that skips unless `WISP_TEST_DB` is set (`TestRealDatabaseRestorable` in `command/`), with an empty private tmux server. Expected: it returns every session whose snapshot is from the newest server and isn't stopped, the same set `sqlite3 -readonly` finds on copy A from `task`.
- [ ] **Step 3: Rollback.** On copy B:
  - check that `backups/wisp-before-13.db` exists, and `sqlite3 -readonly` reads 11 as its newest migration;
  - run the old build's `wisp list`. Expected: it refuses, naming `12_session-snapshot-port-block` and `13_task-pane-columns-moved`;
  - run the old build's `wisp db restore` with no path. Expected: it puts back `wisp-before-13.db`;
  - run its `wisp list --all`. Expected: the same output as copy A.

  Put the commands and output in the report.
- [ ] **Step 4:** Update the READMEs, `doc.go` files and the parent plan. Run `deplint diagram`. Expected: no tracked change beyond the README graphs Task 34 already regenerated.
- [ ] **Step 5:** Run the full suite, deplint and lint. Expected: PASS.
- [ ] **Step 6:** Commit: `docs: sessions, snapshots and port blocks have their own tables`. The PR body says how to roll back: install the previous build, then `wisp db restore ~/.local/state/wisp/backups/wisp-before-13.db`. It also says that anything recorded after migrating is lost.

---

## Appendix: SQL inventory

Every statement on `origin/main` (`fbe63f5`) that reads or writes a moving `task` column (`tmux_name`, `number`, `stopped`, `last_window`, `snapshot`, `snapshot_at`, `is_task`) or `pane.task_id`, outside `gateway/sqlite/schema.go` and `prototype/` (untracked). Lines are as of `fbe63f5`. In the task code, `task.tmux_name` is the task's name: it stays where it is until migration 13 and becomes `task.name` there. Everywhere else a read of it is the session's tmux name, and moves to `session.tmux_name`. "Task" is the task in this plan that moves the statement.

### Writes

| File:line | Function | Columns | Callers | Task |
|---|---|---|---|---|
| `domain-task/task/task.go:83` | `Create` (`INSERT INTO task`) | `tmux_name`, `stopped` | `task.Import` (`import.go:111`), `task.Adopt` (`import.go:188`) ← `command/import.go:36, 76`, `command/store.go:28, 41` | 34 composes; 38 writes `name`, drops `stopped` |
| `domain-task/task/task.go:123` | `CreateInTask` (`INSERT INTO task`) | `tmux_name`, `is_task` | `command/task.go:304` (add) | 34 composes; 38 writes `name`, drops `is_task` |
| `domain-task/task/task.go:242` | `Delete` (`DELETE FROM task`; today takes session, snapshot and number with the row) | all | `command/task.go:308, 314` (add's rollback), `command/remove.go:373` | 34, 35 |
| `domain-task/task/rename.go:89` | `Rename` | `tmux_name` | `command/rename.go:189` (`renameRecords`) | 34 composes; 38 writes `name` |
| `domain-task/task/migrate.go:61` | `Migrate` | `tmux_name`, `is_task` | `command/migrate.go:819` (`migrateRecords`) | 34 composes; 38 writes `name`, drops `is_task` |
| `domain-session/session/session.go:36` | `Save` (unchanged snapshot) | `stopped` | `command/restore.go:128` (snapshot loop) | 34 |
| `domain-session/session/session.go:45` | `Save` | `snapshot`, `snapshot_at`, `stopped` | `command/restore.go:128` | 34 |
| `domain-session/session/session.go:82` | `MoveSnapshotDirs` | `snapshot` | `command/rename.go:193`, `command/migrate.go:822` | 34 |
| `domain-session/session/session.go:100` | `MarkGone` | `stopped` | `command/restore.go:131` | 34 |
| `domain-setup/runs/runs.go:74–77` | `Begin` (lowest free number) | `number` | `command/setup.go:266` (`beginSetupRun` ← `setup.go:96, 117, 200, 248`) | 35 |
| `domain-session/pane/pane.go:17` | `Register` (upsert) | `pane.task_id` | `command/status.go:140` (`registerPane`), `:498`; `command/restore.go:507` | 36, 38 |
| `domain-session/pane/pane.go:28` | `Insert` | `pane.task_id` | `domain-status/status/status.go:207` (`Set`) | 36, 38 |
| `domain-status/status/status.go:236–237` | `Set` (`INSERT INTO status_history`, task name by `pane.task_id` → `task.tmux_name`) | `pane.task_id`, `tmux_name` | `command/status.go:187`; `status.Detach` (`status.go:324`) ← `command/status.go:475` | 36 |

### Reads

| File:line | Function | Columns | Callers | Task |
|---|---|---|---|---|
| `domain-task/task/task.go:119` | `CreateInTask` (find the task by name) | `tmux_name`, `is_task` | `command/task.go:304` | 37 (`is_task`), 38 (`name`) |
| `domain-task/task/task.go:152–157` | `columns`, read by `scan` and `query` | `number` (:153), `tmux_name` (:155), `is_task` (:157) | `Members` (:148), `Resolve` (:197–205), `List` (:226) ← `command/complete.go`, `hook_router.go`, `list.go`, `migrate.go` (6), `prune.go`, `remove.go` (3), `rename.go`, `restore.go` (2), `target.go` (4), `task.go` (4); `pick/data.go`; `task.Import` and `Adopt` through `Resolve` | 35 (`number`), 37 (`is_task`), 38 (`name`) |
| `domain-task/task/lookup.go:24` | `GetTask` | `tmux_name`, `number` | `command/target.go:142, 218`, `command/title.go:59`, `command/migrate.go:871` | 35 (`number`), 38 (`name`) |
| `domain-task/task/lookup.go:38` | `FindTask` | `tmux_name`, `number` | `command/target.go:158`, `command/migrate.go:478` | 35 (`number`), 38 (`name`) |
| `domain-task/task/rename.go:42` | `RenameConflicts` (another task with the new name) | `tmux_name` | `command/rename.go:69` | 38 (`name`) |
| `domain-task/task/rename.go:49` | `RenameConflicts` (bare name means a task) | `tmux_name`, `is_task` | `command/rename.go:69` | 37 (`is_task`), 38 (`name`) |
| `domain-task/task/migrate.go:128` | `MigrateUnfinished` | `tmux_name` (`ORDER BY`) | none; deleted | 37 |
| `domain-session/session/session.go:59` | `MoveSnapshotDirs` | `snapshot` | as above | 34 |
| `domain-session/session/session.go:120` | `query`, read by `Get` (:108) and `All` (:117); `Save` and `MarkGone` read through them | `tmux_name`, `folder`, `snapshot`, `snapshot_at`, `stopped` | `Get` ← `command/resume.go:62`, `command/task.go:392`, `command/migrate.go:899`; `All` ← `command/restore.go:648` (`restorable`) | 34 |
| `domain-setup/runs/runs.go:80` | `Begin` | `number` | as above | 35 |
| `domain-status/status/status.go:314` | `SessionPanes` | `pane.task_id` | `command/info.go:74`, `command/migrate.go:639`, `command/status.go:636` | 36 |
| `domain-status/status/status.go:356` | `query`, read by `Get` (:285), `ByTmuxPane` (:294), `Live` (:303), `Placed` (:308), `SessionPanes` (:313), `WindowIcon` (:385) | `pane.task_id` (as `Pane.SessionID`) | `command/status.go:194, 353, 479, 486, 628, 632`; `WindowIcon` ← `command/status.go:205` | 36 |
| `domain-status/status/status.go:414` | `Queue` | `pane.task_id`, `tmux_name` | `command/status.go:393, 601` | 36 |
| `domain-agent/agent/records.go:249` | `List` | `pane.task_id` (as `Listed.SessionID`) | `pick/data.go:259` | 36 |
| `domain-agent/agent/records.go:429` | `SessionResumes` | `pane.task_id` | `command/restore.go:344` | 36 |
| `domain-agent/agent/records.go:436` | `resumes`, read by `Recorded` (:423) and `SessionResumes` | `pane.task_id` | `Recorded` ← `command/restore.go:137, 361` | 36 |
| `command/actor.go:48` | `currentActor` | `pane.task_id`, `tmux_name` | `command/rename.go:149`, `resume.go:49`, `task.go:205`, `archive.go:38`, `about.go:45, 63`, `remove.go:65, 255`, `setup.go:212`, `migrate.go:731`, `hook_router.go:226`, `title.go:30` | 36 |
| `pick/data.go:213` | `Load` (session id → tmux name) | `tmux_name` | `command/list.go:65`, `command/pick.go:57` | 37 |

`last_window` has no reader or writer outside `schema.go`. Statements on `agent.task_id` (`domain-agent/agent/records.go:143, 184, 347`; `command/rename.go:221`) and `worktree.task_id` don't move in this step.

### Go code that reads the moving fields

These hold no SQL, but they read what the statements above fill. Their meaning must not change.

| File:line | Reads | Task |
|---|---|---|
| `command/remove.go:315–316` | `ws.Number` (stop listeners on the block) | 35 |
| `command/setup.go:257, 270, 287, 296` | `w.Number` (`setupTarget`, `beginSetupRun`, `setupEnv`, `sessionEnv`) | 35 |
| `command/info.go:48` | `t.Task.Number` | 35 |
| `command/restore.go:663` | `r.Snapshot`, `r.Stopped` (`restorable`) | 34 |
| `command/{rename,migrate,remove,restore,target,task}.go` | `w.InTask` (rename.go:63, 70; migrate.go:365, 391, 401, 411, 421, 442, 521, 785, 797; remove.go:215, 299, 381; restore.go:446; target.go:134; task.go:80, 285) | 37 |

### Test fixtures that write or read the moving columns

Task 38 moves each onto `task.name`, `session`, `snapshot`, `port_block` and `pane.session_id`. A fixture a moved reader depends on moves in that reader's task. The migration tests in `gateway/sqlite/store_test.go` build old schemas on purpose and stay as they are.

| File:line | What |
|---|---|
| `domain-task/task/task_test.go:48` | reads `tmux_name` from `task` |
| `domain-task/task/lookup_test.go:12` | sets `task.number` |
| `domain-task/task/rename_test.go:36, 39, 58` | sets and reads `task.snapshot`; inserts a pane by `task_id` |
| `domain-agent/agent/records_test.go:26, 34` | inserts a task with `tmux_name`; a pane by `task_id` |
| `domain-agent/conversation/conversation_test.go:24, 33` | the same |
| `domain-session/session/session_test.go:23, 196` | inserts a task with `tmux_name`; reads `task.snapshot` |
| `domain-setup/runs/runs_test.go:29, 287, 315` | inserts a task with `tmux_name`; reads `task.number`; deletes the task to free its number |
| `command/about_test.go:22`, `add_e2e_test.go:66`, `agent_e2e_test.go:308`, `remove_e2e_test.go:222`, `setup_test.go:150` | find a task by `task.tmux_name` |
| `command/migrate_e2e_test.go:311, 334`, `migrate_fix_e2e_test.go:199, 251` | update `task` by `tmux_name` |
| `command/remove_e2e_test.go:41` | sets `task.number` |
| `command/status_test.go:396–397, 478–480` | insert panes by `task_id`, finding the task by `tmux_name` |
| `command/move_test.go:66, 70` | inserts a task with `tmux_name`; panes by `task_id` |
| `command/rename_test.go:74, 77, 103` | sets `task.snapshot`; a pane by `task_id`; reads `tmux_name` and `snapshot` |
| `command/migrate_test.go:207` | reads `task.snapshot` |
| `command/restore_test.go:263, 359` | inserts a task with `tmux_name`; reads panes by `task_id` |
| `command/rename_e2e_test.go:30` | inserts a pane by `task_id` |
| `gateway/sqlite/backup_test.go:83, 130, 155, 194` | insert tasks with `tmux_name` (297 and 400 insert into `tasks` at an old schema, and stay) |
| `gateway/sqlite/move_test.go:17, 49` | inserts a task with `tmux_name`, and reads it back |
