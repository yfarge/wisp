# wisp stage 3e-2, step 3: worktrees and task members

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Move the `worktree` table's reads and writes out of `domain-task/task` into `domain-worktree/worktree`. Record which task each worktree is in in the design's `task_member` table, owned by `domain-task/members`. Remove deletes a worktree's setup runs through `domain-setup/runs`.

**Architecture:** Migration 14 creates `task_member` and fills it from `worktree.task_id`. Then the code moves:
- `runs.DeleteFor` first;
- then worktree's own reads and writes;
- then `members`, with `task` building `task.Worktree` from worktree, members, task and port block, and `command/` composing every write in one transaction.

Migration 15 rebuilds `worktree` without `task_id`. Both migrations ship in one build, so the backup taken before migrating is `wisp-before-15.db`, which holds the database at migration 13.

**Tech Stack:** Go 1.26, `modernc.org/sqlite`, the existing migration list in `lib/gateway/sqlite/schema.go`.

**Spec:** `docs/design/2026-12-09-wisp-layered-architecture-design.md`:
- "Domains and what each owns": `worktree`, `members` ("the task owns the link"), `runs`;
- "Inside a domain";
- "Ids";
- "Data model": the `task_member` and `worktree` rows, and the note "`worktree.task_id` moves to `task_member`".

The parent plan is `2026-12-10-wisp-stage-3e-schema-split-plan.md` (task 4). The previous step is `2026-12-11-wisp-stage-3e2-2-sessions-plan.md`, which this plan follows in shape. The SQL inventory is the appendix.

**Starts after:** PR #24 is merged (`origin/main` at `504d187`) and installed, and the owner's database is at migration 13. Branch `arch/3e2-3-worktrees` from `origin/main`. Paths below are from the repo root. Shared packages are under `lib/`.

## Decisions

1. **`worktree.task_id` goes (migration 15).** The design's model governs. Its `worktree` row has no task column, and its note says the column moves to `task_member`. domain-worktree's README says it "knows nothing of tasks". If the column stayed, it would be a second record of membership that someone has to keep in step with `task_member`.
   - Alternative considered and rejected: keep it as a plain id with no foreign key, the way a lower domain may store a higher domain's id ("Ids").
2. **The rule for "is this worktree in a task" stays `task.folder <> worktree.path`, and domain-task decides it.** domain-task owns `task.folder`.
   - It reads the worktree's path through `domain-worktree/worktree`, in Go, and no longer joins `worktree` in SQL.
   - "This task holds a worktree outside its folder" (today `taskHasWorktreeOutsideFolder`) works the same way, through `members.WorktreesOf` and `worktree.ForIDs`.
   - After this step, domain-task reads only one table it doesn't own: `port_block`, for the number. That read is already marked "until the composer (stage 5)".
3. **`task_member` has `worktree_id TEXT PRIMARY KEY REFERENCES worktree(id)` and `task_id TEXT NOT NULL REFERENCES task(id)`, both NO ACTION, with an index on `task_id`.**
   - A worktree is in exactly one task, as `worktree.task_id NOT NULL` says today.
   - Because neither key cascades, a task with members can't be deleted (today's guarantee), and neither can a worktree with a member row. If remove forgets to unlink a worktree, it fails loudly instead of leaving a dangling row.
   - `setup_run.worktree_id` keeps its `ON DELETE CASCADE` as a backstop. Remove deletes runs explicitly.
4. **The domain-task rules invert: `task: [members]`, `members: ['-']`** (today `members: [task]`).
   - `members` is only the link (add, remove, read).
   - `task` builds `task.Worktree` from it, so `task.List`, `task.Members`, `task.Resolve` and `task.Worktree` keep their signatures for every caller.
   - The other way round would move those functions into `members` and change about 30 call sites.
5. **`task.Worktree` keeps its flat fields.** It does not embed `worktree.Worktree`, so its 44 composite literals (most of them in tests) still compile. `(*task.Worktree).WorktreeRow()` gives the worktree's own fields, for the composing commands. The composer replaces `task.Worktree` in stage 5.
6. **`SetArchived` and `Touch` move to `domain-worktree/worktree` and take worktree ids.** The commands look up the task's ids with `members.WorktreesOf`. A task with no members changes nothing.
7. **Until migration 15 runs, `worktree.Insert` takes a `legacyTaskID` and writes it to `worktree.task_id`, which is `NOT NULL`.** Task 44 removes the parameter along with the column.
8. **A worktree with no `task_member` row is left out of `task.List` and `task.Members`, and `task.Resolve` reports it as not found.** wisp never writes such a row. A build from the middle of this branch could leave one, and migration 15 gives it a member row from `worktree.task_id`.
9. **Not in this step:** `display_id` and `added_by` on `worktree` (the qid step and later), and sqlc (parent task 5).

## Global Constraints

