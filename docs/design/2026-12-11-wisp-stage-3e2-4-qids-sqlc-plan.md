# wisp stage 3e-2, step 4: qids and sqlc

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Give every task, worktree, pane and agent a qid (`qid::<entity>:<uuidv7>`) as its id, keep today's 8-character id as its display id, pass `WISP_TASK_QID` to scripts, and then move every domain table's SQL into sqlc, with a CI check that generated code is current.

**Architecture:** Three PRs, each merged and installed before the next.
- **5a, qids:** the `qid.Qid` type, then migration 16. Migration 16 rewrites every id and every column that stores one, in one transaction. The UUIDv7s are derived from each row's `created_at` and its old id, so the old id can be read back out of the qid. Tags that tmux sessions got before the upgrade are read through the display id and never rewritten.
- **5b, sqlc on `worktree`:** a generated `schema.sql`, sqlc pinned in `mise.toml`, generated code checked in, and a CI job running `sqlc diff`.
- **5c, sqlc on every other table:** one task per domain, bottom up. Each domain gets its typed id (`task.ID`, `agent.ID`, …) in the same task as its codec.

**Tech Stack:** Go 1.26, `modernc.org/sqlite` v1.64.0 (SQLite 3.51), `github.com/google/uuid` v1.6.0 (already in `go.mod`), sqlc 1.31.1 installed by mise, the migration list in `lib/gateway/sqlite/schema.go`.

**Spec:** `docs/design/2026-12-09-wisp-layered-architecture-design.md`:
- "Ids": qid plus display id, no slug; existing ids become display ids; UUIDv7s from `created_at`;
- "Inside a domain": `queries.sql`, generated `db/`, codec, query, mutate, service;
- "Data model": every `id` column holds a qid, and every entity table has a `display_id`;
- "Setup": `WISP_TASK_QID` and `WISP_TASK_DISPLAY_ID`;
- "Left to the builder": sqlc configuration and its CI check.

The parent plan is `2026-12-10-wisp-stage-3e-schema-split-plan.md` (task 5). The previous step is `2026-12-11-wisp-stage-3e2-3-worktrees-plan.md`, which this plan follows in shape.

**Starts after:** step 3 (migrations 14 and 15, head `b818fcf`) is merged and installed, and the owner's database is at migration 15. On 2026-12-10 it was still at 13. Branches: `arch/3e2-4a-qids` from `origin/main`, then `arch/3e2-4b-sqlc` and `arch/3e2-4c-sqlc-tables`, each from `origin/main` after the previous one merges. Paths below are from the repo root.

## Decisions

1. **Primary keys are replaced, not doubled.** Every `id` becomes a qid, and the old id moves to `display_id`. Every column that stores an id is rewritten to the new value.
   - Alternative considered and rejected: keep the 8-character `id` as the key and add a `qid` column. That migration is cheap: no table rebuilds, no foreign keys rewritten, no tmux tags touched. But foreign keys would keep pointing at display ids, so Go code would carry two ids per row, and every query by qid would need a join. The design ("every `id` column holds a qid") would only be met later, by this same rewrite over more tables (workflow, event).
   - Why now: the data is small (on 2026-12-10: 4 tasks, 6 worktrees, 41 panes, 11 agents, 3,434 status history rows, 177 events). One transaction does it, and the runner's foreign-key check proves no reference broke.
2. **Four entities get qids: `task`, `worktree`, `pane`, `agent`.** They are declared once in `common/qid`, in one list.
   - **Sessions get no qid of their own.** The design's `session` row is keyed by its task's id, and the design's qid list has no session. So `session.id` stays equal to `session.key`, and both now hold the task's qid. `@ws_session` holds the task's qid too. This drops migration 12's note that "sessions get ids of their own later".
   - **`setup_run.id`, `status_history.id` and `event.id` stay integers for now.** The design does list `qid::event` and runs (`qid::run`, `wisp runs show <display id>`). The integer ids stay until the event envelope and workflow runs are rebuilt in stage 6: `event.id` becomes `qid::event:<uuidv7>` when `event` takes the design's envelope shape, and `setup_run` gets its qid and display id with stage 6's runs, so each table is rebuilt once.
3. **How an old id becomes a UUIDv7.** It builds a deterministic UUIDv7 from the row's time and its old id, laid out so that the display id can be read back out of the qid.
   - Bytes 0–5 hold the row's time in Unix milliseconds, truncated: `task.created_at`, `worktree.created_at`, `pane.created_at`, `agent.started_at`.
   - The old id is 8 lowercase base32 characters, which decode to 5 bytes. Bytes 6–15 hold those 5 bytes twice.
   - Then the version (7) is written over the high nibble of byte 6, and the variant (`10`) over the top 2 bits of byte 8. Bytes 11–15 stay whole.
   - **A display id is the base32 of a qid's last 5 bytes, for every qid.** For a migrated row that gives back the old id. For a new row it gives 40 random bits, as `NewDisplayID` does today. wisp keeps its 8 base32 characters.
   - Two old ids in one table never map to the same qid, whatever their times. Pane `x` and agent `x` (migration 10 gave agents their pane's id) differ by entity and by time.
4. **An id whose row is gone maps the same way everywhere.** Examples are a removed task's id in `event.task_id`, or a deleted pane's id in `status_history.pane_id`. Its time is the earliest time of any row that names it, or the migration's own time when no such row has one. The real database has 7 such task ids, 60 pane ids and 8 agent ids.
5. **Migration 16 is SQL, with two Go functions registered with the SQLite driver:** `wisp_legacy_qid(entity, id, at)` and `wisp_display_id(qid)`. A temp table maps each old id to its qid, and every rewrite reads it.
   - The four entity tables are rebuilt SQLite's way. They get `display_id TEXT NOT NULL UNIQUE` and CHECKs on the id's prefix and the display id's length, so a write path that still makes 8-character ids fails at once.
   - Every other column is updated in place.
   - The functions' output must never change once 16 ships. Golden tests pin it.
   - It is one migration, not "copy, then drop" as in steps 2 and 3, because ids change value. No build could read both forms of one row.
6. **`wisp_legacy_qid` passes a qid of the right entity through unchanged.** A rolled-back build may write qid-shaped ids that came from tmux tags, and running 16 again must not fail on them. Anything that is neither a display id nor a qid of that entity fails the migration, and nothing changes. All ids in the real database are display ids.
7. **tmux tags.** New panes and sessions get qid tags. A tag set before migration 16 holds a display id. wisp reads it through `display_id` and never rewrites it, and it goes away when tmux next restarts. This needs no tmux writes at upgrade, and a rollback finds the tags set before 16 still valid. Tags set after 16 hold qids the previous build can't match, so a rollback restarts tmux. `tmux.SessionWithID` also matches a session tagged before 16 with the id's display id.
8. **People see display ids; machines see qids.** `wisp explain` accepts a pane's display id or qid and prints the display id, so its output doesn't change. Logs, events, internal command arguments (`_notify`, `_migrate`) and the database carry qids.
9. **Scripts:** `WISP_TASK_QID` is new. `WISP_TASK_DISPLAY_ID` now comes from the qid's display id. For every existing task that is the same value as today, so database names (`appdb_<display id>`) don't change.
10. **Wire:**
    - `HookEnvelope.ID` stays a bare UUIDv7 (format 1). It names the spool file and is the idempotency key. When the event log takes the envelope shape, an event made from a hook gets `qid::event:<that uuid>`. This answers 7a's note that the prefix "comes with the split's qid step".
    - Agent tokens carry the agent's qid. `qid::agent:<uuid>` is 47 characters, within `ParseAgentToken`'s 64, and has no `.` or space.
11. **Typed ids are generic and string-based:** `type Of[E Entity] string`, with `type ID = qid.Of[qid.Task]` in `domain-task/task`.
    - An untyped constant still assigns, so test literals compile. `database/sql` scans into a typed id and accepts one as an argument without methods.
    - The compiler refuses an `agent.ID` where a `task.ID` is wanted.
    - A lower folder or domain that stores a higher one's id uses either `qid.Of[qid.Task]` (inside domain-task, for example `members`, which can't import `task`) or a plain `qid.Qid` (another domain, as "Ids" says).
    - `common/actor.Actor.Pane` stays a `string`, because `common/*` imports nothing.
    - Typed ids land per domain in 5b and 5c, with each codec, because the codec is where rows become domain types. 5a keeps `string` fields.
