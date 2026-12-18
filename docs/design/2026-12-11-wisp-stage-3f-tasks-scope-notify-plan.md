# wisp stage 3f: sub tasks, scope, `wisp done` and notifications

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Finish stage 3. Tasks get parents (`task.parent_id`) and a "ready to remove" mark (`wisp done "<reason>"`). Agents act by the design's scope table: their own task and its sub tasks. `status/notify` decides notifications and `domain-platform-notification` delivers them, replacing the logic of the detached `_notify`.

**Architecture:** Three PRs. Each is merged and installed before the next starts.
- **3f-1, sub tasks** (migration 17):
  - `task` gains `parent_id`, `done_reason` and `done_at`;
  - `worktree` gains `added_by`;
  - both are backfilled from the event log;
  - an agent's `wisp add` of a new task records its parent;
  - the picker names a sub task's live parent (Decision 12), and `wisp info` lists the parent and the sub tasks.
- **3f-2, scope and `wisp done`** (no migration):
  - an agent's task comes from its process's pane;
  - the `Actor` carries the agent's scope;
  - policy rules get named conditions;
  - every command an agent may run follows the scope table;
  - `wisp done` marks a task, and the picker shows the mark.
- **3f-3, notifications** (migration 18):
  - `pending_notification` holds a notification waiting out its 2 seconds;
  - `status/notify` schedules, drops and delivers;
  - `domain-platform-notification` delivers through a desktop channel;
  - `wisp _notify` becomes a waker with no arguments, until the daemon's timer replaces it in stage 7.

**Tech Stack:** Go 1.26, `modernc.org/sqlite` (SQLite 3.51), sqlc 1.31.1 through mise, `gopkg.in/yaml.v3` (the policy file), the migration list in `lib/gateway/sqlite/schema.go`.

**Spec:** `docs/design/2026-12-09-wisp-layered-architecture-design.md`:
- "Getting there, in stages", item 3;
- "Domains and what each owns": `task`, `subtasks`, `notify`, `channel`;
- "Who is calling": the scope table, sub tasks, `wisp done`, the policy;
- "Calls made for the build", items 3 and 5 (`Scope`, `worktree.added_by`);
- "Events";
- "Data model": `task`, `worktree`, `pending_notification`;
- "Ids".

The previous plans are `2026-12-11-wisp-stage-3e2-4-qids-sqlc-plan.md` (tasks 46–60), which this plan follows in shape and numbering, and `2026-12-11-wisp-stage-3e2-3-worktrees-plan.md`. "3f" was also the label of PR #17 (setup scripts, `2026-12-10-wisp-stage-3f-setup-scripts-plan.md`). This plan's branches are named so they don't clash.