- No user-visible change.
  - These commands behave as before: the picker, `wisp list`, `info`, `explain`, `add`, `remove`, `rename`, `migrate`, `archive`, `resume`, `restore`, `prune`, `setup`, `import`, and adopting.
  - Every error message stays word for word: `worktree '<repo>/<name>' already exists`, `a session called '<name>' exists and isn't a task`, `worktree '<name>' not found`, `'<name>' is in more than one repo; use one of: …`, and `RenameConflicts`' lines.
- Table names are singular: `task_member`.
- Migrations are appended to `migrations` in `lib/gateway/sqlite/schema.go`.
  - Never edit or renumber migrations 1–13, including their comments that name `worktree.task_id`. There are no down-migrations.
  - Rollback means installing the previous build and restoring `backups/wisp-before-15.db`, which holds the database at migration 13.
  - Leave the runner as it is: it turns foreign keys off for a migration, fails the migration on any reference it broke (`apply`, `checkForeignKeys` in `store.go`), and backs up before migrating (`backupBefore`).
- Each table is written only by its owner:
  - `worktree`: `domain-worktree/worktree`;
  - `task_member`: `domain-task/members`;
  - `task`: `domain-task/task`;
  - `setup_run`: `domain-setup/runs`.

  SQL reads across owners are allowed until the composer exists (stage 5), and each one gets a comment saying so.
- **Old columns are written until migration 15.** `worktree.Insert` writes `worktree.task_id` (Decision 7). After Task 43, nothing reads it. Task 44 drops it.
- `command/` composes each write that touches several domains in one transaction (`addRecords`, `saveOldLayout`, `deleteRecords`, `renameRecords`, `migrateRecords`). Workflows move these into `domain-orchestration` in stage 6.
- In `command/`, import `domain-task/members` as `taskmembers`. Local variables called `members` (for example `rename.go:70`, `remove.go:302`) would shadow the package.
- These pass at every commit: `go run ./tools/deplint lint`, `go run ./tools/deplint diagram` (leaving no change to tracked files beyond the READMEs a task regenerates), `go test ./... -count=1`, and `golangci-lint` 2.15.0.
- Never touch `~/.local/state/wisp`, except to read it with `sqlite3 -readonly`. Real-data checks run on a copy made with `sqlite3 -readonly ~/.local/state/wisp/wisp.db ".backup <scratch>/real.db"` in `/private/tmp/claude-501/s/345525796130/scratchpad`, and the copy is opened read-write only there.
- **Only these commands run against a copy of the real database:** `wisp list`, `wisp info` and `wisp explain`. The copy's worktree paths and task folders are the owner's real folders, so rename, migrate, remove, resume and setup would move or delete real work.
- Never signal a process you didn't start, and never run tmux against the default server. Sandboxes set `HOME`, `XDG_STATE_HOME` and `WISP_TMUX_SOCKET` inside the scratchpad, and `WISP_NOTIFIER=off`.

## Tables

```sql
-- migration 14, "task-member"
CREATE TABLE task_member (
  worktree_id TEXT PRIMARY KEY REFERENCES worktree(id),  -- a worktree is in one task
  task_id     TEXT NOT NULL REFERENCES task(id));
CREATE INDEX task_member_task ON task_member(task_id);
INSERT INTO task_member (worktree_id, task_id) SELECT id, task_id FROM worktree;

-- migration 15, "worktree-task-moved": built as worktree_new, then renamed
CREATE TABLE worktree (
  id TEXT PRIMARY KEY, repo TEXT NOT NULL, repo_name TEXT NOT NULL, name TEXT NOT NULL,
  path TEXT NOT NULL, archived INTEGER NOT NULL DEFAULT 0, adopted INTEGER NOT NULL DEFAULT 0,
  missing INTEGER NOT NULL DEFAULT 0, created_at TEXT NOT NULL, last_activity_at TEXT,
  UNIQUE (repo, name));
CREATE INDEX worktree_name ON worktree(name);
```

Migration 15 first tops up `task_member` with each worktree that has no row (`SELECT id, task_id FROM worktree WHERE NOT EXISTS …`). Then it rebuilds the table SQLite's way, as migration 13 did:
1. create `worktree_new`;
2. copy the rows with their rowids;
3. `DROP TABLE worktree`;
4. `ALTER TABLE worktree_new RENAME TO worktree`.

Never rename the old table out of the way first.

**What references `worktree(id)` and `task(id)`, and how each survives:**

| Reference | On delete | After migration 15 |
|---|---|---|
| `worktree.task_id` → `task(id)` | NO ACTION | Goes with the column. `task_member.task_id` → `task(id)` NO ACTION replaces it: a task with a member can't be deleted. |
| `setup_run.worktree_id` → `worktree(id)` | CASCADE | Unchanged. It resolves to the new `worktree`. |
| `task_member.worktree_id` → `worktree(id)` | NO ACTION | New in 14. It resolves to the new `worktree`. |
| `agent.task_id` → `task(id)` | CASCADE | Untouched. |