12. **sqlc:**
    - Version 1.31.1, pinned in `mise.toml`. Not `go tool`: sqlc's module pulls cgo `libpg_query` and dozens of modules into `go.mod`.
    - Config: `sqlc.yaml` at the root, one `sql` entry per folder, engine `sqlite`, with `emit_empty_slices: true` and `omit_unused_structs: true`. The second option stops every package getting a model for every table.
    - Schema: sqlc can't read Go migration strings, so `lib/gateway/sqlite/schema.sql` is dumped from a fresh database. A Go test fails when the dump is stale.
    - Generated code goes in `<folder>/internal/db`, not the design's `db/`. Go then refuses an import from outside the folder, which deplint can't check (deplint sees `worktree/db` as folder `worktree`).
    - CI's new `sqlc` job runs `sqlc diff`, which exits 1 when generated code differs. All of this was tried on 2026-12-10, against a dump of the real schema: sqlc 1.31.1 parsed it (quoted names, partial index, CHECKs), `sqlc.slice` worked, and `sqlc diff` exited 1 after a hand edit.
13. **`sqlite.Execer` and `sqlite.Tx` gain sqlc's `DBTX` methods** (`ExecContext`, `PrepareContext`, `QueryContext`, `QueryRowContext`), so a transaction a command passes reaches the generated code. Public signatures take no context until stage 7. The wrappers pass `context.Background()`.
14. **Not moved to sqlc:** the runner, backups and log moves in `lib/gateway/sqlite` (not domain tables), and `pick/data.go`'s session read, which the composer replaces in stage 5. `pick` may not import `domain-session`.

## Global Constraints

- **No user-visible change except the new `WISP_TASK_QID`.** `wisp list`, `info`, `explain` and the picker print the same output on the same data. Every error message stays word for word.
- **Table names are singular.** The temp table is `legacy_id`.
- **Migrations are appended** to `migrations` in `lib/gateway/sqlite/schema.go`.
  - Never edit or renumber migrations 1–15. There are no down-migrations.
  - Rollback means installing the previous build and restoring `backups/wisp-before-16.db`, which holds the database at 15.
  - Leave the runner as it is. It turns foreign keys off for a migration, fails on any reference the migration broke (`apply`, `checkForeignKeys`), and backs up first (`backupBefore`).
  - The SQL functions `wisp_legacy_qid` and `wisp_display_id` belong to migration 16. Their output never changes.
- **Each table is written only by its owner,** as in step 3. Reads across owners stay until the composer (stage 5), each with a comment saying so.
- **Converting strings to ids:**
  - Use `task.ID(s)` only for a value that came from wisp's own rows or from another typed id.
  - Use `task.ParseID(s)` for anything from outside: arguments, environment, tmux tags, JSON.
  - Never hand-edit `internal/db`.
- **These pass at every commit:**
  - `go run ./tools/deplint lint`, and `go run ./tools/deplint diagram`, leaving no change to tracked files beyond the READMEs a task regenerates;
  - `go test ./... -count=1`;
  - `golangci-lint` 2.15.0;
  - from Task 53 on, `mise exec -- sqlc diff`.
- **The real database:**
  - Never touch `~/.local/state/wisp` except with `sqlite3 -readonly`.
  - Real-data checks run on a copy made with `sqlite3 -readonly ~/.local/state/wisp/wisp.db ".backup <scratch>/real.db"`, in `/private/tmp/claude-501/s/345525796130/scratchpad`. The copy is opened read-write only there.
  - Only `wisp list`, `wisp info` and `wisp explain` run against a copy. Its paths are the owner's real folders.
- **Processes and tmux:** never signal a process you didn't start, and never run tmux against the default server. Sandboxes set `HOME`, `XDG_STATE_HOME` and `WISP_TMUX_SOCKET` inside the scratchpad, and `WISP_NOTIFIER=off`.

## Migration 16: what it changes