**Starts after:** 5b and 5c of the qids plan (sqlc on every table, typed ids) are merged and installed. On 2026-12-11, `main` was `a2f0e70` (5a merged; the owner's database at migration 16), and `arch/3e2-4b-sqlc` had no commits yet. Branches, each from `origin/main` after the previous one merges: `arch/3f-subtasks`, `arch/3f-scope-done`, `arch/3f-notify`. Paths are from the repo root.

**How this plan depends on sqlc (5b, 5c):**
- Signatures below use 5c's typed ids: `task.ID`, `worktree.ID`, `agent.ID`, `pane.ID`, and `qid.Qid` where a lower domain stores a higher one's id.
- New columns go into each folder's `queries.sql` and codec. After a migration, regenerate `lib/gateway/sqlite/schema.sql` with `go test ./lib/gateway/sqlite -run TestSchemaFileIsCurrent -update`, then run `mise exec -- sqlc generate`.
- The new table gets its own `sqlc.yaml` entry (`lib/domain-status/notify`, output in `internal/db`), as Task 53 did.
- Both 5c and this plan rewrite the SQL in `domain-task/task` and `domain-worktree/worktree`, so this plan waits for 5c.
- If the owner wants this plan first anyway:
  - read each typed id below as `string`;
  - write the SQL by hand in the folder's existing files;
  - 5c's tasks 56, 57 and 58 then pick up the new columns, and its table gains a row for `domain-status/notify`.

## What of stage 3 is done, and what is left

| Stage 3 item | State on `a2f0e70` | Where |
|---|---|---|
| Config split, event log moved, policy with today's rules | Done (3a, 3d, 3e1b) | |
| In-process caller check | Only `CLAUDECODE=1`, plus `$TMUX_PANE` for the task | 3f-2 finds the task from the process's pane |
| repo, worktree, session, setup (`WISP_TASK_QID`, `WISP_TASK_DISPLAY_ID`, teardown, hook names) | Done (3b, 3c, 3f setup scripts, 3e2-2, 3e2-3, 5a) | |
| task | Moved, with `members` (3d, 3e2-3). `subtasks` is a `doc.go`; there is no parent or done mark | 3f-1, 3f-2 |
| agent | Tables split (3e2-1); `harness/claude` recognises Claude and its resume arguments. `turn`, `caller` and the adapter interface are each a `doc.go` | Stage 7 (below) |
| status | Keyed to the agent (3e2-1). `notify` is a `doc.go`; `history` moves with 5c's task 58 | 3f-3 |
| notification channels | `channel` and `desktop` are each a `doc.go` | 3f-3 |
| Event envelope and consumer positions | Not started | Stage 6 and 7 (Decision 1) |
| sqlc per domain | 5b in progress, 5c not started | The qids plan |

Not in this plan, and why:
- **`domain-agent/turn`**: its facts (`turn.started`, `turn.ended`) are events that status consumes, so it comes with consumers in stage 7.
- **`domain-agent/caller`**: tokens and the daemon's walk of the caller's parents are stage 7b's, as the 7a plan's "Left for 7b" says.
- **The harness adapter interface**: its required method, recognising a harness's process, serves that same walk. It comes with `caller`.

## Decisions

1. **The event envelope waits.**
   - The design's envelope (`type`, `schema`, `partition_key`, `payload`, `source`) and `event_consumer` are not built in stage 3.
   - Today's `event` table and its `kind`s stay. The new kinds below use today's style.
   - The design doesn't need the envelope before then:
     - **Consumers need the daemon.** "The daemon dispatches new events after each commit and catches each consumer up from its position when it starts." Before stage 7 no process lives long enough to own a position. Dispatching from whichever short-lived command commits would deliver a notification from `wisp list`, and twice from two processes at once.
     - **Nothing in stage 3 needs a consumer.** `status/notify` and the desktop channel are both called in-process. `notification.requested` is `channel.Requests.Request` (Task 73), and stage 7 turns that call into writing the event. Its callers don't change.
     - **`source` can't be filled yet.** It names the flow run (stage 6) and the request (stage 7). Building the envelope now would leave both empty and rebuild `event` twice.
     - The qids plan (Decision 2) already gives `event.id` its qid "when `event` takes the design's envelope shape".
   - Ruling: the envelope comes with stage 6, where local activities first commit events with their checkpoints. Consumers with positions come with the daemon in stage 7.
   - The worktree-remove rule stops reading the event log. It reads `worktree.added_by` instead, so it doesn't depend on the envelope.
2. **Migration 17 adds columns; it rebuilds nothing.** `ALTER TABLE … ADD COLUMN` keeps every reference to `task` and `worktree` as it is. SQLite allows a `REFERENCES` column added this way because its default is NULL. Column order differs from the design's list, which nothing depends on.
3. **`task.parent_id REFERENCES task(id) ON DELETE SET NULL`.**
   - Removing a parent clears its sub tasks' `parent_id` in the same transaction, which is the design's "they become yours".
   - Archiving touches nothing.
   - A parent is always an existing task, older than its child, so the parent links can't form a cycle. The code still never loops on one (Tasks 62 and 64).
4. **Only an agent's new task records a parent.** The design says "the task whose agent created it", and the backfill reads agents' `task_created` events. Your `wisp add`, typed in a task's shell, makes a top-level task. Adding a repo to an existing task never changes its parent.
5. **`worktree.added_by` is the actor's JSON:** `{"kind":"agent","task_id":"qid::task:…","pane":"qid::pane:…"}` or `{"kind":"user"}`.
   - Keys with no value are left out. NULL means not known: a worktree from before the event log, or imported.
   - The rule "only ones its task's agents added" is `kind = agent` and `task_id` = the worktree's task.
   - This is the decision today's rule (`agentMayRemove`) makes from the newest `worktree_added` event, and the backfill reproduces it.
6. **An agent's task comes from its own process, not `$TMUX_PANE`.**
   - Scope grants an agent more than today, so its task can't come from a variable it can set.
   - For an agent, `currentActor` walks this process's parents (`ps -A -o pid=,ppid=`) to the nearest tmux pane whose `pane_pid` is among them. The task is that pane's session tag.
   - It costs one `ps` and one `tmux list-panes` per agent command, once per process.
   - Your own commands keep using `$TMUX_PANE` to say where you typed them.
7. **Who counts as an agent doesn't change: `CLAUDECODE=1`.** The design's signals (`AI_AGENT`, a harness among the parents, a token) are stage 7's caller check. Until then omp agents are still treated as you. `wisp title` still refuses you: from your own terminal there's no conversation to name, and a `!` command in Claude counts as an agent's anyway ("Pinned for later").
8. **Scope is `actor.Scope{Tasks, Worktrees []string}`, computed once at the edge** ("Calls made" item 5). In-process the edge is `command/actor.go`. `common/actor` imports nothing, so ids are strings, as `Actor.Pane` is.
   - An agent with no pane, or whose pane's session names no task, has an empty scope. Every scoped action is then refused (fail closed).
   - It may still start a new task. That task has no parent.
9. **The policy file becomes Cerbos-shaped, deny-only.**
   - Each `resource/action` has `what` and a list of `deny` rules. A rule has `roles`, an optional `when` (a named condition) and a `reason`.
   - Every matching rule adds its reason, which `Refusal.Reasons` was made for.
   - There are three conditions: `outside_scope`, `not_sub_task` and `own_task_not_added_here`.
   - The caller passes `check.Facts`.
   - Allow stays the default.
10. **Refusals keep today's words where the situation is the same.** These texts change, or are new:

    | Situation | Today | After |
    |---|---|---|
    | An agent removes a worktree outside its scope | `agents can't remove another task's worktree: it's outside their task; ask the user` | `agents can't remove that worktree: it's outside their task and its sub tasks; ask the user` |
    | An agent removes a worktree in its own task that its task's agents didn't add | `agents can't remove <task>/<repo>: its agent didn't add it; ask the user` | `agents can't remove that worktree: their task's agents didn't add it; ask the user` |
    | An agent adds a repo to a task outside its scope | `<task> already exists; ask the user` | `agents can't add a repo to that task: it's outside their task and its sub tasks; ask the user` |
    | An agent reruns setup outside its scope | allowed | `agents can't rerun that task's setup: it's outside their task and its sub tasks; ask the user` |
    | An agent marks a task outside its scope | (new) | `agents can't mark that task ready to remove: it's outside their task and its sub tasks; ask the user` |

11. **`wisp done [<task>] --clear` withdraws a mark.** The design doesn't name it. Without it a mark made by mistake stays until the task is removed. You may mark and clear any task. Marking again replaces the reason and time.
12. **The picker puts every task in its own section and names a sub task's live parent.** This replaced the first rule, which nested a sub task, indented, under its live parent and put the family in its most urgent member's section: an idle parent then sat under DONE because its sub task was done, and DONE counted it.
    - Every task goes in the section of its own status, in `Sort`'s order. A header counts only the tasks in its section. Nothing is indented.
    - A sub task whose parent is live (session running, not archived) and shown names it after its own name on its title line, dimmed: `✓ fix-leak  ↳ cache-tab`.
    - A sub task whose parent isn't live, is archived, or isn't in the list names no parent.
    - When the name and the parent's name are too long for the list, the parent's name is cut first, then the name, so the age keeps its column.
13. **`wisp done` reuses `x`.**
    - The picker's second line under a marked task reads `ready to remove: <reason>` in place of the outcome line.
    - `x` keeps its one-key-and-confirm flow, and the confirmation names the reason.
    - No new key.
14. **`pending_notification` gains two columns the design doesn't list:**
    - `setup_run_id`, because a failed setup notifies today and its status belongs to its run. It has the same "exactly one of `agent_id`, `setup_run_id`" CHECK as `status`.
    - `pane_id`, because focus drops by pane, and the status to check is the pane's.
15. **A newer status drops a pending notification by comparison, not by a write.**
    - `notify.Deliver` delivers a row only if the pane's status still has the row's owner and `since`, and is needs you or done. That is today's check.
    - `Schedule` never replaces a row with an older `since`. Stamps have 9 fractional digits and end in `Z`, so they compare as strings.
16. **Focus drops it** (the design's rule, and the brief's). `markSeen`, which runs only when you're looking at the pane, deletes its pending row. Today a needs-you pane you glance at and leave within 2 seconds still notifies. After this it doesn't. The check at delivery that you aren't looking stays.
17. **The waker stays a detached process until the daemon.**
    - Nothing lives 2 seconds after a hook returns, so something must.
    - `wisp _notify` takes no arguments now and holds no decision. It sleeps `notify.Delay`, then calls `notify.Deliver`. Stage 7's timer replaces it and reads the same table.
    - Wakers coordinate through the table: `Deliver` deletes due rows in one transaction, so each note goes out once.
    - Arguments from a previous build's `_notify <pane> <since>` are accepted and ignored.
    - A row more than `notify.Late` (30 s) past due is deleted without delivering. Today a reboot simply loses the notification, and so does this.

## Global Constraints

- **No user-visible change except these:**
  - sub tasks: the picker names a sub task's live parent, and `wisp info` shows `parent` and `sub task` rows;
  - `wisp done`: the command, `wisp info`'s `done` row, the picker's line and the `x` confirmation;
  - the scope table: agents may now act on their sub tasks, and the refusals in Decision 10;
  - focus drops a pending notification (Decision 16).

  Everything else prints the same, word for word.
- **Table names are singular:** `pending_notification`.
- **Migrations are appended to `migrations` in `lib/gateway/sqlite/schema.go`:** 17 `parent-done-added-by`, then 18 `pending-notification`.
  - Never edit or renumber 1–16. There are no down-migrations.
  - Leave the runner as it is:
    - it turns foreign keys off for a migration;
    - it fails on any reference the migration broke (`apply`, `checkForeignKeys`);
    - it backs up first (`backupBefore`).
  - Rollback means installing the previous build and restoring `backups/wisp-before-17.db` (or `-18`).
- **Each table is written only by its owner:**
  - `task`: `domain-task/task`;
  - `worktree`: `domain-worktree/worktree`;
  - `pending_notification`: `domain-status/notify`.

  Reads across owners stay until the composer (stage 5), each with a comment saying so.
- **deplint:**
  - `domain-task`: `subtasks: [task, members]`;
  - root: `command` gains `domain-platform-notification`.

  Run `go run ./tools/deplint diagram` and commit the regenerated READMEs and `DEPENDENCIES.md`.
- **These pass at every commit:**
  - `go run ./tools/deplint lint`, and `diagram` with no tracked change beyond the READMEs a task regenerates;
  - `go test ./... -count=1`;
  - `GOOS=linux go vet ./...`;
  - `golangci-lint` 2.15.0;
  - `mise exec -- sqlc diff`.

  Never hand-edit `internal/db`.
- **Docs:**
  - each touched domain's `README.md` and `doc.go` say what changed, in present tense;
  - the top-level `README.md` and `skill/SKILL.md` change where a task says.
- **The real database:**
  - Never touch `~/.local/state/wisp` except with `sqlite3 -readonly`.
  - Real-data checks run on a copy made with `sqlite3 -readonly ~/.local/state/wisp/wisp.db ".backup <scratch>/real.db"`, in `/private/tmp/claude-501/s/345525796130/scratchpad`.
  - Only `wisp list`, `wisp info` and `wisp explain` run against a copy, because its paths are the owner's real folders.
- **Processes and tmux:**
  - Never signal a process you didn't start, and never by pattern.
  - Never run tmux against the default server.
  - Sandboxes set `HOME`, `XDG_STATE_HOME` and `WISP_TMUX_SOCKET` inside the scratchpad. They set `WISP_NOTIFIER=off`, or `log:<file>` in notification tests.

## Review Focus

1. **Worktrees an agent added before the upgrade.** After migration 17 an agent may remove exactly the worktrees today's `agentMayRemove` lets it remove: same task, no more, no fewer. (Tasks 61, 66)
2. **Removing a parent.** In the same transaction:
   - its sub tasks stay, with `parent_id` NULL;
   - their worktrees and sessions are untouched;
   - their own sub tasks stay theirs.

   The picker then shows them unindented, and `wisp info` shows no `parent` row. (Tasks 63, 64, 65)
3. **An agent whose `$TMUX_PANE` names another task's pane, or that runs outside any pane.** Its task is the one its own process's pane belongs to. With no pane:
   - it has an empty scope, so every scoped action is refused;
   - it can still start a new task, which has no parent. (Tasks 67, 69)
4. **Two status reports within the 2 seconds** (two hooks, or a hook and the 5-second check). Only the newest status can notify. It notifies once, even with two wakers running. A row for a replaced status is never delivered. (Tasks 74, 75)
5. **A waker that never ran** (reboot, kill). Its pending row isn't delivered by a later waker once it is 30 s late. A pending row never outlives its agent, run or pane. (Tasks 72, 74)

---

## 3f-1: sub tasks (PR `arch/3f-subtasks`)

### Task 61: Migration 17 adds parent, done mark and added-by, filled from the event log

**Files:**
- Modify: `lib/gateway/sqlite/schema.go` (append 17), `schema.sql` (regenerated), `real_test.go`
- Test: `lib/gateway/sqlite/store_test.go`, `backup_test.go`

**Interfaces:**
- Produces:
  ```sql
  ALTER TABLE task ADD COLUMN parent_id TEXT REFERENCES task(id) ON DELETE SET NULL;
  ALTER TABLE task ADD COLUMN done_reason TEXT;   -- why it's ready to remove; NULL when not marked
  ALTER TABLE task ADD COLUMN done_at TEXT;
  CREATE INDEX task_parent ON task(parent_id);
  ALTER TABLE worktree ADD COLUMN added_by TEXT;  -- the actor's JSON (Decision 5); NULL when not known
  ```
- **The parent backfill.** For each task with a `task_created` event where `actor = 'agent'`, `actor_task` is set, and `actor_task <> task`, the acting task's id is the first of:
  1. the session of the event's `actor_pane`: `pane.session_id`, which is a task id;
  2. the `task_id` of the newest event at or before it whose `task` is the `actor_task` name.

  It is kept only if that task exists now, is older than the child, and isn't the child.
- **The `added_by` backfill.** Each worktree takes the newest `worktree_added` event with its member row's `task_id` and its `repo_name`.
  - A user's event gives `{"kind":"user"}`.
  - An agent's gives its `task_id`: the event's own `task_id` when `actor_task = task`, otherwise the acting task found as above. It also gives its `pane`.
  - No event gives NULL.

- [ ] **Step 1: Write these failing tests.** Each opens at 16 (`openAt(t, p, 16)`) and inserts rows by SQL.
  - `TestMigration17Schema`:
    - `PRAGMA table_info(task)` ends with `parent_id, done_reason, done_at`, and `worktree`'s ends with `added_by`;
    - `pragma_foreign_key_list('task')` has `parent_id` → `task` `SET NULL`;
    - `task_parent` exists;
    - deleting a parent sets its child's `parent_id` NULL;
    - `foreign_key_check` is empty.
  - `TestMigration17FindsEachAgentMadeTasksParent`. Tasks, by `created_at`: `P` 09:00, `U` 09:10, `C` 10:00, `R` 11:00, `D` 12:00. The events:
    - `C`: an agent in `P` (`actor_task = 'P'`, `actor_pane` a live pane of `P`);
    - `R`: an agent in `P` while `P` was called `P0` (`actor_task = 'P0'`, no pane row; an earlier event names `P0` with `P`'s id);
    - `U`: the user;
    - `D`: an agent of removed task `X` (its id only in events).

    Assert `parent_id`: `C` = `P`, `R` = `P`, `U` NULL, `D` NULL, `P` NULL.
  - `TestMigration17TakesTheParentByItsNameAtTheTime`:
    - removed task `X` was called `N` until 09:30;
    - live task `Y`, created 10:30, is called `N` now;
    - `C`, created 10:00 by an agent with `actor_task = 'N'`, gets NULL, not `Y`.
  - `TestMigration17RecordsWhoAddedEachWorktree`. In task `T`:
    - `w1`, added by an agent with `actor_task = 'T'` → `{"kind":"agent","task_id":"<T>","pane":"<pane>"}`;
    - `w2`, added by an agent of `P` → its `task_id` is `P`;
    - `w3`, added by the user → `{"kind":"user"}`;
    - `w4`, no event → NULL;
    - `w5`, added twice → the newer event's actor.

    Compare the JSON with `json_extract`, not as text.
  - `TestOpeningAt16BacksUpBefore17`: `backups/wisp-before-17.db`'s newest migration is 16.
- [ ] **Step 2:** Run `go test ./lib/gateway/sqlite -run 'Migration17|At16' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Append migration 17. Its comment:
  - names the new foreign key and why nothing is rebuilt (Decision 2);
  - says how each backfill finds its row;
  - says that a parent no longer there means none.

  Pin tests that migrate an old schema all the way and assert on columns to `migrations[:16]`. Regenerate `schema.sql`.
- [ ] **Step 4:** Run the full suite, deplint, lint and `mise exec -- sqlc diff`. Expected: PASS.
- [ ] **Step 5:** Rewrite `TestRealDatabaseMigrates`. `WISP_TEST_DB` names a `.backup` copy at 16.
  - Before migrating it reads, read-only:
    - each table's count;
    - for each worktree, today's decision: does its newest `worktree_added` event (by `task_id` and `repo`) have `actor = 'agent'` and `actor_task = task`?
  - After migrating it asserts:
    - every count is unchanged;
    - each worktree's `added_by` gives the same decision;
    - every `parent_id` names an older task, and no task is its own ancestor;
    - `foreign_key_check` is empty.

  Run it on a fresh copy, and put the commands, counts and output in the report. On 2026-12-11 the copy had 4 tasks, 6 worktrees and 186 events. A dry run of the backfills on it gave:
  - 0 parents: `prune-logs`'s parent, `bump-deps`, is removed;
  - 3 worktrees with `added_by`: `wisp/backend` and `prune-logs/tools` added by their own task's agent, and `prune-logs/backend` added by `bump-deps`'s agent.
- [ ] **Step 6:** Commit: `sqlite: migration 17 adds task parents, the done mark and worktree.added_by`.

### Task 62: domain-task reads and writes parents and the done mark

**Files:**
- Modify: `lib/domain-task/task/queries.sql`, `codec.go`, `query.go`/`mutate.go` (as 5c left them), `task.go`, `lookup.go`, `doc.go`
- Create: `lib/domain-task/subtasks/subtasks.go`, `subtasks_test.go`
- Modify: `lib/domain-task/.deplint.rules.yml` (`subtasks: [task, members]`), `lib/domain-task/README.md`
- Test: `lib/domain-task/task/*_test.go`

**Interfaces:**
- Produces, in `domain-task/task`:
  ```go
  type Task struct {
      ID         ID
      Name       string
      Folder     string
      Number     int
      About      string
      ParentID   ID        // "" for none
      DoneReason string    // "" when not marked ready to remove
      DoneAt     time.Time // zero when not marked
  }
  // parent is set only when the task is made now; "" for none. A parent that
  // isn't a task fails: parent task "<parent>" doesn't exist.
  func CreateInTask(tx sqlite.Tx, name, folder string, createdAt time.Time, parent ID) (taskID ID, newTask bool, err error)
  func Parents(q sqlite.Tx) (map[ID]ID, error)                // child → parent, tasks with one only
  func All(q sqlite.Tx) (map[ID]Task, error)                  // every row; Number is 0
  func SetDone(tx sqlite.Execer, id ID, reason string, at time.Time) error // reason "" clears both columns
  ```
  `GetTask` and `FindTask` fill the new fields.
- Produces, in `domain-task/subtasks`:
  ```go
  func Children(parents map[task.ID]task.ID, id task.ID) []task.ID    // sorted
  func Descendants(parents map[task.ID]task.ID, root task.ID) []task.ID // breadth first, children sorted; never root; each once, even on a cycle
  // Scope is id, its descendants, and their worktrees. An id with no task row gives an empty Scope.
  func Scope(q sqlite.Tx, id task.ID) (actor.Scope, error)
  ```
  `actor.Scope` is created here, in `lib/common/actor/actor.go`: `type Scope struct{ Tasks, Worktrees []string }`. Task 67 adds its methods.

- [ ] **Step 1: Write the failing tests.**
  - `TestCodecTaskRoundTrips`, extended: `ParentID ""` ↔ NULL, a zero `DoneAt` ↔ NULL, and set values read back equal.
  - `TestCreateInTaskRecordsTheParentOnlyWhenItMakesTheTask`:
    - a new `C` with parent `P` → `GetTask(C).ParentID == P`;
    - `CreateInTask` of the existing `C` with parent `U` leaves it `P`.
  - `TestCreateInTaskRefusesAParentThatIsntATask`: the error is `parent task "<id>" doesn't exist`, and no row is written.
  - `TestSetDoneMarksAndClears`:
    - reason `merged` at `t` → `DoneReason == "merged"`, `DoneAt == t`;
    - then `""` → both zero.
  - `TestDescendantsWalksTheTree`: with `P→C`, `C→D`, `P→E`, `U`:
    - `Descendants(P)` = `[C E D]`, `Descendants(C)` = `[D]`, `Descendants(U)` = `[]`;
    - `Children(P)` = `[C E]`.
  - `TestDescendantsStopsOnACycle`: `A→B`, `B→A`. `Descendants(A)` = `[B]`, and it returns.
  - `TestScopeIsTheTaskItsSubTasksAndTheirWorktrees`:
    - `Scope(P).Tasks` = `[P C E D]`, and `.Worktrees` holds exactly their members;
    - `Scope(D).Tasks` = `[D]`;
    - an unknown id gives `Scope{}`.
- [ ] **Step 2:** Run `go test ./lib/domain-task/... -count=1`. Expected: FAIL.
- [ ] **Step 3:** Add the queries, regenerate, and implement.
  - Every caller of `CreateInTask` passes `""` for now; Task 63 passes the parent.
  - Update the rules file and regenerate the README. `subtasks/doc.go` says scope is computed here and checked by the policy.
- [ ] **Step 4:** Run the full suite, deplint, lint and `sqlc diff`. Expected: PASS.
- [ ] **Step 5:** Commit: `task: parents, sub tasks and the done mark`.

### Task 63: An agent's new task is its sub task, and every worktree records who added it

**Files:**
- Modify:
  - `lib/common/actor/actor.go`: `TaskID`, and JSON tags;
  - `lib/domain-worktree/worktree/queries.sql`, `codec.go`, `record.go`: `AddedBy`;
  - `command/actor.go` (`currentActor`), `command/task.go` (`addRecords`, `addTask`);
  - `command/sandbox_test.go`: the `asAgentIn` helper;
  - `lib/domain-worktree/README.md`, `doc.go`.
- Test: `lib/domain-worktree/worktree/codec_test.go`, `command/task_test.go`, `command/remove_test.go`, `command/archive_test.go`, new `command/subtask_e2e_test.go`

**Interfaces:**
- Produces:
  ```go
  // common/actor
  type Actor struct {
      Kind   string `json:"kind"`
      Task   string `json:"-"`                 // the acting task's name, for the event log
      TaskID string `json:"task_id,omitempty"` // the acting task's qid
      Pane   string `json:"pane,omitempty"`
  }
  // domain-worktree/worktree: Worktree gains AddedBy actor.Actor (Kind "" when not known; NULL in the row)
  // command
  func addRecords(st *sqlite.Store, w *task.Worktree, folder string, by actor.Actor) error
  // sandbox_test.go: runs `wisp args…` with CLAUDECODE=1 in a new window of task's session and
  // waits for it (tmux wait-for); env adds VAR=value pairs before the command.
  func (s *sandbox) asAgentIn(task string, env []string, args ...string) (out string, err error)
  ```
- Changes:
  - `currentActor` takes the task from the tmux pane's `@ws_session` (resolved to a qid by `resolveSessionTag`), so a pane wisp never tagged still has its task. `TaskID` is that qid, and `Task` is its session's `tmux_name`, read through `domain-session/session.Get`.
  - `addRecords` passes `by.TaskID` as the parent when `by.Kind == actor.Agent`. It writes `AddedBy = actor.Actor{Kind: by.Kind, TaskID: by.TaskID, Pane: by.Pane}`.
  - `saveOldLayout` (import, adopt) leaves `AddedBy` zero.

- [ ] **Step 1: Write the failing tests.**
  - `TestCodecReadsAddedBy`: NULL → zero `Actor`, the backfill's JSON with a null key → that key empty, and a written `Actor` reads back equal.
  - `TestAnAgentsNewTaskIsItsSubTask`: `addRecords` with `Actor{Kind: agent, TaskID: P}` making `C` → `C`'s parent is `P`, and `added_by` is `{"kind":"agent","task_id":"<P>"}`.
  - `TestYourNewTaskHasNoParent`: a user actor in `P`'s pane → `parent_id` NULL, and `added_by` is `{"kind":"user"}`.
  - `TestAddingARepoKeepsTheTasksParent`.
  - `TestRemovingAParentLeavesItsSubTasks` (Review Focus 2). Setup: `P→C→D`, each with a worktree and session. `deleteRecords` of `P`'s last worktree leaves:
    - `P` gone;
    - `C` with `parent_id` NULL;
    - `D` with parent `C`;
    - `C`'s and `D`'s worktree, member and session rows as they were.
  - `TestArchivingAParentLeavesItsSubTasks`: after `setTaskArchived(P)`, `C`'s worktrees aren't archived, and its parent is still `P`.
  - `TestAgentAddFromInsideATaskMakesASubTask` (e2e). `s.asAgentIn("P", nil, "add", "C", "--repos", "backend", "--no-attach")` exits 0, and `SELECT parent_id FROM task WHERE name='C'` is `P`'s id.
- [ ] **Step 2:** Run `go test ./lib/domain-worktree/... ./command -run 'AddedBy|SubTask|NoParent|KeepsTheTasksParent|AParent' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement. Every other `addRecords` caller passes `currentActor(st)`.
- [ ] **Step 4:** Run the full suite, deplint, lint and `sqlc diff`. Expected: PASS.
- [ ] **Step 5:** Commit: `add: an agent's new task is its sub task; worktrees record who added them`.

### Task 64: The picker nests sub tasks under a live parent

> Replaced: the picker no longer nests sub tasks. Decision 12 has the rule it follows now, and `pick/model.go`'s `liveParents` replaced `nest`.

**Files:**
- Modify: `pick/data.go` (`Item.ParentID`; `Load` reads `task.All`), `pick/model.go` (`rows`, new `nest`), `pick/view.go` (`viewList`)
- Test: `pick/model_test.go`, `pick/view_test.go`, `pick/data_test.go`

**Interfaces:**
- Produces:
  ```go
  // Item gains ParentID string: its parent task's id, "" for none.
  type nested struct {
      it      *Item
      depth   int           // 0 for a row that stands alone
      section status.Status // its family's: the most urgent status among the family's members
  }
  // nest orders sorted items into families (Decision 12). Every item appears once.
  func nest(sorted []*Item) []nested
  ```
  `row` gains `depth`. `rows()` groups by `nested.section`, and a header counts the rows under it.

- [ ] **Step 1: Write the failing tests.** All items are live unless a case says otherwise.
  - `TestRowsNestSubTasksUnderTheirLiveParent`. Items:
    - `P`, idle;
    - `C`, needs you since 10:00, parent `P`;
    - `D`, working, parent `C`;
    - `E`, done, parent `P`;
    - `U`, needs you since 09:00.

    `rows()` is the header `NEEDS YOU · 5`, then `U` 0, `P` 0, `C` 1, `D` 2, `E` 1 (key, depth).
  - `TestASubTaskOfAStoppedParentStandsAlone`: `P` not live → `C` is under `NEEDS YOU` at depth 0. With `.`, `P` is under `NO SESSION`.
  - `TestAnArchivedSubTaskStandsAlone`.
  - `TestASubTaskWhoseParentIsFilteredOutStandsAlone`: filter `C` → one row, `C`, depth 0.
  - `TestNestSurvivesACycle`: `A`'s parent is `B` and `B`'s is `A`. Each appears once, and it returns.
  - `TestViewIndentsASubTask`: at width 60, `C`'s row has two spaces between its icon's column and `C`, and its age column lines up with `P`'s. Its second line is indented two more spaces than `P`'s.
- [ ] **Step 2:** Run `go test ./pick -run 'Nest|SubTask|Indents' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement. `nest` keeps `Sort`'s order between families (by each family's most urgent member) and within a family. The name is padded to `lw-9-2*depth` after its indent.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS. Every existing picker test still passes unchanged (no item has a parent there).
- [ ] **Step 5:** Commit: `picker: sub tasks sit under their live parent`.

### Task 65: `wisp info` lists the parent and sub tasks

**Files:**
- Modify: `command/info.go`
- Test: `command/info_test.go`

**Interfaces:**
- Consumes: `task.Parents`, `subtasks.Children`, `task.GetTask`.
- After the `about` row (or `task` when there's none):
  - `parent` with the parent's name, when it has one;
  - one `sub task` row per direct sub task, sorted by name.

  The row format stays `%-10s %s`.

- [ ] **Step 1:** Write the failing test `TestInfoListsParentAndSubTasks`, with `P→C`, `P→E`, `C→D`:
  - `wisp info C` contains `"parent     P\n"` and `"sub task   D\n"`;
  - `wisp info P` contains `"sub task   C\nsub task   E\n"` and no `D` row;
  - `wisp info U` has neither row.
- [ ] **Step 2:** Run it. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `info: a task's parent and sub tasks`.

### Task 66: Rehearsal on the real database, rollback and docs

**Files:**
- Modify: `README.md`:
  - Tasks: an agent's new task is its sub task, and outlives its parent;
  - The picker: nesting;
  - Install: the rollback example names `wisp-before-17.db`.
- Modify: `lib/domain-task/README.md` (`parent_id`, `subtasks`), `lib/domain-worktree/README.md` (`added_by`), `skill/SKILL.md` ("Start a separate task": the new task is a sub task of yours)

- [ ] **Step 1: Same output before and after.**
  1. Take two `.backup` copies of the owner's database (at 16).
  2. Build `origin/main` and this branch.
  3. In a sandbox, run on each copy: `wisp list --all`, then `wisp info <task>` and `wisp explain <task>` for every task. Use the old build on copy A and the new build on copy B.

  Expected: `diff` is empty (the copy has no parents and no marks).
- [ ] **Step 2: Rollback.** On copy B:
  - `backups/wisp-before-17.db` reads 16 with `sqlite3 -readonly`;
  - the old build's `wisp list` refuses, naming `17_parent-done-added-by`;
  - its `wisp db restore` puts back `wisp-before-17.db`;
  - `wisp list --all` then matches copy A.

  Put the commands and output in the report.
- [ ] **Step 3:** Update the docs. Run `go run ./tools/deplint diagram`. Expected: no change beyond Task 62's README.
- [ ] **Step 4:** Run the full suite, deplint, lint and `sqlc diff`. Expected: PASS.
- [ ] **Step 5:** Commit: `docs: sub tasks`. The PR body says:
  - how to roll back: install the previous build, then `wisp db restore ~/.local/state/wisp/backups/wisp-before-17.db`;
  - that anything recorded after migrating is lost.

**3f-1 is merged and installed, and the owner's database is at 17, before 3f-2 starts.**

---

## 3f-2: scope and `wisp done` (PR `arch/3f-scope-done`)

### Task 67: An agent's task comes from its process's pane, and its Actor carries its scope

**Files:**
- Modify: `lib/common/actor/actor.go`, `command/actor.go`, `command/status.go` (`processParents` moves to `actor.go` unchanged)
- Test: `lib/common/actor/actor_test.go`, `command/actor_test.go`, `command/subtask_e2e_test.go`

**Interfaces:**
- Produces:
  ```go
  // common/actor
  func (s Scope) HasTask(id string) bool
  func (s Scope) HasWorktree(id string) bool
  // Actor gains: Scope Scope `json:"-"`
  // command/actor.go
  // actingPane is the pane whose PID is the nearest ancestor of self, self included. It stops at
  // pid 1, a pid with no parent, or a pid seen before.
  func actingPane(self int, parents map[int]int, panes []tmux.Pane) (tmux.Pane, bool)
  ```
- Changes in `currentActor`:
  - For an agent, the pane comes from `actingPane(os.Getpid(), processParents(), listPanes())`, never `$TMUX_PANE`.
  - Then come `TaskID` and `Task` (Task 63), and `Scope = subtasks.Scope(st.DB, id)`, where `id` is `task.ParseID(TaskID)`: the tag came from tmux.
  - It is computed once per `*sqlite.Store` (a package map, cleared in tests by `t.Cleanup`).
  - For you it is as today.

- [ ] **Step 1: Write the failing tests.**
  - `TestScopeHas`: `Scope{Tasks: [a b]}` has `a`, not `c`; the zero `Scope` has nothing.
  - `TestActingPaneIsTheNearestPaneAncestor`, a table with parents `500→400→300→1` and panes with PID 300 (`%3`) and 400 (`%4`):
    - self 500 gives `%4`;
    - self 400 gives `%4`;
    - with only `%3`, it gives `%3`;
    - with no pane on the chain, it gives false;
    - with `500→500`, it gives false and returns.
  - `TestAnAgentsTaskIsItsPanesNotTMUX_PANEs` (e2e, Review Focus 3). With tasks `A` and `B`, `s.asAgentIn("A", []string{"TMUX_PANE=" + <B's agent pane>}, "about", "x")`:
    - sets `A`'s line to `x`;
    - leaves `B`'s as it was.
  - `TestAnAgentOutsideAnyPaneHasNoScope` (e2e): `CLAUDECODE=1 wisp about A "x"` run from the test process fails with `agents can't set another task's outcome line: it belongs to that task's agents; ask the user`, as today.
- [ ] **Step 2:** Run `go test ./lib/common/actor ./command -run 'Scope|ActingPane|TMUX_PANE|OutsideAnyPane' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `actor: an agent's task comes from its own pane, with its scope`.

### Task 68: Policy rules have conditions

**Files:**
- Modify: `lib/domain-platform-policy/policy/policy.go`, `policy.yaml`, `lib/domain-platform-policy/check/check.go`, `README.md`
- Modify: `command/actor.go`. `refuseAgent(resource, action string)` keeps its signature and passes `check.Facts{}`. With no facts, `not_sub_task` holds, so agents are refused exactly as today. Task 69 changes the signature.
- Test: `policy/policy_test.go`, `check/check_test.go`

**Interfaces:**
- Produces:
  ```go
  // policy
  type Entry struct {
      What string `yaml:"what"`
      Deny []Rule `yaml:"deny"`
  }
  type Rule struct {
      Roles  []string `yaml:"roles"`  // user and/or agent
      When   string   `yaml:"when"`   // a condition's name; "" refuses always
      Reason string   `yaml:"reason"`
  }
  type Policy map[string]Entry
  // check
  type Facts struct {
      Task        string // the target task's qid
      Worktree    string // the target worktree's qid
      AddedByTask string // the task whose agent added the worktree; "" when the user did, or not known
  }
  func Check(a actor.Actor, resource, action string, f Facts) error // *Refusal, its Error() as today
  func Conditions() []string // outside_scope, not_sub_task, own_task_not_added_here
  ```
- The conditions, for actor `a` and facts `f`:
  - `outside_scope`:
    - with `f.Task` set: `!a.Scope.HasTask(f.Task)`;
    - else with `f.Worktree` set: `!a.Scope.HasWorktree(f.Worktree)`;
    - else true.
  - `not_sub_task`: `f.Task == "" || f.Task == a.TaskID || !a.Scope.HasTask(f.Task)`.
  - `own_task_not_added_here`: `f.Task != "" && f.Task == a.TaskID && f.AddedByTask != a.TaskID`.
- `policy.yaml`. Every entry's rules have `roles: [agent]`. This task converts the first seven rows. Task 69 adds the last four together with the calls that use them, because `TestRefuseAgentCallsMatchPolicy` fails on a rule no call names.

  | Key | what | when → reason |
  |---|---|---|
  | `task/archive` | archive a task | `not_sub_task` → it stops every agent in the task |
  | `task/rename` | rename a task | `not_sub_task` → it moves the task's folder, branches and session under its agents |
  | `task/resume` | resume a task | `not_sub_task` → resuming switches the user's terminal |
  | `task/remove` | remove a whole task, or its last worktree | `not_sub_task` → it deletes the task its agents work in |
  | `task/migrate` | migrate tasks | always → it moves every task's folders |
  | `picker/open` | use the picker | always → the picker switches the user's terminal |
  | `worktree/force-remove` | force a remove | always → it throws away unsaved work |
  | `worktree/remove` | remove that worktree | `outside_scope` → it's outside their task and its sub tasks; `own_task_not_added_here` → their task's agents didn't add it |
  | `task/add-repo` | add a repo to that task | `outside_scope` → it's outside their task and its sub tasks |
  | `task/setup` | rerun that task's setup | `outside_scope` → it's outside their task and its sub tasks |
  | `task/set-about` | set another task's outcome line | `outside_scope` → it belongs to that task's agents |

- [ ] **Step 1: Write the failing tests.**
  - `TestCheckFollowsTheScopeTable`, a table run through the unexported `checkWith(p policy.Policy, …)` on this table's YAML, inline. The rows for the seven converted keys also run through `Check` on the embedded file. The agent is `Actor{Kind: agent, TaskID: P, Scope: {Tasks: [P C], Worktrees: [wP wP2 wC]}}`; the user is `Actor{Kind: user}`.

    | Key, facts | Agent gets |
    |---|---|
    | `task/archive {Task:C}` | nil |
    | `task/archive {Task:P}` and `{Task:U}` | `agents can't archive a task: it stops every agent in the task; ask the user` |
    | `worktree/remove {Task:P, Worktree:wP, AddedByTask:P}` | nil |
    | `worktree/remove {Task:P, Worktree:wP2}` | `agents can't remove that worktree: their task's agents didn't add it; ask the user` |
    | `worktree/remove {Task:C, Worktree:wC}` | nil |
    | `worktree/remove {Task:U, Worktree:wU}` | `agents can't remove that worktree: it's outside their task and its sub tasks; ask the user` |
    | `task/set-about {Task:C}` | nil |
    | `task/set-about {Task:U}` | `agents can't set another task's outcome line: it belongs to that task's agents; ask the user` |
    | `task/migrate {}` | today's text |

    The user gets nil for every row.
  - `TestAnAgentWithNoTaskIsRefusedEveryScopedAction`: `Actor{Kind: agent}` is refused every key with a `when`, whatever the facts.
  - `TestEveryConditionInThePolicyExists`: each `when` in the file is in `Conditions()`.
  - `TestParseRefusesABadEntry`: an entry with no `what` or no `deny`, or a rule with no `roles`, no `reason`, or a role other than `user` or `agent`, fails with `policy file: <key>: …`.
- [ ] **Step 2:** Run `go test ./lib/domain-platform-policy/... -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement. `check`'s `mustLoad` panics on an unknown condition. Update the README: rules have conditions, and the caller passes `Facts`.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS, with `refuse_agent_test.go` and every refusal text unchanged.
- [ ] **Step 5:** Commit: `policy: rules have conditions on the caller's scope`.

### Task 69: Every command an agent may run follows the scope table

**Files:**
- Modify: `command/actor.go` (`refuseAgent`), `remove.go` (`agentMayRemove` goes), `archive.go`, `rename.go`, `resume.go`, `migrate.go`, `pick.go`, `about.go`, `setup.go` (`rerun`), `task.go` (`addTask`), `command/refuse_agent_test.go`
- Modify: `skill/SKILL.md` ("Ask the user": the scope table in words), `skill/skill_test.go`, `README.md` ("For agents": what an agent may do, by scope)
- Test: new `command/scope_e2e_test.go`

**Interfaces:**
- Changes: `func refuseAgent(by actor.Actor, resource, action string, f check.Facts)`. `TestRefuseAgentCallsMatchPolicy` checks arguments 2 and 3 are string literals.
- Adds the last four rows of Task 68's table to `policy.yaml`, and their cases to `TestCheckFollowsTheScopeTable` through `Check`.
- Each call comes after the target is resolved:

  | Command | Key | Facts |
  |---|---|---|
  | `archive`, `rename`, `resume` | `task/archive`, `task/rename`, `task/resume` | `{Task}` |
  | `remove`: the whole task or its last worktree | `task/remove` | `{Task}` |
  | `remove`: one worktree | `worktree/remove` | `{Task, Worktree, AddedByTask}` (`AddedByTask` = `w.AddedBy.TaskID` when its `Kind` is agent) |
  | `remove --force` / `--allow-unpushed` | `worktree/force-remove` | `{}` |
  | `add` to an existing task | `task/add-repo` | `{Task}` |
  | `setup [<target>]` | `task/setup` | `{Task}` per target |
  | `about` | `task/set-about` | `{Task}` |
  | `migrate`, `pick` | as today | `{}` |

- An agent's `resume` never attaches, as an agent's `add` doesn't (`noAttach = true`).

- [ ] **Step 1: Write the failing tests.** All are e2e, through `s.asAgentIn("P", …)`. In the sandbox:
  - `P` has three repos, with `backend` added by `P`'s agent and the others by you;
  - `C` is `P`'s sub task, with two repos;
  - `U` has one repo.

  The tests:
  - `TestAnAgentArchivesRenamesAndResumesOnlyItsSubTasks`:
    - `archive C` exits 0, and `C` is archived;
    - `resume C` exits 0, `C`'s session runs, and the test client's session is unchanged;
    - after `archive C`, `rename C C2` exits 0;
    - `archive P` and `archive U` each fail with exit 1 and today's text.
  - `TestAnAgentRemovesWorktreesByTheScopeTable` (Review Focus 1):
    - `remove P/backend` exits 0;
    - `remove P/frontend` fails with `agents can't remove that worktree: their task's agents didn't add it; ask the user`;
    - `remove C/frontend` exits 0;
    - `remove U/backend` fails with `…: it's outside their task and its sub tasks; ask the user`;
    - `remove C` exits 0;
    - `remove P` fails with `agents can't remove a whole task, or its last worktree: it deletes the task its agents work in; ask the user`.
  - `TestAnAgentCanForceNothing`: `remove C/frontend --force` fails with today's force text.
  - `TestAnAgentAddsReposAndRerunsSetupOnlyInScope`:
    - `add C --repos tools --no-attach` and `setup C` exit 0;
    - `add U --repos frontend --no-attach` and `setup U` fail with the Decision 10 texts;
    - nothing changed in `U` (worktree and setup run counts).
  - `TestAnAgentSetsItsSubTasksOutcomeLine`: `about C "x"` sets it; `about U "x"` fails with today's text.
  - `TestAnAgentWithNoTaskCanStillStartOne` (Review Focus 3). `CLAUDECODE=1 wisp add N --repos backend --no-attach`, run from outside tmux:
    - exits 0;
    - `N` has no parent.
- [ ] **Step 2:** Run `go test ./command -run 'AnAgent|RefuseAgent' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement. Delete `agentMayRemove`. Update the skill and README. `skill_test` also requires the words `sub task`.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS. Then run `grep -rn 'isAgent()' command --include='*.go' | grep -v _test`. Expected: only `actor.go`, `title.go`, `daemon.go`, and the `noAttach` lines in `task.go` and `resume.go`.
- [ ] **Step 5:** Commit: `command: agents act on their task and its sub tasks, by the scope table`.

### Task 70: `wisp done` marks a task ready to remove

**Files:**
- Create: `command/done.go`, `command/done_test.go`
- Modify: `main.go` (the case, usage and help line), `command/complete.go` (`done`, `nameArg["done"] = 1`, flag `--clear`), `command/info.go` (the `done` row), `lib/domain-platform-events/log/log.go` (two kinds), `lib/domain-platform-policy/policy/policy.yaml` (`task/done`), `skill/SKILL.md`, `README.md`

**Interfaces:**
- Produces:
  ```go
  func RunDone(args []string) // wisp done [<task>] "<reason>" | wisp done [<task>] --clear
  // eventlog
  const DoneMarked = "done_marked"   // detail: reason
  const DoneCleared = "done_cleared"
  ```
  The policy entry is `task/done`: what `mark that task ready to remove`, rule `outside_scope` → `it's outside their task and its sub tasks`.
- Copy, exact:
  - usage: `usage: wisp done [<task>] "<reason>" | wisp done [<task>] --clear`;
  - a `<task>/<repo>` target: `a task is marked whole; wisp done <task> "<reason>" marks it`;
  - marked: `wisp: <task> is ready to remove: <reason>; the user removes it (x in the picker, or wisp remove <task>)`;
  - cleared: `wisp: <task> is no longer marked ready to remove`;
  - `wisp info`'s row: `done       <reason> (marked Jan 2 15:04)`, after `about`;
  - help: `done       Mark a task ready to remove, with why; the user removes it; --clear withdraws`.
- The reason goes through `oneLineText`; an empty one is a usage error. `task.SetDone` and the event share one transaction.

- [ ] **Step 1: Write the failing tests.**
  - `TestDoneMarksAndClears`:
    - `wisp done P "merged in #31"` prints the marked line;
    - `GetTask(P).DoneReason` = `merged in #31`;
    - one `done_marked` event has detail `{"reason":"merged in #31"}`;
    - `--clear` prints the cleared line and leaves both columns NULL.
  - `TestDoneRefusesAWorktreeAndAnEmptyReason`.
  - `TestInfoShowsTheMark`.
  - In `scope_e2e_test.go`, `TestAnAgentMarksOnlyInScope`: `done P "x"` and `done C "x"` exit 0; `done U "x"` fails with the Decision 10 text.
- [ ] **Step 2:** Run `go test ./command -run 'Done|Mark' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement. The skill gains a section: when your task's work is merged or abandoned, run `wisp done "<reason>"`; the user removes it. `skill_test` requires `wisp done`.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `done: an agent proposes removing its task, with why`.

### Task 71: The picker shows the mark, and `x` names it

**Files:**
- Modify: `pick/data.go` (`Item.Done`, `Item.DoneAt` from `task.All`), `pick/view.go` (second line, detail, `bottomLine`), `README.md` (The picker)
- Test: `pick/view_test.go`

**Interfaces:**
- The second line under a marked task is `ready to remove: <reason>` in `accent`, in place of its outcome line.
- The detail pane's first line after the head is `ready to remove: <reason> · <ago>`.
- The confirmation is ` remove <key>? ready: <reason>; its worktree and session go; <branch>  [y/N]`. An unmarked task's stays as today.

- [ ] **Step 1: Write the failing tests:**
  - `TestAMarkedTaskShowsWhyItsReady`;
  - `TestConfirmingRemoveNamesTheReason`;
  - `TestAnUnmarkedTasksConfirmationIsUnchanged`. Its exact text is today's.
- [ ] **Step 2:** Run `go test ./pick -run 'Marked|Confirm' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement and update the README.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS. Then run `wisp list --all`, `info` and `explain` on a `.backup` copy with the old and new builds, as in Task 66 Step 1. Expected: no diff.
- [ ] **Step 5:** Commit: `picker: a task ready to remove says why, and x names it`. The PR body says there's no migration, so rolling back is installing the previous build.

**3f-2 is merged and installed before 3f-3 starts.**

---

## 3f-3: notifications (PR `arch/3f-notify`)

### Task 72: Migration 18 adds `pending_notification`

**Files:**
- Modify: `lib/gateway/sqlite/schema.go` (append 18), `schema.sql`, `real_test.go`
- Test: `lib/gateway/sqlite/store_test.go`, `backup_test.go`

**Interfaces:**
- Produces:
  ```sql
  CREATE TABLE pending_notification (
    agent_id     TEXT UNIQUE REFERENCES agent(id) ON DELETE CASCADE,
    setup_run_id INTEGER UNIQUE REFERENCES setup_run(id) ON DELETE CASCADE,
    pane_id      TEXT NOT NULL REFERENCES pane(id) ON DELETE CASCADE,
    status_since TEXT NOT NULL,   -- the status's since, as status.since holds it
    due_at       TEXT NOT NULL,
    CHECK ((agent_id IS NULL) <> (setup_run_id IS NULL)));
  CREATE INDEX pending_notification_due ON pending_notification(due_at);
  ```

- [ ] **Step 1: Write the failing tests:**
  - `TestMigration18Schema`:
    - the columns are as listed;
    - the three foreign keys cascade;
    - a row with both or neither owner fails;
    - a second row for one agent fails;
    - deleting the agent, run or pane deletes its row (Review Focus 5).
  - `TestOpeningAt17BacksUpBefore18`.
- [ ] **Step 2:** Run them. Expected: FAIL.
- [ ] **Step 3:** Append 18. Its comment says it is the waiting room `status/notify` owns, and that stage 7's timer reads the same rows. Regenerate `schema.sql`.
- [ ] **Step 4:** Point `TestRealDatabaseMigrates` at a copy at 17. It asserts unchanged counts, an empty `pending_notification`, and an empty `foreign_key_check`. Run it on a fresh copy, and report the output.
- [ ] **Step 5:** Run the full suite, deplint, lint and `sqlc diff`. Expected: PASS. Commit: `sqlite: migration 18 adds pending_notification`.

### Task 73: `domain-platform-notification` delivers through a desktop channel

**Files:**
- Create: `lib/domain-platform-notification/channel/channel.go`, `channel_test.go`, `desktop/desktop.go`, `desktop_test.go`
- Modify: both `doc.go` files and `README.md`

**Interfaces:**
- Produces:
  ```go
  // channel
  type Note struct{ Title, Message, Mood, Pane string } // Pane: the tmux pane (%N) a click goes to
  const (MoodNeedsYou = "needs-you"; MoodDone = "done"; MoodFailed = "failed")
  type Channel interface{ Deliver(Note) error }
  type Requests struct{ /* channels */ }
  func New(chs ...Channel) *Requests
  // Request is notification.requested: today it delivers to each channel in turn and joins
  // their errors; in stage 7 it writes the event, and each channel consumes it.
  func (r *Requests) Request(n Note) error
  // desktop
  type Desktop struct{ /* notify.Notifier */ }
  func New(n notify.Notifier) Desktop
  func (d Desktop) Deliver(n channel.Note) error // notify.Note{Title, Message, Pane, Mood}
  ```

- [ ] **Step 1: Write the failing tests:**
  - `TestRequestDeliversToEveryChannel`: two recording channels each get the note, and one channel's error doesn't stop the other. The returned error holds it.
  - `TestDesktopPassesTheNoteThrough`: a recorder `notify.Notifier` gets `Note{Title: "feat", Message: "done", Pane: "%3", Mood: "done"}`.
- [ ] **Step 2:** Run `go test ./lib/domain-platform-notification/... -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement. The README says `Request` is a call until the daemon, and an event after.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `platform-notification: a desktop channel`.

### Task 74: `status/notify` decides

**Files:**
- Create: `lib/domain-status/notify/notify.go`, `queries.sql`, `codec.go`, `internal/db/` (generated), `notify_test.go`
- Modify: `sqlc.yaml` (its entry), `lib/domain-status/notify/doc.go`, `lib/domain-status/README.md`

**Interfaces:**
- Produces:
  ```go
  const Delay = 2 * time.Second
  const Late = 30 * time.Second // a row this far past due is dropped undelivered
  // Schedule reads the pane's status. If it is needs you or done, Schedule
  // records it as pending until its since + Delay, keyed by its agent or
  // setup run. It never replaces a pending row with a newer status_since.
  func Schedule(st *sqlite.Store, paneID pane.ID) error
  func Drop(st *sqlite.Store, paneID pane.ID) error // on focus
  // Look reads a tmux pane: its session's name, and whether you're looking at it.
  type Look func(tmuxPane string) (session string, looking bool, err error)
  // Deliver deletes every row due by now, in one transaction. Then it
  // requests a note for each row that is:
  //   - no more than Late past due;
  //   - for a pane whose status still has the row's owner and since,
  //     and is needs you or done;
  //   - for a pane with a tmux pane, that look says you aren't looking at.
  func Deliver(st *sqlite.Store, now time.Time, look Look, r *channel.Requests) error
  func Mood(s status.Status, reason string) string // today's noteMood
  ```
- The note:
  - Title is `look`'s session;
  - Message is `status.Describe(status, reason)`, plus ` · <conversation title>` when the pane's agent has one (`agent.Get`);
  - Pane is the tmux pane;
  - Mood is `Mood(…)`.

- [ ] **Step 1: Write the failing tests.** They use a real store in a temp dir and a `Look` stub. Status `S` is set by `status.Set` at `since`.
  - `TestDeliverWaitsTwoSeconds`: needs you, `approval`, with the agent's title `Fix login`:
    - `Deliver` at `since+1.9s` requests nothing and keeps the row;
    - at `since+2s`, it requests exactly `Note{Title: "feat", Message: "needs you (approval) · Fix login", Mood: "needs-you", Pane: "%3"}`, and the row is gone.
  - `TestANewerStatusDropsIt`: needs you, then working 1 s later. `Deliver` at `+2s` requests nothing.
  - `TestAnOlderScheduleNeverReplacesANewerOne` (Review Focus 4): through the unexported `schedule(tx, owner, pane, since, now)`, insert `since=S2`, then `S1 < S2`. The row keeps `S2`.
  - `TestTwoDeliversRequestOnce` (Review Focus 4): two stores on one file call `Deliver` at once, from a barrier. Exactly one note in all.
  - `TestFocusDropsIt`: `Drop`, then `Deliver` → nothing.
  - `TestLookingAtThePaneDropsIt`: `look` says looking → nothing, and the row is gone.
  - `TestAGonePaneIsntNotified`: no tmux pane → nothing.
  - `TestALateRowIsDroppedUndelivered` (Review Focus 5): `Deliver` at `due+31s` → nothing, and the row is gone.
  - `TestAFailedSetupIsNotifiedByItsRun`:
    - a setup window's needs you, `setup failed` → the row has `setup_run_id` and no `agent_id`;
    - delivered with Mood `failed`.
  - `TestScheduleIgnoresWorkingAndIdle`.
  - `TestMood`: today's `TestAFailedTurnGetsTheFailedFace` cases, moved.
- [ ] **Step 2:** Run `go test ./lib/domain-status/notify -count=1`. Expected: FAIL.
- [ ] **Step 3:** Write `queries.sql`, add the `sqlc.yaml` entry, generate, and implement.
- [ ] **Step 4:** Run the full suite, deplint, lint and `sqlc diff`. Expected: PASS.
- [ ] **Step 5:** Commit: `status/notify: decide notifications from pending_notification`.

### Task 75: The commands schedule, drop and wake; `_notify` is the waker

**Files:**
- Modify: `command/status.go`:
  - `reportFrom` calls `notify.Schedule`, then `spawnNotify()`;
  - `markSeen` calls `notify.Drop` before `status.Seen`;
  - `RunNotify` becomes the waker;
  - `noteMood` and `notifyDelay` go.
- Modify: `command/status_test.go`, `command/learn_test.go` (they use `notify.Delay` and `notify.Mood`), `.deplint.rules.yml` (root: `command` gains `domain-platform-notification`)
- Modify: `README.md` ("Status": a notification follows after 2 s unless you're looking at the pane or look at it meanwhile)
- Test: `command/status_test.go`

**Interfaces:**
- Produces:
  ```go
  func spawnNotify()              // detached `wisp _notify`, no arguments
  func RunNotify(args []string)   // sleeps notify.Delay; Deliver(st, time.Now(), look, channel.New(desktop.New(gwnotify.FromEnv()))); any args ignored
  ```
  `look` is `tmux.PaneInfo`: the session, `Looking`, and the error.

- [ ] **Step 1: Write the failing tests** (sandbox, `WISP_NOTIFIER=log:<file>`):
  - `TestAStatusNotifiesOnceAfterTwoSeconds`. `wisp pane status needs_you --agent claude --pane %N` on a pane you aren't looking at:
    - after `notify.Delay + time.Second`, the log has exactly one line;
    - its fields after the time are `feat`, `needs you` and `%N`.
  - `TestLookingAtThePaneMeanwhileDropsIt` (Decision 16). Set needs you, then switch the client to the pane and run `wisp pane seen %N` within 1 s. After 3 s the log is empty.
  - `TestAnOldStyleNotifyDeliversNothingOfItsOwn`: `wisp _notify <display id> <since>`, with nothing pending, exits 0, and the log stays empty.
  - `TestTheCheckDoesntNotifyForAnInterruptedTurn` still passes unchanged.
  - Delete `TestNotifyStartedBeforeTheUpgradeFindsItsPane`: the waker takes no pane.
- [ ] **Step 2:** Run `go test ./command -run 'Notif|Looking' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement. Update the rules and regenerate `DEPENDENCIES.md`.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS. Then run `grep -rn 'gateway/notify' --include='*.go' lib command | grep -v _test`. Expected: only `desktop.go` and `status.go`'s `RunNotify`.
- [ ] **Step 5:** Commit: `status: notifications are scheduled and delivered through status/notify`.

### Task 76: Rehearsal, rollback and docs

**Files:**
- Modify: `README.md` (Install: `wisp-before-18.db`; State: pending notifications), `lib/domain-status/README.md`, `lib/domain-platform-notification/README.md`, `lib/domain-platform-events/README.md` (envelope and consumers wait for stages 6 and 7: Decision 1)

- [ ] **Step 1: Same output before and after.** As in Task 66 Step 1, on two copies at 17. Expected: no diff.
- [ ] **Step 2: Rollback.**
  - `backups/wisp-before-18.db` reads 17;
  - the old build refuses, naming `18_pending-notification`;
  - its `wisp db restore` puts back `-18`;
  - `wisp list --all` then matches.

  Put the output in the report.
- [ ] **Step 3: End to end in a sandbox** with the new build, `WISP_NOTIFIER=log:` and a fake `claude` that runs the hooks:
  - a turn ending while the pane is unfocused logs one note;
  - a turn ending while it is focused logs none;
  - a setup that fails logs one, with the failed text.

  Put the log in the report.
- [ ] **Step 4:** Update the docs. Run `go run ./tools/deplint diagram`. Expected: no change beyond Task 75's. Run the full suite, deplint, lint and `sqlc diff`. Expected: PASS.
- [ ] **Step 5:** Commit: `docs: notifications are decided by status and delivered by the platform`. The PR body says:
  - how to roll back (`wisp-before-18.db`);
  - that a notification pending at the install may be lost, as one pending at a reboot is today;
  - that after installing, the owner checks one real notification: end a turn in an unfocused pane, and see Wisp's face within about 2 s.

**3f-3 merged and installed completes stage 3, apart from sqlc if 5c still trails it.**