The owner's database, read on 2026-12-10 at migration 13:
- 7 tasks and 9 worktrees: two tasks have two worktrees each, and five have one;
- 10 setup runs, all with an existing worktree;
- every worktree's path differs from its task's folder, so every worktree is in a task;
- `foreign_key_check` is empty.

## Review Focus

1. **Removing a task's last worktree, when it has setup runs and a setup window's status.** These all go in one transaction: `setup_run` and its `status` rows, `task_member`, `worktree`, `task`, `session` (and so its `snapshot`), and `port_block`. If any part fails, all of them stay as they were. The logs were already deleted by `RemoveLogs`, as today.
2. **Two `wisp add`s into the same new task at once** (two repos, two processes). Afterwards there is one task row, one session, and two `task_member` rows with the same `task_id`. Neither add fails.
3. **A failed rename or migrate** leaves every worktree's name and path, and the task's name and folder, as they were. The worktree writes now come from `domain-worktree`, but they still share the transaction.
4. **Rows left by a build from the middle of this branch,** such as a worktree with no `task_member` row. Until migration 15, `task.List` leaves it out without failing. Migration 15 gives it the member row its `task_id` names.
5. **Rollback via `wisp-before-15.db`.** Opening a database at 13 leaves `backups/wisp-before-15.db` at 13. The previous build refuses the migrated database and names migrations 14 and 15. Its `wisp db restore`, given no path, picks `wisp-before-15.db`, and the restored database lists the same tasks.

---

### Task 40: Migration 14 creates and fills task_member

**Files:**
- Modify: `lib/gateway/sqlite/schema.go` (append migration 14, `task-member`)
- Modify: `lib/gateway/sqlite/real_test.go` (`TestRealDatabaseMigrates` now reads a copy from before 14)
- Test: `lib/gateway/sqlite/store_test.go`, `lib/gateway/sqlite/backup_test.go`

**Interfaces:**
- Produces: the `task_member` table and its index, filled. No Go code reads them yet.

- [ ] **Step 1:** Write these failing tests:
  - `TestMigration14RecordsEachWorktreesTask`.
    - Setup: `openAt(t, p, 13)`; task `a` with worktrees `w1` and `w2`; task `b` with `w3`. Then migrate with `migrations[:14]`.
    - Assert: `SELECT worktree_id, task_id FROM task_member ORDER BY worktree_id` is exactly `(w1,a) (w2,a) (w3,b)`; `worktree.task_id` is unchanged; `PRAGMA foreign_key_check` is empty.
  - `TestTaskMemberReferences`. At 14:
    - `pragma_foreign_key_list('task_member')` gives `worktree_id` → `worktree` NO ACTION and `task_id` → `task` NO ACTION;
    - deleting `a` fails, and deleting `w1` fails;
    - a second row for `w1` fails on the primary key;
    - `task_member_task` exists.
- [ ] **Step 2:** Run `go test ./lib/gateway/sqlite -run 'TestMigration14|TestTaskMember' -count=1`. Expected: FAIL (no such table: task_member).
- [ ] **Step 3:** Append migration 14 (Tables). Its comment says why neither key cascades (Decision 3).
- [ ] **Step 4:** Fix the shipped tests that now fail. Pin each to the migration it tests; don't change what it asserts:
  - `TestOpeningAt11BacksUpBefore13`: migrate with `migrations[:13]`.
  - `store_test.go:398` (in `TestMigration6…`) and `:870`: delete the worktree's `task_member` row before deleting the worktree.

  Run the full suite. Expected: PASS.
- [ ] **Step 5:** Rewrite `TestRealDatabaseMigrates`. `WISP_TEST_DB` names a `.backup` copy from before migration 14.
  - `readOldWorktrees` reads the copy read-only: each worktree's `task_id`, and the counts of tasks, worktrees and setup runs.
  - After migrating it asserts:
    - `task_member` holds exactly the old pairs;
    - the three counts are unchanged;
    - "tasks with no member" = 0;
    - `foreign_key_check` is empty.

  In the scratchpad, make a fresh copy of the owner's database. Run `WISP_TEST_DB=<scratch>/real.db go test ./lib/gateway/sqlite -run TestRealDatabaseMigrates -count=1 -v`. Expected: 9 members, 7 tasks, 10 setup runs, 0 tasks with no member. Put the commands and output in the report.
- [ ] **Step 6:** Commit: `sqlite: migration 14 records each worktree's task in task_member`.

### Task 41: Remove deletes a worktree's setup runs through runs