```sql
-- the four entity tables, each built as <name>_new, copied with rowids, then renamed
CREATE TABLE task (
  id TEXT PRIMARY KEY CHECK (id GLOB 'qid::task:*'),
  display_id TEXT NOT NULL UNIQUE CHECK (length(display_id) = 8),
  name TEXT NOT NULL UNIQUE, folder TEXT NOT NULL, about TEXT,
  migrate_rebuild INTEGER NOT NULL DEFAULT 0, migrate_finish INTEGER NOT NULL DEFAULT 0,
  migrate_name TEXT, created_at TEXT NOT NULL);
CREATE TABLE worktree (
  id TEXT PRIMARY KEY CHECK (id GLOB 'qid::worktree:*'),
  display_id TEXT NOT NULL UNIQUE CHECK (length(display_id) = 8),
  repo TEXT NOT NULL, repo_name TEXT NOT NULL, name TEXT NOT NULL, path TEXT NOT NULL,
  archived INTEGER NOT NULL DEFAULT 0, adopted INTEGER NOT NULL DEFAULT 0,
  missing INTEGER NOT NULL DEFAULT 0, created_at TEXT NOT NULL, last_activity_at TEXT,
  UNIQUE (repo, name));
CREATE TABLE pane (
  id TEXT PRIMARY KEY CHECK (id GLOB 'qid::pane:*'),           -- tmux option @ws_pane
  display_id TEXT NOT NULL UNIQUE CHECK (length(display_id) = 8),
  session_id TEXT NOT NULL REFERENCES session(id) ON DELETE CASCADE,
  tmux_pane TEXT, window TEXT, created_at TEXT NOT NULL);
CREATE TABLE agent (
  id TEXT PRIMARY KEY CHECK (id GLOB 'qid::agent:*'),
  display_id TEXT NOT NULL UNIQUE CHECK (length(display_id) = 8),
  task_id TEXT NOT NULL REFERENCES task(id) ON DELETE CASCADE,
  pane_id TEXT REFERENCES pane(id) ON DELETE SET NULL, harness TEXT NOT NULL,
  owner_pid INTEGER, owner_started TEXT, resume_command TEXT, resume_cwd TEXT,
  restore_state TEXT, started_at TEXT NOT NULL, ended_at TEXT);
-- recreated: worktree_name, pane_session, agent_open_pane (UNIQUE, WHERE ended_at IS NULL), agent_pane
```

**Every column that holds an id, and what 16 does to it:**

| Column | Names a | Reference | Migration 16 |
|---|---|---|---|
| `task.id`, `worktree.id`, `pane.id`, `agent.id` | itself | primary key | rebuilt: the qid; the old id goes to `display_id` |
| `agent.task_id` / `agent.pane_id` | task / pane | CASCADE / SET NULL | mapped in agent's rebuild |
| `pane.session_id` | session (its task's qid) | CASCADE | mapped in pane's rebuild |
| `task_member.task_id`, `task_member.worktree_id` | task, worktree | NO ACTION | updated |
| `conversation.agent_id`, `status.agent_id` | agent | CASCADE | updated |
| `setup_run.worktree_id` | worktree | CASCADE | updated |
| `setup_run.pane_id` | pane | none | updated |
| `session.id`, `session.key` | task | primary key; UNIQUE | both updated to the task's qid |
| `snapshot.session_id` | task | CASCADE | updated |
| `snapshot.layout` at `$.windows[*].panes[*].id` | pane | JSON | rewritten; order and other fields kept |
| `port_block.task_id` | task | primary key | updated |
| `status_history.agent_id`, `status_history.pane_id` | agent, pane | none | updated |
| `event.task_id`, `event.actor_pane` | task, pane | none | updated |

Left alone: the integer ids (`setup_run.id`, `status.setup_run_id`, `status_history.id`, `status_history.setup_run_id`, `event.id`); `conversation.session_id`, which is the harness's id; names (`status_history.task`, `event.task`, `event.actor_task`); and the `migrations` tripwire table.

**The order inside 16:**
1. `CREATE TEMP TABLE legacy_id (entity, old, at, qid, display_id, PRIMARY KEY (entity, old))`.
2. Insert the live rows with their own times.
3. `INSERT OR IGNORE` every other id found in the table above, per entity, with `COALESCE(MIN(at), <now as Stamp writes it>)`. The times come from `event.at`, `status_history.at`, `setup_run.started_at` and `snapshot.taken_at`, and are NULL for `session.key` and `port_block.task_id`. `INSERT OR IGNORE` keeps step 2's times for live rows.
4. `UPDATE legacy_id SET qid = wisp_legacy_qid(entity, old, at)`, then `display_id = wisp_display_id(qid)`.
5. Rebuild the four tables.
6. Update the rest.
7. `DROP TABLE legacy_id`.

The snapshot rewrite, tried with SQLite 3.51 on 2026-12-10:

```sql
UPDATE snapshot SET layout = json_set(layout, '$.windows', (
  SELECT json_group_array(CASE WHEN json_type(w.value, '$.panes') = 'array'
    THEN json_set(w.value, '$.panes', (
      SELECT json_group_array(json_set(p.value, '$.id',
        (SELECT qid FROM legacy_id WHERE entity = 'pane' AND old = p.value ->> 'id')) ORDER BY p.key)
      FROM json_each(w.value, '$.panes') p))
    ELSE json(w.value) END ORDER BY w.key)
  FROM json_each(layout, '$.windows') w))
WHERE json_type(layout, '$.windows') = 'array';
```

**The owner's database, read on 2026-12-10 at migration 13:**
- every id in the four tables and every stored id is 8 base32 characters;
- every `created_at`, `started_at` and `at` has 9 fractional digits and ends in `Z`;
- snapshots name 22 panes, all with rows;
- 7 task ids, 60 pane ids and 8 agent ids are named only by `event` or `status_history`;
- `foreign_key_check` is empty.

## Review Focus

1. **Sessions running since before the upgrade.** Their `@ws_session` and `@ws_pane` hold display ids. Each of these resolves them to qids before using them: a hook in such a pane, a focus, the 5-second check, and snapshot capture. No session is marked stopped, no status change is lost, and the tags in tmux stay as they were. (Task 49)
2. **An id whose row is gone, named in several tables.** A deleted pane in both `status_history` and `event.actor_pane` gets one qid, dated by its earliest row. (Task 48)
3. **Restore after a reboot from a snapshot taken before 16.** The restored panes are tagged with qids, and each agent's `pane_id` matches its pane, so agents resume where they were. (Tasks 48 and 49)
4. **Rollback, then upgrading again.** The previous build refuses the migrated database and names `16_qids`. Its `wisp db restore` puts back `wisp-before-16.db`. A pane created after the upgrade keeps its qid tag, so the previous build may record a qid-shaped pane id. A later 16 passes such ids through instead of failing. (Tasks 48 and 51)
5. **NULLs through the sqlc codecs.** A NULL `last_activity_at`, `about`, `pane_id`, `ended_at` or `finished_at` reads as the zero value it reads as today, and writes back as NULL. (Tasks 53–59)

---

## Stage 5a: qids (PR `arch/3e2-4a-qids`)

### Task 46: `qid.Qid`, typed ids and the legacy UUIDv7

**Files:**
- Modify: `lib/common/qid/qid.go`, `lib/common/qid/doc.go`
- Create: `lib/common/qid/entity.go` (the four entities and `Of`), `lib/common/qid/legacy.go`, `lib/common/qid/qidtest/qidtest.go`
- Test: `lib/common/qid/qid_test.go`, `legacy_test.go`, `qidtest/qidtest_test.go`

**Interfaces:**
- Produces:
  ```go
  type Qid string // qid::<entity>:<uuidv7>: empty reserved part, entity [a-z][a-z0-9_]*, the UUID lowercase with hyphens
  func Parse(s string) (Qid, error)   // error: not a qid: "<s>"
  func (q Qid) Entity() string
  func (q Qid) UUID() uuid.UUID
  func (q Qid) Time() time.Time       // the UUID's milliseconds, UTC
  func (q Qid) DisplayID() string     // base32 of the UUID's last 5 bytes, lowercase; "" when q isn't a qid
  // FromLegacy maps an old 8-character id to its qid (Decision 3). A qid of entity comes back
  // unchanged. Error: not a display id or <entity> qid: "<id>"
  func FromLegacy(entity, id string, at time.Time) (Qid, error)
  func NewDisplayID() string          // unchanged; now only names setup logs

  type Entity interface{ Name() string }
  type Task struct{}; type Worktree struct{}; type Pane struct{}; type Agent struct{} // task, worktree, pane, agent
  type Of[E Entity] string
  func NewOf[E Entity](now time.Time) Of[E]           // UUIDv7 of now's millisecond, 74 random bits
  func ParseOf[E Entity](s string) (Of[E], error)     // error: not a <entity> id: "<s>"
  func (id Of[E]) Qid() Qid
  func (id Of[E]) DisplayID() string

  // qidtest
  func ID[E qid.Entity](n uint64) qid.Of[E] // qid::<entity>:00000000-0000-7000-8000-<n as 12 hex digits>
  ```

- [ ] **Step 1:** Write these failing tests.
  - `TestParseAcceptsOneSpelling`.
    - It accepts `qid::task:01a25518-857b-77ed-8d33-7757ed0d3377`.
    - It rejects each of these with `not a qid: "<s>"`:
      - the same with the UUID in upper case;
      - `qid:x:task:…` (a reserved part);
      - `qid::Task:…`;
      - `qid::setup-run:…`;
      - a v4 UUID (`…-4…`);
      - the UUID without hyphens;
      - `urn:uuid:…`;
      - a trailing space;
      - `""`.
  - `TestNewOfIsAUUIDv7OfThatTime`. Set `at = 2026-12-08T10:00:00.123456789Z`.
    - `NewOf[Task](at)` parses with `ParseOf[Task]`.
    - Its `Qid().Time()` is `2026-12-08T10:00:00.123Z`, its UUID version is 7, and its `Entity()` is `task`.
    - Two calls at `at` differ.
    - `DisplayID()` has 8 characters.
  - `TestFromLegacyIsFixed`. These are golden vectors; never change them. With `at = 2026-12-08T10:00:00.123456789Z`:
    - `FromLegacy("task", "k7wq2m3x", at)` = `qid::task:01a25518-857b-77ed-8d33-7757ed0d3377`;
    - `"aaaaaaaa"` → `…-857b-7000-8000-000000000000`;
    - `"77777777"` → `…-857b-7fff-bfff-ffffffffffff`.

    And:
    - `2026-12-08T10:00:00.123999999Z` gives the same as `at` (truncated, not rounded);
    - `"77777777"` at `2026-12-08T11:00:00Z` → `qid::agent:01a2554f-7380-7fff-bfff-ffffffffffff` for entity `agent`;
    - `"bbbbbbbb"` at `2026-12-08T09:00:00Z` → `qid::pane:01a254e1-9680-7842-9084-210842108421`.

    It refuses:
    - `"K7WQ2M3X"`, `"k7wq2m3"`, `"k7wq2m31"` and `""`;
    - a pane qid for entity `task`.

    A task qid for entity `task` comes back unchanged.
  - `TestDisplayIDIsTheLastFiveBytes`:
    - `Qid("qid::pane:0193a1b2-c3d4-7e5f-8a6b-7c8d9e0f1a2b").DisplayID()` = `rwpa6grl`;
    - each `FromLegacy` result above gives back its old id;
    - `Qid("junk").DisplayID()` = `""`.
  - `TestParseOfKeepsEntitiesApart`: `ParseOf[Task]` of `qid::agent:01a2554f-7380-7fff-bfff-ffffffffffff` fails with `not a task id: "qid::agent:01a2554f-7380-7fff-bfff-ffffffffffff"`.
  - `TestQidtestID`: `qidtest.ID[qid.Pane](1)` = `qid::pane:00000000-0000-7000-8000-000000000001`; it parses; its display id is `aaaaaaab`.
- [ ] **Step 2:** Run `go test ./lib/common/qid/... -count=1`. Expected: FAIL (undefined).
- [ ] **Step 3:** Implement.
  - Build the UUIDv7 by hand: `uuid.NewV7` reads the clock itself, and these functions take `now`.
  - `doc.go` says what a qid is, what a display id is, and that `FromLegacy`'s output is fixed by migration 16.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `qid: the Qid type, typed ids, and the legacy UUIDv7`.

### Task 47: Test fixtures use qid-shaped ids

Migration 16's CHECKs refuse ids like `"p1"`. This task changes the fixtures first, while the schema is still at 15 and accepts any text, so Task 48's diff holds only the migration and the code.

**Files:**
- Modify: the test files that `grep -rlE '"(p|t|a|w|pane|task|agent)[0-9]+"' --include='*_test.go' lib command pick taskhook` lists (22 on `b818fcf`). Also the `session.Create(st.DB, qid.NewDisplayID(), …)` and `taskID, id := qid.NewDisplayID(), …` fixtures in `snapshot/store_test.go` and `runs/runs_test.go`.
- Not here: `lib/gateway/sqlite`'s tests that build old schemas (Task 48 pins them).

**Interfaces:**
- Consumes: `qidtest.ID`.

- [ ] **Step 1:** Replace each fake id that names a pane, task, worktree or agent with `string(qidtest.ID[qid.Pane](n))`, or the matching entity, keeping one `n` per fake id within a test. A session's id and key take the task's. Leave names (task names like `"t1"` passed as names) and every assertion as they are.
- [ ] **Step 2:** Run the full suite, deplint and lint. Expected: PASS at migration 15, with no assertion changed (`git diff` shows only id literals and imports).
- [ ] **Step 3:** Commit: `test: fixtures use qid-shaped ids`.

### Task 48: Migration 16 gives every row a qid and a display id

**Files:**
- Create: `lib/gateway/sqlite/legacy.go`. Its `init` registers both functions with `sqlite.MustRegisterDeterministicScalarFunction`.
- Modify: `lib/gateway/sqlite/schema.go` (append migration 16, `qids`), `real_test.go`
- Modify the writes:
  - `lib/domain-task/task/task.go`: `Create` and `CreateInTask` use `NewOf[qid.Task](createdAt)` and write `display_id`;
  - `lib/domain-worktree/worktree/mutate.go`: `Insert`, `NewOf[qid.Worktree](w.CreatedAt)`;
  - `lib/domain-agent/agent/records.go:142`: `NewOf[qid.Agent](now)`;
  - `lib/domain-session/pane/pane.go`: both inserts write `qid.Qid(id).DisplayID()`;
  - `command/status.go:135`: `registerPane` claims `string(qid.NewOf[qid.Pane](time.Now()))`.
- Modify fixtures: the 24 raw `INSERT INTO (task|worktree|pane|agent)` statements in tests outside `lib/gateway/sqlite` add `display_id`.
  - In `lib/gateway/sqlite`, tests that build an old schema and migrate all the way pin `migrations[:15]` unless they test 16. Their ids, like `'a'` and `'w1'`, are ones 16 refuses.
- Test: `lib/gateway/sqlite/store_test.go`, `legacy_test.go`, `backup_test.go`, and the writers' tests.

**Interfaces:**
- Produces:
  - `wisp_legacy_qid(entity TEXT, id TEXT, at TEXT) TEXT`. `at` is parsed as RFC 3339 with nanoseconds. It calls `qid.FromLegacy`, and its error fails the statement.
  - `wisp_display_id(qid TEXT) TEXT`.
  - The tables in "Migration 16".
- Changes: `pane.Register` refuses an id that isn't a pane qid: `pane id "<id>" is not a qid`.

- [ ] **Step 1:** Write these failing tests.
  - `TestLegacyFunctionsAreFixed`:
    - `SELECT wisp_legacy_qid('task', 'k7wq2m3x', '2026-12-08T10:00:00.123456789Z')` = `qid::task:01a25518-857b-77ed-8d33-7757ed0d3377`;
    - `wisp_display_id` of that = `k7wq2m3x`;
    - `wisp_legacy_qid('task', 't1', …)` fails with an error containing `"t1"`.
  - `TestMigration16GivesEachRowItsQid`.
    - Setup: `openAt(t, p, 15)`. All times are `2026-12-08T10:00:00.123456789Z` unless given. Insert:
      - task `k7wq2m3x` with worktree `aaaaaaaa` and its member row;
      - its session (`id = key = 'k7wq2m3x'`), a snapshot naming pane `77777777`, and a port block;
      - pane `77777777`;
      - agent `77777777`, started `2026-12-08T11:00:00Z`, in that pane and task, with a conversation and a status;
      - a setup run for the worktree in that pane;
      - a status history row for the agent and pane;
      - an event with `task_id` and `actor_pane`.
    - Migrate.
    - Assert ids:
      - `task.id` = `qid::task:01a25518-857b-77ed-8d33-7757ed0d3377`, with display id `k7wq2m3x`;
      - `worktree.id` = `qid::worktree:01a25518-857b-7000-8000-000000000000`;
      - `pane.id` = `qid::pane:01a25518-857b-7fff-bfff-ffffffffffff`;
      - `agent.id` = `qid::agent:01a2554f-7380-7fff-bfff-ffffffffffff`.
    - Assert that every column in the table above equals its parent's new id: the snapshot's JSON pane id, `session.id` and `session.key` included.
    - Assert that rowids and row counts are unchanged, and `foreign_key_check` is empty.
  - `TestMigration16MapsAGoneIDTheSameWayEverywhere`.
    - Setup at 15:
      - pane id `bbbbbbbb`, with no row, named by a `status_history` row at `2026-12-08T09:00:00Z` and an `event.actor_pane` at `09:30:00Z`;
      - removed task `cccccccc` in `event.task_id` at `09:00:00Z`.
    - Assert after 16:
      - both pane columns hold `qid::pane:01a254e1-9680-7842-9084-210842108421`;
      - the event's `task_id` is `qid::task:01a254e1-9680-7084-a108-421084210842`.
  - `TestMigration16KeepsQidsItFinds`: at 15, a pane row whose id is already `qid::pane:0193a1b2-c3d4-7e5f-8a6b-7c8d9e0f1a2b` keeps it and gets display id `rwpa6grl`.
  - `TestMigration16RefusesAnIDItCantMap`: at 15, task id `t1`. `Open` fails with an error containing `16_qids` and `"t1"`, and `SELECT MAX(id) FROM migration` is still 15.
  - `TestMigration16Schema`:
    - `PRAGMA table_info` lists exactly the columns in "Migration 16" for each table;
    - inserting task id `abcd1234`, an empty `display_id`, or a second row with the same `display_id` each fails;
    - the four indexes exist, and no `*_new` table does;
    - `pragma_foreign_key_list` matches the "Reference" column of the table above.
  - `TestOpeningAt15BacksUpBefore16`: `backups/wisp-before-16.db`'s newest migration is 15.
  - In the writers' tests:
    - `TestCreateGivesATaskQidAndDisplayID`: the id parses with `ParseOf[qid.Task]`, `display_id` equals its `DisplayID()`, and its time is `createdAt`'s millisecond. Do the same for worktree (replacing "the id has 8 characters" in `TestInsertGivesAnIDAndRefusesATakenName`) and for agent (`TestStartGivesAnAgentQid`).
    - `TestRegisterRefusesAnIDThatIsntAQid` (pane): `pane.Register` of `abcd1234` fails with `pane id "abcd1234" is not a qid`.
    - `TestRegisterPaneTagsANewPaneWithAPaneQid` (command, sandbox tmux): the new pane's `@ws_pane` parses with `ParseOf[qid.Pane]`.
- [ ] **Step 2:** Run `go test ./lib/gateway/sqlite ./lib/domain-task/... ./lib/domain-worktree/... ./lib/domain-agent/... ./lib/domain-session/... ./command -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement migration 16 in the order given in "Migration 16".
  - Its comment names every reference in the table, says why no table is renamed out of the way first (as 13 and 15 say), and says why the two functions must never change.
  - Then change the writes and the fixtures.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS. Then run `grep -rn 'NewDisplayID' --include='*.go' lib command pick | grep -v _test`. Expected: only `qid.go` and `runs.go` (the log name).
- [ ] **Step 5:** Rewrite `TestRealDatabaseMigrates`. `WISP_TEST_DB` names a `.backup` copy from before 16. It reads the copy read-only first: each table's count, and each entity row's old id. After migrating, it asserts:
  - every count is unchanged;
  - every id in the four tables parses as its entity's qid, and its `display_id` is the old id;
  - `SELECT COUNT(*) … WHERE length(<col>) = 8` is 0 for every column in the table above, and for every pane id in `snapshot.layout`;
  - `foreign_key_check` is empty.

  Run it on a fresh copy of the owner's database. Put the commands, the counts and the output in the report.
- [ ] **Step 6:** Commit: `sqlite: migration 16 gives every row a qid and keeps its old id as display_id`.

### Task 49: Tags from before 16 still find their rows; explain shows display ids

**Files:**
- Create: `command/tags.go`
- Modify:
  - `command/status.go`: `registerPane`, `markSeen`, `check`, and explain (`:645`, `:671`);
  - `command/restore.go`: `captureSnapshots`;
  - `lib/gateway/tmux/tmux.go`: `SessionWithID`;
  - `lib/domain-task/task/lookup.go`, `lib/domain-session/pane/pane.go`: `ByDisplayID`;
  - `command/resume.go:80`: don't rewrite a tag that is the task's display id.
- Test: `command/tags_test.go`, `command/status_test.go`, `command/restore_test.go`, `lib/gateway/tmux/tmux_test.go`, `lib/wire/token_test.go`

**Interfaces:**
- Produces:
  ```go
  // command/tags.go. resolveTags gives p's tags as qids. A tag set before migration 16 holds a
  // display id: it is looked up, and tmux is left as it is. A pane tag that names no row is
  // replaced in tmux by a new pane qid (wisp never recorded that pane, so a rollback loses
  // nothing); a session tag that names no task becomes "".
  // A qid tag costs no query.
  func resolveTags(st *sqlite.Store, p tmux.Pane) (tmux.Pane, error)
  func ByDisplayID(q sqlite.Tx, displayID string) (id string, err error) // in task and in pane; "" when none
  func SessionWithID(id string) string // also matches a session tagged with qid.Qid(id).DisplayID()
  ```
- Changes:
  - `registerPane` and `markSeen` call `resolveTags` on their pane.
  - `check` calls it on each pane it lists, before anything else.
  - `captureSnapshots` resolves each line's `@ws_session` and `@ws_pane` the same way before keying `snaps` and `live`.
  - Explain resolves a display id with `pane.ByDisplayID` before `status.Get`, and prints `qid.Qid(p.ID).DisplayID()`.

- [ ] **Step 1:** Write these failing tests. They use a sandbox tmux and a store at 16 holding:
  - task T (display id `k7wq2m3x`), its session and pane P (display id `77777777`);
  - an agent in P;
  - a tmux session and pane tagged `@ws_session=k7wq2m3x` and `@ws_pane=77777777`.

  The tests:
  - `TestResolveTagsReadsTagsFromBefore16`: it gives T and P; afterwards `tmux show-options` still shows `k7wq2m3x` and `77777777`.
  - `TestHookInAPaneTaggedBefore16RecordsItsStatus`: `wisp _status set working` in that pane gives P's agent the status `working`, and the agent's `task_id` is T.
  - `TestFocusInAPaneTaggedBefore16MarksItSeen`.
  - `TestCaptureSnapshotsKeepsSessionsTaggedBefore16Running`: after `captureSnapshots`, `session.stopped` = 0, and the snapshot is saved under T with pane id P.
  - `TestRestoreFromASnapshotTakenBefore16` (from Review Focus 3).
    - Setup: a store migrated from 15 with a snapshot and a resumable agent in pane `77777777`.
    - Assert after restore in a fresh sandbox server: the pane's `@ws_pane` is P, and the agent was resumed into it (its `pane_id` is P and its restore state is `tried`).
  - `TestSessionWithIDFindsATagFromBefore16` (tmux): a session tagged `aaaaaaab` is found by `SessionWithID("qid::task:00000000-0000-7000-8000-000000000001")`.
  - `TestExplainShowsTheDisplayID`: `wisp explain 77777777` and `wisp explain <P>` each print a line starting `pane 77777777 (`.
  - `TestAgentTokenTakesAnAgentQid` (wire): `ParseAgentToken("wa1.qid::agent:01a2554f-7380-7fff-bfff-ffffffffffff.AAAAAAAAAAAAAAAAAAAAAA")` is ok and gives that agent id.
- [ ] **Step 2:** Run `go test ./command ./lib/gateway/tmux ./lib/wire -run 'Tag|Before16|DisplayID|AgentQid' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement. Update `wire.HookEnvelope`'s comment on `ID` with Decision 10.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `command: tags set before migration 16 resolve through display ids`.

### Task 50: `WISP_TASK_QID` for scripts

**Files:**
- Modify: `lib/gateway/scripts/scripts.go` (`Env.TaskQID`; `worktreeVars` gains `WISP_TASK_QID`), `command/setup.go` (`setupEnv`), `README.md` (the list under "Each setup and teardown command gets")
- Test: `lib/gateway/scripts/scripts_test.go`, `command/setup_test.go`, `command/remove_e2e_test.go`

**Interfaces:**
- Changes: `setupEnv` sets `TaskQID: w.TaskID` and `TaskDisplayID: qid.Qid(w.TaskID).DisplayID()`.

- [ ] **Step 1:** Write these failing tests.
  - `TestVarsCarryTheTaskQid`: `Env{Name: "n", TaskQID: "qid::task:01a25518-857b-77ed-8d33-7757ed0d3377", TaskDisplayID: "k7wq2m3x"}.Vars()` holds `WISP_TASK_QID=qid::task:01a25518-857b-77ed-8d33-7757ed0d3377` and `WISP_TASK_DISPLAY_ID=k7wq2m3x`. With no `TaskQID`, it has no `WISP_TASK_QID`.
  - `TestAScriptSeesItsOwnTaskQid`: with `WISP_TASK_QID=other` in wisp's environment, the script prints the task's qid.
  - Extend the setup test (`command/setup_test.go:135`). The script echoes both variables. The qid parses as a task qid and equals the task row's id, and the display id equals the row's `display_id`.
  - Extend the remove e2e test (`:219`): teardown sees the task's `WISP_TASK_QID`.
- [ ] **Step 2:** Run `go test ./lib/gateway/scripts ./command -run 'TaskQid|Setup|Teardown|TornDown' -count=1`. Expected: FAIL.
- [ ] **Step 3:** Implement. README: "`WISP_TASK_QID`, the task's qid (`qid::task:…`); `WISP_TASK_DISPLAY_ID`, its display id, which a rename doesn't change".
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `scripts: setup and teardown get WISP_TASK_QID`.

### Task 51: Rehearsal on the real database, rollback and docs

**Files:**
- Modify: `README.md`. Install: the rollback example names `wisp-before-16.db`. State: ids are qids, with display ids beside them.
- Modify: `lib/common/qid/doc.go`, the READMEs of `domain-task`, `domain-worktree`, `domain-session` and `domain-agent` (each owns a table with qids), and `domain-session`'s note that a session's id is its task's qid.
- Modify: `docs/design/2026-12-10-wisp-stage-3e-schema-split-plan.md`: mark 5a done, naming this plan. Commit this in the docs repo, on its own.

- [ ] **Step 1: Same output before and after.**
  1. In the scratchpad, take two `.backup` copies of the owner's database, which is at 15.
  2. Build `origin/main` (`git archive origin/main | tar -x -C <scratch>/old`, then `go build`) and build this branch.
  3. In a sandbox, run on each copy: `wisp list --all`, and `wisp info <task>` and `wisp explain <task>` for every task. Use the old build on copy A and the new build on copy B.

  Expected: `diff` is empty. Run nothing else on these copies.
- [ ] **Step 2: Rollback.** On copy B:
  - check that `backups/wisp-before-16.db` exists and that `sqlite3 -readonly` reads 15 as its newest migration;
  - run the old build's `wisp list`. Expected: it refuses, naming `16_qids`;
  - run the old build's `wisp db restore` with no path. Expected: it puts back `wisp-before-16.db`;
  - run its `wisp list --all`. Expected: the same output as copy A.

  Put the commands and output in the report.
- [ ] **Step 3:** Update the READMEs and `doc.go` files. Run `go run ./tools/deplint diagram`. Expected: no tracked change.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `docs: ids are qids, with display ids beside them`. The PR body says:
  - how to roll back: install the previous build, then `wisp db restore ~/.local/state/wisp/backups/wisp-before-16.db`;
  - that anything recorded after migrating is lost;
  - that tags tmux had before the upgrade stay display ids until tmux restarts.

**5a is merged and installed, and the owner's database is at 16, before 5b starts.**

---

## Stage 5b: sqlc on `worktree` (PR `arch/3e2-4b-sqlc`)

### Task 52: `schema.sql` is generated, and the store's interfaces fit sqlc

**Files:**
- Create: `lib/gateway/sqlite/schema.sql`, `lib/gateway/sqlite/schema_file_test.go`
- Modify: `lib/gateway/sqlite/store.go` (`DBTX`; `Execer` and `Tx` embed it), `lib/gateway/sqlite/doc.go`

**Interfaces:**
- Produces:
  ```go
  // DBTX is what sqlc's generated code runs through. *sql.DB and *sql.Tx are both one.
  type DBTX interface {
      ExecContext(context.Context, string, ...any) (sql.Result, error)
      PrepareContext(context.Context, string) (*sql.Stmt, error)
      QueryContext(context.Context, string, ...any) (*sql.Rows, error)
      QueryRowContext(context.Context, string, ...any) *sql.Row
  }
  ```
  Add `var _ Tx = (*sql.DB)(nil)` and `(*sql.Tx)(nil)` in `store.go`.
- `schema.sql`:
  - starts with `-- Generated from the migrations in schema.go by: go test ./lib/gateway/sqlite -run TestSchemaFileIsCurrent -update. Do not edit.`;
  - then holds every `sql` from `sqlite_master` on a fresh database, except `migration` and `migrations`;
  - tables come first, then indexes, each sorted by name and ended by `;` and a blank line.

- [ ] **Step 1:** Write the failing test `TestSchemaFileIsCurrent`. It opens a fresh store, builds the dump, and compares it with `schema.sql`. With `-update` it writes the file. Otherwise a difference fails with `schema.sql is stale: run go test ./lib/gateway/sqlite -run TestSchemaFileIsCurrent -update`.
- [ ] **Step 2:** Run it. Expected: FAIL (no file). Run it with `-update`, then without. Expected: PASS.
- [ ] **Step 3:** Add `DBTX` and widen the interfaces. If any type other than `*sql.DB` and `*sql.Tx` implements them, the compiler names it; give it the methods.
- [ ] **Step 4:** Run the full suite, deplint and lint. Expected: PASS.
- [ ] **Step 5:** Commit: `sqlite: schema.sql is generated from the migrations`.

### Task 53: sqlc on `worktree`, with the CI check

**Files:**
- Create:
  - `mise.toml` (`[tools] sqlc = "1.31.1"`);
  - `sqlc.yaml`;
  - `lib/domain-worktree/worktree/queries.sql`, `codec.go`, `internal/db/` (generated).
- Modify:
  - `lib/domain-worktree/worktree/record.go`, `query.go`, `mutate.go`, `doc.go`;
  - `lib/domain-worktree/README.md` (the folder's files, as "Inside a domain" lists them);
  - callers that pass worktree ids: `lib/domain-task/task`, `lib/domain-task/members`, `lib/domain-setup/runs`, `command/`;
  - `.github/workflows/ci.yml` (job `sqlc`);
  - `renovate.json`: add `mise` to `enabledManagers` and to the "Everything CI runs on" group;
  - `README.md`: building from source needs `mise install`, and `sqlc generate` after editing a `queries.sql`.
- Test: `lib/domain-worktree/worktree/*_test.go`, new `codec_test.go`

**Interfaces:**
- `sqlc.yaml`:
  ```yaml
  version: "2"
  sql:
    - engine: sqlite
      schema: lib/gateway/sqlite/schema.sql
      queries: lib/domain-worktree/worktree/queries.sql
      gen: { go: { package: db, out: lib/domain-worktree/worktree/internal/db, emit_empty_slices: true, omit_unused_structs: true } }
  ```
- The CI job:
  ```yaml
  sqlc:
    # Generated query code must match each queries.sql and schema.sql.
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v7
      - uses: jdx/mise-action@<its current major tag: gh release list -R jdx/mise-action -L 1>
      - name: generated code is current
        run: sqlc diff
  ```
- Produces, in `domain-worktree/worktree`:
  ```go
  type ID = qid.Of[qid.Worktree]
  func NewID(now time.Time) ID
  func ParseID(s string) (ID, error)
  // Worktree.ID is ID. These take IDs: ForIDs(q, ids []ID) map[ID]Worktree,
  // Delete(tx, id ID), SetPlace(tx, id ID, name, path string),
  // SetArchived(tx, ids []ID, archived bool), Touch(tx, ids []ID, at time.Time).
  func fromRow(r db.Worktree) (Worktree, error) // codec.go; times parsed as today
  ```
  - Each query keeps its SQL: the same columns, `WHERE`, `ORDER BY` and refusals. `ForIDs` uses `sqlc.slice(ids)`.
  - Callers that still take strings convert with `string(id)`. Tasks 54–57 remove those conversions.

- [ ] **Step 1:** Write the failing test `TestCodecReadsNullsAsBefore`. A row with `last_activity_at` NULL and `archived = 1` reads with `LastActivity.IsZero()` and `Archived` true. After `Touch`, it reads back the time written.
- [ ] **Step 2:** Run `go test ./lib/domain-worktree/... -count=1`. Expected: FAIL (`fromRow` undefined).
- [ ] **Step 3:** Write `queries.sql`, run `mise exec -- sqlc generate`, write the codec, and move `query.go` and `mutate.go` onto `db.New(q)`.
- [ ] **Step 4:** Run the full suite, deplint, lint and `mise exec -- sqlc diff`. Expected: PASS, and `sqlc diff` exits 0. Then:
  - Run `grep -nE '\.(Exec|Query|QueryRow)\(' lib/domain-worktree/worktree/*.go | grep -v _test`. Expected: none.
  - Add a column to a query in `queries.sql` without regenerating, and run `sqlc diff`. Expected: exit 1. Then undo the change.

  Put both outputs in the report.
- [ ] **Step 5:** Commit: `worktree: queries run through sqlc; CI checks generated code`.

---

## Stage 5c: sqlc on every other table (PR `arch/3e2-4c-sqlc-tables`)

No migration here. 5c can be split into PRs at any task boundary if the diff is too big to review, because each task leaves the suite green.

**Every task in 5c has these steps.** The table after them gives each task's specifics.
- [ ] **Step 1: Write the failing tests.**
  - The table's named test.
  - `TestCodec<Type>RoundTrips` for each table. One row with every column set, and one with every nullable column NULL, read back equal to what was written. A NULL reads as the zero value today's scan gives.
- [ ] **Step 2:** Run the folder's tests. Expected: FAIL.
- [ ] **Step 3:** Write the queries.
  - Add the folder's `sqlc.yaml` entry, as in Task 53, with output in `<folder>/internal/db`.
  - Move each statement the folder runs into `queries.sql`, with the same SQL.
  - Run `mise exec -- sqlc generate`.
- [ ] **Step 4:** Write the codec. Move `query.go` and `mutate.go` (or the folder's existing files) onto `db.New(q)`, then add the typed id.
  - Public signatures change only where an id's type changes.
  - Callers convert as Global Constraints say.
  - Remove the `string(id)` conversions that this task's ids make unnecessary.
- [ ] **Step 5:** Run the full suite, deplint, lint and `mise exec -- sqlc diff`. Expected: PASS. Then run `grep -nE '\.(Exec|Query|QueryRow)\(' <folder>/*.go | grep -v _test`. Expected: none.
- [ ] **Step 6:** Commit: `<folder>: queries run through sqlc`.

| Task | Folders | Tables | Typed ids | Also | Named test |
|---|---|---|---|---|---|
| 54 | `domain-session/session`, `pane`, `snapshot` | `session`, `pane`, `snapshot` | `pane.ID = qid.Of[qid.Pane]`. `session.Session.ID` and `Key` are `qid.Qid` (a task's id, not interpreted). `snapshot.Pane.ID` is `pane.ID`. | `domain-session` rules: `snapshot: [session, pane]`; regenerate the README. `command/actor.go:51`'s join moves to `pane.SessionName(q, id pane.ID) (string, error)`. | `TestSessionNameOfAPane`: gives the tmux name of the pane's session, and `""` for an unknown pane |
| 55 | `domain-setup/ports`, `runs` | `port_block`, `setup_run` | None of its own; `setup_run.id` stays `int64`. `TaskID` is `qid.Qid`, `WorktreeID` is `worktree.ID`, `PaneID` is `pane.ID`. | | `TestLatestRunOfAPane`: the newest run recorded in a setup window, by `started_at` then `id` |
| 56 | `domain-task/task`, `members` | `task`, `task_member` | `task.ID = qid.Of[qid.Task]`. `members` takes `qid.Of[qid.Task]` and `worktree.ID`. `task.Worktree.ID` and `TaskID` become typed. | `lookup.go`'s `port_block` read stays, marked "until the composer (stage 5)". Callers in `command/` and `pick/`. | `TestResolveByDisplayID`: `task.ByDisplayID` finds a task by display id, and gives `""` for none |
| 57 | `domain-agent/agent`, `conversation` | `agent`, `conversation` | `agent.ID = qid.Of[qid.Agent]`. `TaskID` is `qid.Qid`, `PaneID` is `pane.ID`. | `command/rename.go:251`'s transcript query moves to `conversation.TranscriptsOf(q sqlite.Tx, taskID qid.Qid) ([]string, error)`. | `TestTranscriptsOfATask`: distinct paths of every agent in the task, none from another task |
| 58 | `domain-status/status`, `history` | `status`, `status_history` | Uses `agent.ID` and `pane.ID`. `setup_run_id` stays `int64`. | Its reads of `agent` and `pane` stay, marked. | `TestHistoryKeepsRowsOfGoneAgents`: a history row whose agent is deleted still reads, with its pane id |
| 59 | `domain-platform-events/log` | `event` | `Event.TaskID` is `qid.Qid`. `Actor.Pane` stays a `string` (Decision 11). | `log.Execer` and `log.Queryer` become `sqlite.DBTX`. | `TestFindByTaskQid`: events of a task found by its qid, newest first, as `TestFindFiltersAndListsNewestFirst` checks today |

### Task 60: What's left, and docs

**Files:**
- Modify: `pick/data.go:216` (comment: "until the composer (stage 5) replaces Load; pick may not import domain-session"), `lib/gateway/sqlite/doc.go` (its own SQL stays hand-written: runner, backups, log moves)
- Modify: each domain README touched in 5c (the folder lists `queries.sql`, `internal/db`, `codec.go`), `README.md` (developing)
- Modify: `docs/design/2026-12-10-wisp-stage-3e-schema-split-plan.md`: mark task 5 done, naming this plan. Commit this in the docs repo, on its own.

- [ ] **Step 1:** Run this over `lib`, `command`, `pick` and `taskhook`, leaving out `_test.go`, `internal/db` and `lib/gateway/sqlite`:

  `grep -rlnE '\.(Exec|Query|QueryRow)(Context)?\(' --include='*.go'`

  Expected: only `pick/data.go`.
- [ ] **Step 2:** Run `grep -rnE '\b(taskID|paneID|agentID|worktreeID) string\b' --include='*.go' lib command | grep -v _test`. Expected: none, except where a lower domain stores a higher one's id. Each of those uses `qid.Qid`; list any that remain in the report, with why.
- [ ] **Step 3:** Update the docs. Run `go run ./tools/deplint diagram`. Expected: no tracked change beyond Task 54's README.
- [ ] **Step 4:** Run the full suite, deplint, lint and `mise exec -- sqlc diff`. Expected: PASS.
- [ ] **Step 5:** Commit: `docs: every domain table's SQL runs through sqlc`.