**Files:**
- Modify: `lib/domain-setup/runs/runs.go` (add `DeleteFor`; fix `RemoveLogs`' comment), `lib/domain-setup/runs/doc.go`
- Modify: `lib/domain-task/task/task.go` (`Delete` stops deleting `setup_run`, :228)
- Modify: `command/remove.go` (`deleteRecords`)
- Test: `lib/domain-setup/runs/runs_test.go`, `command/remove_test.go`

**Interfaces:**
- Produces:
  ```go
  // DeleteFor deletes a worktree's runs in the caller's transaction; their
  // status rows go with them (status.setup_run_id cascades). Logs are
  // RemoveLogs' job, before the transaction.
  func DeleteFor(tx sqlite.Execer, worktreeID string) error
  ```
- `deleteRecords` calls `setupruns.DeleteFor(tx, w.ID)` before `task.Delete`.

- [ ] **Step 1:** Write these failing tests:
  - `TestDeleteForDeletesOnlyThatWorktreesRuns`. Setup: two worktrees with two runs each, and a `status` row for one of `w1`'s runs. Assert after `DeleteFor(st.DB, w1)`: `w1` has 0 runs and its status row is gone; `w2` still has 2 runs.
  - `TestRemovingAWorktreeDeletesItsSetupRuns` (command). Setup: a two-repo task with a run each. Assert after `deleteRecords` of one: its runs = 0, and the other's = 1.
  - `TestDeleteRecordsKeepsEverythingWhenAPartFails`.
    - Setup: the task's last worktree, with a run and a port block; then a trigger `BEFORE DELETE ON session … RAISE(ABORT, 'test')`.
    - Assert: `deleteRecords` returns an error containing `test`, and the setup run, worktree, task and port block counts are as before.
- [ ] **Step 2:** Run `go test ./lib/domain-setup/runs ./command -run 'TestDeleteFor|TestRemovingAWorktreeDeletes|TestDeleteRecordsKeeps' -count=1`. Expected: FAIL (`DeleteFor` undefined).
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS. Then run `grep -rn 'DELETE FROM setup_run' --include='*.go' lib command | grep -v _test.go`. Expected: only `runs.go` (`prune` and `DeleteFor`).
- [ ] **Step 5:** Commit: `runs: remove deletes a worktree's setup runs through runs.DeleteFor`.

### Task 42: Worktree rows have their own reads and writes

**Files:**
- Create: `lib/domain-worktree/worktree/record.go` (the type and its row scan), `query.go`, `mutate.go`
- Modify: `lib/domain-worktree/worktree/doc.go`
- Test: new `lib/domain-worktree/worktree/query_test.go`, `mutate_test.go`. Fixtures insert task rows with raw SQL for `legacyTaskID`.

**Interfaces:**
- Produces, in `domain-worktree/worktree`. `Create` and `Remove` are already taken by git operations, so the row functions use other names.
  ```go
  // Worktree is one checkout as wisp records it. It knows nothing of tasks.
  type Worktree struct {
      ID, Repo, RepoName, Name, Path string // Repo: github.com/acme/backend; RepoName: backend
      CreatedAt, LastActivity        time.Time // LastActivity is zero when none
      Archived, Adopted, Missing     bool
  }
  func (w Worktree) Qualified() string // repo_name/name, or name when RepoName is empty

  func List(q sqlite.Tx) ([]Worktree, error)                            // ORDER BY repo_name, name
  func ForIDs(q sqlite.Tx, ids []string) (map[string]Worktree, error)   // unknown ids are absent
  func Resolve(q sqlite.Tx, name, currentRepo string) (Worktree, error) // today's task.Resolve rules and messages
  func Recorded(q sqlite.Tx, repo, name string) (bool, error)
  func NameTaken(q sqlite.Tx, repo, repoName, name, exceptID string) (bool, error) // ((repo = ? AND repo != '') OR repo_name = ?) AND name = ? AND id != ?
  func InRepo(q sqlite.Tx, repoName string) (bool, error)

  func Insert(tx sqlite.Tx, w *Worktree, legacyTaskID string) error // fills w.ID (qid.NewDisplayID); refuses a taken repo+name
  func Delete(tx sqlite.Execer, id string) error
  func SetPlace(tx sqlite.Execer, id, name, path string) error
  func SetArchived(tx sqlite.Execer, ids []string, archived bool) error
  func Touch(tx sqlite.Execer, ids []string, at time.Time) error // an older time than the one recorded changes nothing
  ```
  No caller uses these yet; Task 43 switches every caller over.

- [ ] **Step 1:** Write these failing tests:
  - `TestInsertGivesAnIDAndRefusesATakenName`: the id has 8 characters; a second `backend/cache-tab` fails with an error containing `worktree 'backend/cache-tab' already exists`; `frontend/cache-tab` is fine.
  - Move these from `domain-task/task/task_test.go`, giving each the `worktree.` type:
    - `TestListIsSortedByQualifiedName`;
    - the five `TestResolve…` tests, with the same messages: `worktree 'x' not found`, and `'cache-tab' is in more than one repo; use one of: backend/cache-tab, frontend/cache-tab`.
  - `TestForIDsReadsOnlyTheNamedWorktrees`: three rows; `ForIDs` of two gives those two; an unknown id is absent; `ForIDs(nil)` gives an empty map and no error.
  - `TestSetPlaceChangesNameAndPath`.
  - `TestSetArchivedChangesOnlyTheNamedWorktrees`.
  - `TestTouchKeepsTheLatestActivity`: moved, and it also checks that a row not named keeps its time.
  - `TestNameTakenFollowsTheRenameRule`:
    - the same repo and name with another id → true;
    - the same id → false;
    - an empty `repo` but the same `repo_name` → true.
  - `TestInRepo`.
- [ ] **Step 2:** Run `go test ./lib/domain-worktree/worktree -count=1`. Expected: FAIL (undefined).
- [ ] **Step 3:** Implement. `doc.go` says the package owns the `worktree` table, and that `legacyTaskID` is written until migration 15.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS. The moved tests still exist in `domain-task` until Task 43 deletes them there.
- [ ] **Step 5:** Commit: `worktree: worktree rows have their own reads and writes`.

### Task 43: task_member holds the link, and the commands compose worktree, members and task

**Files:**
- Create: `lib/domain-task/members/members.go`, `members_test.go`
- Modify: `lib/domain-task/members/doc.go`, `lib/domain-task/.deplint.rules.yml` (`task: [members]`, `members: ['-']`), `lib/domain-task/README.md` (regenerated graph)
- Modify: `lib/domain-task/task/task.go`, `rename.go`, `migrate.go`, `doc.go`
- Modify: `command/task.go` (`addRecords`; `SetArchived` at :392 and :409), `command/import.go` (`saveOldLayout`), `command/remove.go` (`deleteRecords`), `command/rename.go` (`renameRecords`, new `moveMembers`), `command/migrate.go` (`migrateRecords`), `command/archive.go` (:35, new `setTaskArchived`), `command/resume.go` (:52), `command/status.go` (:191, :218, new `touchTask`), `command/target.go` (`isRepoName`)
- Modify fixtures: `lib/domain-status/status/status_test.go:39`, `pick/data_test.go:69` (compose the three calls), `command/agent_e2e_test.go:308`, `command/rename_test.go:106` (join `task_member`)
- Test: `lib/domain-task/task/*_test.go`, `command/remove_test.go`, `command/task_test.go`, `command/rename_test.go`, `command/migrate_test.go`, `command/import_test.go`, `command/status_test.go`

**Interfaces:**
- Produces, in `domain-task/members`:
  ```go
  func Add(tx sqlite.Execer, taskID, worktreeID string) error
  func Remove(tx sqlite.Execer, worktreeID string) error         // a worktree in no task is fine
  func TaskOf(q sqlite.Tx, worktreeID string) (string, error)    // "" when none
  func WorktreesOf(q sqlite.Tx, taskID string) ([]string, error) // ids, in no order
  func All(q sqlite.Tx) (map[string]string, error)               // worktree id → task id
  ```
- Changes in `domain-task/task`:
  ```go
  func (w *Worktree) WorktreeRow() worktree.Worktree
  func Create(tx sqlite.Execer, name, folder string, createdAt time.Time) (taskID string, err error)
  func CreateInTask(tx sqlite.Tx, name, folder string, createdAt time.Time) (taskID string, newTask bool, err error)
  func Delete(tx sqlite.Tx, taskID string) (gone bool, err error) // only when WorktreesOf is empty
  func Rename(tx sqlite.Execer, taskID, newTaskName, newFolder string) error
  func Migrate(tx sqlite.Tx, taskID string, m Move, e eventlog.Event) error // the task row and event only
  ```
  - `List`, `Members`, `Resolve` and `RenameConflicts` keep their signatures. They build `*Worktree` from `worktree.List`, `ForIDs` or `Resolve`, plus `members` and task rows.
    - `InTask` is `task.Folder != worktree.Path`.
    - `Number` comes from the existing `port_block` read, marked "until the composer (stage 5)".
    - `Members` sorts by `repo_name, name`.
  - `isTask(q sqlite.Tx, taskID, folder string) (bool, error)` replaces `taskHasWorktreeOutsideFolder`, in both `CreateInTask` and `RenameConflicts`.
  - `SetArchived` and `Touch` leave `task`.
- Produces, in `command/`, each one transaction:
  ```go
  // task.CreateInTask, worktree.Insert(tx, &row, taskID), taskmembers.Add, then session.Create
  // when newTask; on success fills w.ID, TaskID, TaskName, Folder, InTask, as CreateInTask did.
  func addRecords(st *sqlite.Store, w *task.Worktree, folder string) error
  // worktree.Recorded first (keeps "already exists"), task.Create(tx, w.Qualified(), w.Path,
  // w.CreatedAt), worktree.Insert, taskmembers.Add, session.Create, session.SetStopped.
  func saveOldLayout(st *sqlite.Store) func(*task.Worktree) error
  // taskmembers.Remove, setupruns.DeleteFor, worktree.Delete, task.Delete, then
  // session.Delete and ports.Free when gone.
  func deleteRecords(st *sqlite.Store, w *task.Worktree) error
  // reads taskmembers.WorktreesOf and worktree.ForIDs in tx, then worktree.SetPlace each.
  func moveMembers(tx sqlite.Tx, taskID string, to func(worktree.Worktree) (name, path string)) error
  func setTaskArchived(st *sqlite.Store, taskID string, archived bool) error
  func touchTask(st *sqlite.Store, taskID string, at time.Time) error
  ```
  - `renameRecords` calls `moveMembers(…, newName, task.MovePath(path, oldFolder, newFolder))` and then `task.Rename`.
  - `migrateRecords` calls `moveMembers(…, w.Name, m.Path(path, false))` and then `task.Migrate`.
  - `isRepoName` calls `worktree.InRepo`.

- [ ] **Step 1: Write the failing tests.**
  - members: `TestAddAndWorktreesOf`, `TestAWorktreeIsInOneTask` (a second `Add` for it fails), `TestRemoveWithoutARowIsFine`, `TestAllMapsWorktreesToTasks`.
  - task: a test helper `mustAdd(t, st, w, folder)` composes `CreateInTask`, `worktree.Insert` and `members.Add` in one transaction, and `mustAddOldLayout` does the same with `Create`. Change the existing `multi_test.go`, `rename_test.go`, `import_test.go` and `task_test.go` tests over to these helpers. Delete the tests Task 42 moved. Then add:
    - `TestMembersFollowsTaskMemberNotWorktreeTaskID`.
      - Setup: `worktree.task_id` names task `A`, but `task_member` says `B`.
      - Assert: `Members(B)` lists it and `Members(A)` doesn't; `Resolve` gives `TaskID` `B` and `B`'s name and folder. Only code that reads `task_member` passes.
    - `TestDeleteKeepsATaskThatStillHasAMember`: `Delete` gives `gone` false and the row stays. After `members.Remove` and `worktree.Delete` it gives true.
    - `TestListLeavesOutAWorktreeInNoTask`: a worktree row with no member row is missing from `List`, and `Resolve("backend/x")` fails with `worktree 'backend/x' not found`.
  - command:
    - `TestAddRecordsWritesTheWorktreeItsMemberAndTheTask`. After `addRecords`:
      - one `task_member` row `(w.ID, w.TaskID)`;
      - `worktree.task_id` = `w.TaskID` (interim);
      - `w.ID` has 8 characters;
      - `w.TaskName` = name, `w.Folder` = folder, `w.InTask`.
    - `TestTwoAddsIntoANewTaskAtOnceMakeOneTask`.
      - Setup: two stores on one file, one goroutine each, adding `backend` and `frontend` to `cache-tab` through `addRecords`, 20 rounds from a barrier, each round on a new task name.
      - Assert per round: no error, 1 task, 1 session, 2 member rows with the same `task_id`.
    - `TestRemovingTheLastWorktreeDeletesEverythingInOneTransaction`.
      - Setup: a run, a `status` row for it, a snapshot and a port block.
      - Assert after `deleteRecords`: 0 rows each in `setup_run`, `status`, `task_member`, `worktree`, `task`, `session`, `snapshot` and `port_block`.
    - Extend `TestDeleteRecordsKeepsEverythingWhenAPartFails` (Task 41) so that the member row stays too.
    - `TestAddsRollbackLeavesNoMemberRow`: `addRecords` then `deleteRecords`, as add does when `worktree.CreateIn` fails. Afterwards 0 rows in `task_member`, `worktree`, `task` and `session`.
    - `TestRenameRollsBackWhenAPartFails` and `TestMigrateRollsBackWhenAPartFails` pass with `recordsOf` reading worktrees through `task_member`.
    - `TestSaveOldLayoutRefusesARecordedWorktree`: a second save of `backend/x` fails with `worktree 'backend/x' already exists`, and there is still 1 task.
    - `TestSetTaskArchivedSetsEveryMemberAndNoOther` (moved from `TestArchiveHidesAndResumeBringsBack`).
    - `TestTouchTaskTouchesOnlyItsMembers`, and `TestTouchTaskWithNoMembersChangesNothing` (an unknown session id gives a nil error).
- [ ] **Step 2:** Run `go test ./lib/domain-task/... ./command ./pick ./lib/domain-status/... -count=1`. Expected: the new tests FAIL.
- [ ] **Step 3:** Implement. Change the rules file, then run `go run ./tools/deplint diagram`.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS. Then run both of these over `lib`, `command` and `pick`, leaving out `_test.go` and `schema.go`:
  - `grep -rnE '(FROM|INTO|UPDATE|DELETE FROM) worktree\b|worktree\.task_id' --include='*.go'`. Expected: only `lib/domain-worktree/worktree/{query,mutate}.go`.
  - `grep -rn task_member --include='*.go'`. Expected: only `lib/domain-task/members/members.go`.
- [ ] **Step 5:** Commit: `task: worktree rows belong to domain-worktree, and the task link to members`.

### Task 44: Migration 15 drops worktree.task_id

**Files:**
- Modify: `lib/gateway/sqlite/schema.go` (append migration 15, `worktree-task-moved`)
- Modify: `lib/domain-worktree/worktree/mutate.go` (`Insert` loses `legacyTaskID`), `doc.go`. Update the callers: `command/task.go` (`addRecords`), `command/import.go` (`saveOldLayout`), and the Task 43 test helpers.
- Modify fixtures: `lib/domain-agent/agent/records_test.go:62`, `lib/domain-setup/runs/runs_test.go:33`, `lib/gateway/sqlite/move_test.go:100` (drop `task_id`, and add a member row where the test needs a task). `openAt12` in `store_test.go` now migrates to 13 and no further.
- Test: `lib/gateway/sqlite/store_test.go`, `real_test.go`, `backup_test.go`

**Interfaces:**
- Changes: `func Insert(tx sqlite.Tx, w *Worktree) error`.
- Produces: the `worktree` table above.

- [ ] **Step 1:** Write these failing tests:
  - `TestMigration15LeavesWorktreeWithItsOwnColumns`:
    - `PRAGMA table_info(worktree)` lists exactly `id, repo, repo_name, name, path, archived, adopted, missing, created_at, last_activity_at`;
    - `worktree_name` exists, and `worktrees_name`, `worktrees_task` and `worktree_new` don't;
    - a second `(repo, name)` fails on UNIQUE.
  - `TestMigration15KeepsTheReferencesToWorktree`:
    - `setup_run.worktree_id` → `worktree` CASCADE;
    - `task_member.worktree_id` → `worktree` NO ACTION, and `task_member.task_id` → `task` NO ACTION;
    - deleting a worktree with runs and no member row deletes its runs;
    - deleting one with a member row fails, and so does deleting a task with one;
    - `foreign_key_check` is empty.
  - `TestMigration15KeepsEachWorktreesValues`: two rows, one with `last_activity_at` NULL and one set, keep every column and their rowids.
  - `TestMigration15TopsUpWhatMigration14Missed`: on a store at 14, add a worktree with no member row. After 15 it is in `task_member` under its old `task_id`.
  - `TestOpeningAt13BacksUpBefore15`: opening a store at 13 leaves `backups/wisp-before-15.db`, whose newest migration is 13.
- [ ] **Step 2:** Run `go test ./lib/gateway/sqlite -run 'TestMigration15|TestOpeningAt13' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Append migration 15: the top-up, the rebuild and the index. Its comment names the four references in the table above and why the old table is never renamed away. Then drop `legacyTaskID` and move the fixtures.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS. Then run `grep -rnE 'worktree.*task_id|task_id.*worktree' --include='*.go' lib command pick`, leaving out `schema.go` and the migration tests. Expected: none.
- [ ] **Step 5:** Extend `TestRealDatabaseMigrates`: `worktree` has no `task_id`, the foreign keys are as in Step 1, and there are 9 members for 9 worktrees. Run it on a fresh `.backup` copy, and check with `sqlite3 -readonly` against the migrated copy. Put the commands and output in the report.
- [ ] **Step 6:** Commit: `sqlite: migration 15 drops worktree.task_id; task_member holds the link`.

### Task 45: Rehearsal on the real database, rollback and docs

**Files:**
- Modify: `README.md`:
  - Install: the rollback example names `wisp-before-15.db`;
  - State: "worktrees, and which task each is in".
- Modify: `lib/domain-worktree/README.md` (it owns the `worktree` table), `lib/domain-task/README.md` (`members` holds `task_member`; the "in a task" rule), `lib/domain-setup/README.md` (remove deletes runs through `runs.DeleteFor`), and each touched folder's `doc.go`
- Modify: `docs/design/2026-12-10-wisp-stage-3e-schema-split-plan.md`: mark task 4 done, naming this plan. This change is committed in the docs repo, on its own.

- [ ] **Step 1: Same output before and after.**
  1. In the scratchpad, take two `.backup` copies of the owner's database.
  2. Build the previous build from `origin/main` (`git archive origin/main | tar -x -C <scratch>/old`, then `go build` there), and build this branch.
  3. In a sandbox (Global Constraints), run on each copy:
     - `wisp list --all`;
     - `wisp info <task>` for each of the 7 tasks;
     - `wisp explain <task>` for each of the 7 tasks.

     Use the old build on copy A and the new build on copy B.

  Expected: `diff` is empty, apart from live tmux state, which is empty in both sandboxes. Run nothing else on these copies.
- [ ] **Step 2: Rollback.** On copy B:
  - check that `backups/wisp-before-15.db` exists and that `sqlite3 -readonly` reads 13 as its newest migration;
  - run the old build's `wisp list`. Expected: it refuses, naming `14_task-member` and `15_worktree-task-moved`;
  - run the old build's `wisp db restore` with no path. Expected: it puts back `wisp-before-15.db`;
  - run its `wisp list --all`. Expected: the same output as copy A.

  Put the commands and output in the report.
- [ ] **Step 3:** Update the READMEs, the `doc.go` files and the parent plan. Run `go run ./tools/deplint diagram`. Expected: no tracked change beyond the graph Task 43 regenerated.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `docs: worktrees and task members have their own tables`.
  - The PR body says how to roll back: install the previous build, then run `wisp db restore ~/.local/state/wisp/backups/wisp-before-15.db`.
  - It also says that anything recorded after migrating is lost.

---

## Appendix: SQL inventory

These are the statements on `origin/main` (`504d187`) that read or write the `worktree` table or `worktree.task_id`, outside `schema.go`. Line numbers are as of `504d187`.

### Writes

| File:line | Function | Goes to | Task |
|---|---|---|---|
| `lib/domain-task/task/task.go:70, 83` | `Create`: name check, `INSERT INTO worktree` | `worktree.Recorded`, `Insert` via `saveOldLayout` | 43 |
| `lib/domain-task/task/task.go:100, 123` | `CreateInTask`: name check, `INSERT INTO worktree` | `worktree.Insert` via `addRecords` | 43 |
| `lib/domain-task/task/task.go:228` | `Delete`: `DELETE FROM setup_run` | `runs.DeleteFor` via `deleteRecords` | 41 |
| `lib/domain-task/task/task.go:231` | `Delete`: `DELETE FROM worktree` | `worktree.Delete` via `deleteRecords` | 43 |
| `lib/domain-task/task/task.go:234` | `Delete`: the task once no `worktree.task_id` names it | `task.Delete` reads `members.WorktreesOf` | 43 |
| `lib/domain-task/task/task.go:245` | `SetArchived` (by `task_id`) | `worktree.SetArchived` via `setTaskArchived` ← `command/archive.go:35`, `resume.go:52`, `task.go:392, 409` | 43 |
| `lib/domain-task/task/task.go:253` | `Touch` (by `task_id`) | `worktree.Touch` via `touchTask` ← `command/status.go:191, 218` | 43 |
| `lib/domain-task/task/rename.go:66, 85` | `Rename`: reads members by `task_id`, then updates name and path | `moveMembers` + `worktree.SetPlace` | 43 |
| `lib/domain-task/task/migrate.go:51, 56` | `Migrate`: the same, for paths | `moveMembers` | 43 |

### Reads

| File:line | Function | Goes to | Task |
|---|---|---|---|
| `lib/domain-task/task/task.go:137` | `Members` (`WHERE task_id = ?`) | `members.WorktreesOf` + `worktree.ForIDs` | 43 |
| `lib/domain-task/task/task.go:144` | `taskHasWorktreeOutsideFolder` | `isTask` | 43 |
| `lib/domain-task/task/task.go:148–153` | `columns`: `task_id`, with subqueries on `task` and `port_block` | building `*Worktree` in Go; `port_block` stays, marked | 43 |
| `lib/domain-task/task/task.go:174, 195` | `query`, `Resolve` | `worktree.List`, `worktree.Resolve` | 43 |
| `lib/domain-task/task/rename.go:33` | `RenameConflicts`: name clash | `worktree.NameTaken` | 43 |
| `command/target.go:185` | `isRepoName` | `worktree.InRepo` | 43 |
| `lib/gateway/sqlite/real_test.go:106, 133` | `TestRealDatabaseMigrates`: the foreign key on `worktree.task_id`, and each task's oldest worktree | rewritten | 40, 44 |

### Test fixtures on `worktree.task_id`

| File:line | What | Task |
|---|---|---|
| `lib/domain-agent/agent/records_test.go:62`, `lib/domain-setup/runs/runs_test.go:33`, `lib/gateway/sqlite/move_test.go:100` | insert a worktree with `task_id` | 44 |
| `command/agent_e2e_test.go:308`, `command/rename_test.go:106` | find worktrees by `task_id` | 43 |
| `lib/domain-status/status/status_test.go:39`, `pick/data_test.go:69` | `task.Create(st.DB, w)` | 43 |
| `lib/gateway/sqlite/store_test.go:398, 870`; `backup_test.go:527` | delete a worktree at the latest schema; name the backup before 13 | 40 |
| `lib/gateway/sqlite/store_test.go`: the `openAt12` tests | check `worktree.task_id`'s foreign key at the latest schema | 44 |

The migration tests in `store_test.go` that build old schemas on purpose (`openAt` below 14) stay as they are.
