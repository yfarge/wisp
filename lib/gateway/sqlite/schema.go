package sqlite

// migrations is the ordered schema history. Never edit or renumber an
// entry once it has shipped; add a new one. After adding one, run
// go test ./lib/gateway/sqlite -run TestSchemaFileIsCurrent -update to
// rewrite schema.sql, then mise exec -- sqlc generate to rewrite the code
// built on it.
var migrations = []migration{
	{1, "initial", `
-- One per lone workspace or task: everything its tmux session is built from.
CREATE TABLE sessions (
  id          TEXT PRIMARY KEY,           -- also the tmux option @ws_session
  tmux_name   TEXT NOT NULL UNIQUE,       -- backend/ENG-3794, or ENG-3794 for a task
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
CREATE INDEX workspaces_name ON workspaces(name);
CREATE INDEX workspaces_session ON workspaces(session_id);

CREATE TABLE panes (
  id               TEXT PRIMARY KEY,      -- tmux option @ws_pane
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
CREATE INDEX panes_session ON panes(session_id);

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
CREATE INDEX status_events_pane ON status_events(pane_id, at);

CREATE TABLE setup_runs (                   -- last 20 per workspace
  id              INTEGER PRIMARY KEY,
  workspace_id    TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
  started_at      TEXT NOT NULL,
  finished_at     TEXT,
  exit_code       INTEGER,
  log_path        TEXT NOT NULL,
  lockfile_hashes TEXT                      -- JSON, on success
);
CREATE INDEX setup_runs_workspace ON setup_runs(workspace_id, started_at);
`},
	{2, "tasks-and-worktrees", `
-- Everything is a task: the container (was sessions) holds worktrees (was
-- workspaces). RENAME keeps the rows and rewrites the foreign keys.
ALTER TABLE sessions RENAME TO tasks;
ALTER TABLE workspaces RENAME TO worktrees;
ALTER TABLE worktrees RENAME COLUMN session_id TO task_id;
ALTER TABLE panes RENAME COLUMN session_id TO task_id;

DROP INDEX workspaces_name;
DROP INDEX workspaces_session;
DROP INDEX panes_session;
CREATE INDEX worktrees_name ON worktrees(name);
CREATE INDEX worktrees_task ON worktrees(task_id);
CREATE INDEX panes_task ON panes(task_id);
`},
	{3, "events", `
-- What happened to each task and who did it. No foreign keys: remove
-- deletes tasks, worktrees and panes, and the log outlives them.
CREATE TABLE events (
  id         INTEGER PRIMARY KEY,
  at         TEXT NOT NULL,
  kind       TEXT NOT NULL,                 -- task_created, worktree_added, ...
  task       TEXT NOT NULL,                 -- the task's name at the time
  task_id    TEXT,
  repo       TEXT,                          -- backend: for one worktree's events
  actor      TEXT NOT NULL,                 -- user | agent
  actor_task TEXT,                          -- the task whose pane ran it
  actor_pane TEXT,                          -- that pane's @ws_pane
  detail     TEXT                           -- JSON
);
CREATE INDEX events_task ON events(task, at);
CREATE INDEX events_kind ON events(kind, at);

-- Status events name their task, so they outlive it; kept 90 days now.
ALTER TABLE status_events ADD COLUMN task TEXT;
`},
	{4, "task-about", `
-- A task's one-line outcome, set by its agent or the user.
ALTER TABLE tasks ADD COLUMN about TEXT;
`},
	{5, "migrate-progress", `
-- wisp migrate's progress on a task, so a run cut short is finished by the
-- next. migrate_rebuild: migrate stopped its running session, which is
-- built again once the task has moved. migrate_finish: its records moved;
-- its settings and session are still to do. migrate_name: the name it's
-- moving under, chosen before anything moved, so a run cut short finishes
-- under it with or without --name.
ALTER TABLE tasks ADD COLUMN migrate_rebuild INTEGER NOT NULL DEFAULT 0;
ALTER TABLE tasks ADD COLUMN migrate_finish INTEGER NOT NULL DEFAULT 0;
ALTER TABLE tasks ADD COLUMN migrate_name TEXT;
`},
	{6, "setup-runs-worktree", `
-- setup_runs belong to worktrees (the workspaces table became worktrees in
-- migration 2): the column and its index say so too. RENAME keeps the rows.
ALTER TABLE setup_runs RENAME COLUMN workspace_id TO worktree_id;
DROP INDEX setup_runs_workspace;
CREATE INDEX setup_runs_worktree ON setup_runs(worktree_id, started_at);
`},
	{7, "conversation-titles", `
-- Naming a pane's conversation (wisp title). title_pending: the name its
-- agent asked for, which Claude Code's UserPromptSubmit hook sets on the
-- user's next message. title_set: the last name wisp set, so a later
-- /rename of the user's is told apart, and kept.
ALTER TABLE panes ADD COLUMN title_pending TEXT;
ALTER TABLE panes ADD COLUMN title_set TEXT;
`},
	{8, "conversation-title-reminders", `
-- title_goal: the task's goal when wisp last reminded the pane's agent to
-- name its conversation, or the agent named it; NULL until then. A new goal
-- brings a new reminder. title_set no longer keeps a /rename: an agent's
-- name always replaces it.
ALTER TABLE panes ADD COLUMN title_goal TEXT;
`},
	{9, "singular-table-names", `
-- Every table is named for one row. RENAME keeps the rows and rewrites the
-- foreign keys that point at the table. The indexes keep their names.
-- status_events stays: a later migration drops it.
ALTER TABLE tasks RENAME TO task;
ALTER TABLE worktrees RENAME TO worktree;
ALTER TABLE panes RENAME TO pane;
ALTER TABLE events RENAME TO event;
ALTER TABLE setup_runs RENAME TO setup_run;

-- A tripwire for older wisps, which read their history from migrations: it
-- holds the history plus a migration they don't know, so they refuse to
-- open the database and their pickers see a newer schema. This build never
-- reads it. The runner renamed the old migrations table to migration in
-- this transaction, so any migrations table here is a stray an older wisp
-- created before that.
DROP TABLE IF EXISTS migrations;
CREATE TABLE migrations (
  id         INTEGER PRIMARY KEY,
  name       TEXT NOT NULL,
  applied_at TEXT NOT NULL
);
INSERT INTO migrations (id, name, applied_at) SELECT id, name, applied_at FROM migration;
INSERT INTO migrations (id, name, applied_at)
  VALUES (999, 'newer-wisp-singular-tables', strftime('%Y-%m-%dT%H:%M:%SZ', 'now'));
`},
	{10, "agent-conversation-status", `
-- A pane's agent, its conversations and its status move out of pane into
-- tables of their own. pane keeps its columns until a later migration; no
-- code reads the new tables yet.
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

-- The copy. The migration's time is written the way Stamp writes times:
-- nanoseconds, UTC, so it sorts as text with the rest.
--
-- Every agent pane but a setup window becomes an agent with the pane's id,
-- so old history maps without a lookup. It started at the earliest of its
-- pane's first status event, its status's since and now: no later than the
-- status it holds, so ending it at that status's time ends it. A pane with
-- no tmux pane is stopped: its agent is ended, and keeps its resume record
-- for restore.
INSERT INTO agent (id, task_id, pane_id, harness, owner_pid, owner_started,
  resume_command, resume_cwd, restore_state, started_at, ended_at)
SELECT p.id, p.task_id, p.id, p.agent, p.owner_pid, p.owner_started,
  p.resume_command, p.resume_cwd, p.restore_state,
  MIN(COALESCE((SELECT MIN(e.at) FROM status_events e WHERE e.pane_id = p.id), strftime('%Y-%m-%dT%H:%M:%f', 'now') || '000000Z'),
    COALESCE(p.status_since, strftime('%Y-%m-%dT%H:%M:%f', 'now') || '000000Z')),
  CASE WHEN p.tmux_pane IS NULL THEN strftime('%Y-%m-%dT%H:%M:%f', 'now') || '000000Z' END
FROM pane p
WHERE p.agent IS NOT NULL AND p.agent <> 'setup';

-- One conversation per agent whose pane has a session id. Its title
-- columns become name columns.
INSERT INTO conversation (agent_id, session_id, transcript_path, name, name_pending,
  name_set, name_checked_goal, last_prompt, last_reply, recap, recap_at, started_at)
SELECT a.id, p.agent_session_id, p.transcript_path, p.title, p.title_pending,
  p.title_set, p.title_goal, p.last_prompt, p.last_reply, p.recap, p.recap_at, a.started_at
FROM agent a JOIN pane p ON p.id = a.pane_id
WHERE p.agent_session_id IS NOT NULL;

-- One status per agent whose pane has one. Setup windows' statuses aren't
-- copied: a running one reports again at its next change.
INSERT INTO status (agent_id, status, reason, since, seen)
SELECT a.id, p.status, p.reason,
  COALESCE(p.status_since, strftime('%Y-%m-%dT%H:%M:%f', 'now') || '000000Z'), p.seen
FROM agent a JOIN pane p ON p.id = a.pane_id
WHERE p.status IS NOT NULL;

-- Every status event, keyed to its pane's agent where there is one. Rows of
-- deleted panes keep their pane id with no agent.
INSERT INTO status_history (id, agent_id, pane_id, task, at, from_status, to_status, reason, origin)
SELECT e.id, a.id, e.pane_id, e.task, e.at, e.from_status, e.to_status, e.reason, e.source
FROM status_events e LEFT JOIN agent a ON a.id = e.pane_id;
`},
	{11, "pane-columns-moved", `
-- pane keeps only its own columns: the rest moved to agent, conversation
-- and status in migration 10. SQLite's way to drop columns: build the new
-- table, copy the rows with their rowids (the picker lists panes in rowid
-- order), drop the old one and rename the new one. The runner has foreign
-- keys off, so dropping pane doesn't set agent.pane_id to NULL; agent's
-- reference names pane, which is the new table once it's renamed.
CREATE TABLE pane_new (
  id        TEXT PRIMARY KEY,               -- tmux option @ws_pane
  task_id   TEXT NOT NULL REFERENCES task(id) ON DELETE CASCADE,
  tmux_pane TEXT,                           -- %N while live
  window    TEXT
);
INSERT INTO pane_new (rowid, id, task_id, tmux_pane, window)
  SELECT rowid, id, task_id, tmux_pane, window FROM pane;
DROP TABLE pane;
ALTER TABLE pane_new RENAME TO pane;
CREATE INDEX panes_task ON pane(task_id);

-- Its rows were copied to status_history in migration 10.
DROP TABLE status_events;

-- A setup run records the window it runs in, so a setup window finds its
-- latest run without reading history. Earlier runs take the pane of their
-- newest history row.
ALTER TABLE setup_run ADD COLUMN pane_id TEXT;
UPDATE setup_run SET pane_id = (
  SELECT h.pane_id FROM status_history h WHERE h.setup_run_id = setup_run.id
  ORDER BY h.at DESC, h.id DESC LIMIT 1);

-- LastUsed, and Events for a pane with no agent or run, read a pane's history.
CREATE INDEX status_history_pane ON status_history(pane_id, at);

-- Every status read finds each pane's agent (agent.LatestOf), and a resume
-- finds its conversation's agent by session id.
CREATE INDEX agent_pane ON agent(pane_id, ended_at);
CREATE INDEX conversation_session ON conversation(session_id);
`},
	{12, "session-snapshot-port-block", `
-- A task's tmux session, its layout snapshot and its port block move out of
-- task into tables of their own. task and pane keep their columns until
-- migration 13; no code reads the new tables yet.
--
-- session.key and port_block.task_id hold a task's id with no foreign key:
-- session and port_block belong to lower domains, which store a higher
-- domain's id without interpreting it.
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

-- The copy. The migration's time is written the way Stamp writes times,
-- as in migration 10.
--
-- One session per task. Its id is its key, the task's id, so the
-- @ws_session tags on running sessions still name it.
INSERT INTO session (id, key, tmux_name, stopped, last_window)
SELECT id, id, tmux_name, stopped, last_window FROM task;

-- One snapshot per task that has one, its layout copied as it is. A
-- snapshot with no snapshot_at is dated by the migration.
INSERT INTO snapshot (session_id, layout, taken_at)
SELECT id, snapshot, COALESCE(snapshot_at, strftime('%Y-%m-%dT%H:%M:%f', 'now') || '000000Z')
FROM task WHERE snapshot IS NOT NULL;

-- One port block per task with a number. wisp never recorded when a number
-- was given, so it's dated by the migration.
INSERT INTO port_block (task_id, number, assigned_at)
SELECT id, number, strftime('%Y-%m-%dT%H:%M:%f', 'now') || '000000Z'
FROM task WHERE number IS NOT NULL;

-- Each pane belongs to its task's session.
UPDATE pane SET session_id = task_id,
  created_at = strftime('%Y-%m-%dT%H:%M:%f', 'now') || '000000Z';
`},
	{13, "task-pane-columns-moved", `
-- task and pane keep only their own columns: the session, its snapshot and
-- the port block moved out in migration 12. The task's name, tmux_name
-- until now, becomes name, and a task is dated by its oldest worktree.
-- is_task goes: a worktree is in a task when the task's folder isn't the
-- worktree itself.
--
-- First, delete the sessions and port blocks whose task is gone. A build
-- from the middle of this change could leave them, and each holds a tmux
-- name or a number that a task copied below may have, which would fail
-- the copy on UNIQUE. Foreign keys are off during a migration, so the
-- session's snapshot and panes are deleted here rather than by CASCADE,
-- and an agent in one of those panes loses it, as SET NULL would do.
UPDATE agent SET pane_id = NULL WHERE pane_id IN (
  SELECT pane.id FROM pane JOIN session ON session.id = pane.session_id
  WHERE NOT EXISTS (SELECT 1 FROM task WHERE task.id = session.key));
DELETE FROM pane WHERE session_id IN (
  SELECT id FROM session WHERE NOT EXISTS (SELECT 1 FROM task WHERE task.id = session.key));
DELETE FROM snapshot WHERE session_id IN (
  SELECT id FROM session WHERE NOT EXISTS (SELECT 1 FROM task WHERE task.id = session.key));
DELETE FROM session WHERE NOT EXISTS (SELECT 1 FROM task WHERE task.id = session.key);
DELETE FROM port_block WHERE NOT EXISTS (SELECT 1 FROM task WHERE task.id = port_block.task_id);

-- Then copy what a build from the middle of this change wrote only to the
-- old columns after migration 12 ran: each copy of migration 12 again, for
-- the rows its new table is missing. The migration's time is written the
-- way Stamp writes times, as in migration 10.
--
-- The snapshot copy finds a task's session by the task's id
-- (snapshot.session_id = task.id). That holds because a session's id is
-- its key, the task's id, in this step; sessions get ids of their own
-- later.
INSERT INTO session (id, key, tmux_name, stopped, last_window)
SELECT id, id, tmux_name, stopped, last_window FROM task
WHERE NOT EXISTS (SELECT 1 FROM session WHERE session.key = task.id);

INSERT INTO snapshot (session_id, layout, taken_at)
SELECT id, snapshot, COALESCE(snapshot_at, strftime('%Y-%m-%dT%H:%M:%f', 'now') || '000000Z')
FROM task WHERE snapshot IS NOT NULL
  AND NOT EXISTS (SELECT 1 FROM snapshot WHERE snapshot.session_id = task.id);

INSERT INTO port_block (task_id, number, assigned_at)
SELECT id, number, strftime('%Y-%m-%dT%H:%M:%f', 'now') || '000000Z'
FROM task WHERE number IS NOT NULL
  AND NOT EXISTS (SELECT 1 FROM port_block WHERE port_block.task_id = task.id);

UPDATE pane SET session_id = COALESCE(session_id, task_id),
  created_at = COALESCE(created_at, strftime('%Y-%m-%dT%H:%M:%f', 'now') || '000000Z');

-- Last, rebuild task and pane, SQLite's way to drop columns: build the new
-- table, copy the rows with their rowids (the picker lists panes in rowid
-- order), drop the old one, then rename the new one to the old name.
--
-- Four references point at these tables:
--   worktree.task_id -> task(id), NO ACTION: a task with a worktree can't
--     be deleted;
--   agent.task_id -> task(id), ON DELETE CASCADE;
--   agent.pane_id -> pane(id), ON DELETE SET NULL;
--   pane.task_id -> task(id), ON DELETE CASCADE, which goes with its column:
--     pane.session_id -> session(id), ON DELETE CASCADE, replaces it.
-- The other three name task and pane, so they reach the new tables once
-- those are renamed. The old table is never renamed out of the way first:
-- SQLite would rewrite the references to follow it to its new name, and
-- dropping it would leave them pointing at nothing. The runner has foreign
-- keys off, so dropping the old tables deletes nothing through CASCADE or
-- SET NULL, and it fails the migration on any reference left broken.
CREATE TABLE task_new (
  id              TEXT PRIMARY KEY,
  name            TEXT NOT NULL UNIQUE,         -- ENG-3794, or backend/feat for an old-layout record
  folder          TEXT NOT NULL,                -- the task folder, or an old-layout record's worktree
  about           TEXT,
  migrate_rebuild INTEGER NOT NULL DEFAULT 0,
  migrate_finish  INTEGER NOT NULL DEFAULT 0,
  migrate_name    TEXT,
  created_at      TEXT NOT NULL
);
INSERT INTO task_new (rowid, id, name, folder, about, migrate_rebuild, migrate_finish, migrate_name, created_at)
SELECT rowid, id, tmux_name, folder, about, migrate_rebuild, migrate_finish, migrate_name,
  COALESCE((SELECT MIN(created_at) FROM worktree WHERE worktree.task_id = task.id),
    strftime('%Y-%m-%dT%H:%M:%f', 'now') || '000000Z')
FROM task;
DROP TABLE task;
ALTER TABLE task_new RENAME TO task;

CREATE TABLE pane_new (
  id         TEXT PRIMARY KEY,                  -- tmux option @ws_pane
  session_id TEXT NOT NULL REFERENCES session(id) ON DELETE CASCADE,
  tmux_pane  TEXT,                              -- %N while live
  window     TEXT,
  created_at TEXT NOT NULL
);
INSERT INTO pane_new (rowid, id, session_id, tmux_pane, window, created_at)
SELECT rowid, id, session_id, tmux_pane, window, created_at FROM pane;
DROP TABLE pane;
ALTER TABLE pane_new RENAME TO pane;
CREATE INDEX pane_session ON pane(session_id);
`},
	{14, "task-member", `
-- task_member records which task each worktree is in. A worktree is in one
-- task, so its id is the key. It is filled from worktree.task_id, which
-- stays until a later migration drops it.
--
-- Neither key cascades. A task with members can't be deleted, as
-- worktree.task_id's NO ACTION already ensures, and neither can a worktree
-- with a member row: a remove that forgets to unlink a worktree fails
-- instead of leaving a row that names a worktree or task that's gone.
CREATE TABLE task_member (
  worktree_id TEXT PRIMARY KEY REFERENCES worktree(id),  -- a worktree is in one task
  task_id     TEXT NOT NULL REFERENCES task(id)
);
CREATE INDEX task_member_task ON task_member(task_id);
INSERT INTO task_member (worktree_id, task_id) SELECT id, task_id FROM worktree;
`},
	{15, "worktree-task-moved", `
-- worktree keeps only its own columns: which task a worktree is in moved to
-- task_member in migration 14, and task_id goes.
--
-- First, give a member row to each worktree that has none. A build from
-- the middle of this change could record a worktree after migration 14
-- ran and write only its task_id. A row already there is kept.
INSERT INTO task_member (worktree_id, task_id)
SELECT id, task_id FROM worktree
WHERE NOT EXISTS (SELECT 1 FROM task_member WHERE task_member.worktree_id = worktree.id);

-- Then rebuild worktree, SQLite's way to drop a column: build the new
-- table, copy the rows with their rowids, drop the old one, then rename
-- the new one to the old name.
--
-- Four references concern this rebuild:
--   worktree.task_id -> task(id), NO ACTION, which goes with its column:
--     task_member.task_id -> task(id), NO ACTION, replaces it, so a task
--     with a member still can't be deleted;
--   setup_run.worktree_id -> worktree(id), ON DELETE CASCADE;
--   task_member.worktree_id -> worktree(id), NO ACTION;
--   agent.task_id -> task(id), ON DELETE CASCADE, which this leaves alone.
-- setup_run and task_member name worktree, so they reach the new table
-- once it's renamed. The old table is never renamed out of the way first:
-- SQLite would rewrite those references to follow it to its new name, and
-- dropping it would leave them pointing at nothing. The runner has foreign
-- keys off, so dropping the old table deletes no setup runs through
-- CASCADE, and it fails the migration on any reference left broken.
CREATE TABLE worktree_new (
  id               TEXT PRIMARY KEY,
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
INSERT INTO worktree_new (rowid, id, repo, repo_name, name, path, archived, adopted, missing, created_at, last_activity_at)
SELECT rowid, id, repo, repo_name, name, path, archived, adopted, missing, created_at, last_activity_at FROM worktree;
DROP TABLE worktree;
ALTER TABLE worktree_new RENAME TO worktree;
CREATE INDEX worktree_name ON worktree(name);
`},
	{16, "qids", `
-- Every task, worktree, pane and agent gets a qid as its id, and its old
-- 8-character id becomes its display_id. Every column that holds one of
-- those ids gets the qid too:
--   agent.task_id -> task(id), ON DELETE CASCADE, and agent.pane_id ->
--     pane(id), ON DELETE SET NULL: mapped in agent's rebuild;
--   pane.session_id -> session(id), ON DELETE CASCADE: a session's id is
--     its task's id, so it becomes the task's qid, in pane's rebuild;
--   task_member.task_id -> task(id) and task_member.worktree_id ->
--     worktree(id), both NO ACTION;
--   conversation.agent_id and status.agent_id -> agent(id), ON DELETE
--     CASCADE;
--   setup_run.worktree_id -> worktree(id), ON DELETE CASCADE, and
--     setup_run.pane_id, with no foreign key;
--   session.id, its primary key, and session.key, UNIQUE: both become the
--     task's qid, so a session's id is still its key;
--   snapshot.session_id -> session(id), ON DELETE CASCADE, and the pane id
--     of each pane in snapshot.layout, at $.windows[*].panes[*].id;
--   port_block.task_id, its primary key, with no foreign key;
--   status_history.agent_id and status_history.pane_id, with no foreign key;
--   event.task_id and event.actor_pane, with no foreign key.
-- Left alone: the integer ids of setup_run, status_history and event,
-- status.setup_run_id, conversation.session_id (the harness's id), and the
-- task names in status_history and event.
--
-- An old id becomes its qid through wisp_legacy_qid(entity, id, at),
-- registered in legacy.go: the qid's UUIDv7 holds at's millisecond and the
-- old id's 5 bytes, so wisp_display_id gives the old id back. This
-- migration stores what they return, so they must never change: the same
-- database must migrate to the same ids with every build. A qid of the
-- right entity, which a build rolled back from 16 may have written, comes
-- back as it is. Anything else fails the migration, and nothing changes.
--
-- legacy_id maps each old id, per entity, to its qid and display id. A row
-- that exists is dated by its own time: created_at, or an agent's
-- started_at. An id whose row is gone, such as a removed task's id in
-- event.task_id, is dated by the earliest row that names it, in event,
-- status_history, setup_run or snapshot, or by the migration's time when
-- none of those does. It maps the same way in every column that holds it.
CREATE TEMP TABLE legacy_id (
  entity     TEXT NOT NULL,
  old        TEXT NOT NULL,
  at         TEXT NOT NULL,
  qid        TEXT,
  display_id TEXT,
  PRIMARY KEY (entity, old)
);
INSERT INTO legacy_id (entity, old, at)
SELECT 'task', id, created_at FROM task
UNION ALL SELECT 'worktree', id, created_at FROM worktree
UNION ALL SELECT 'pane', id, created_at FROM pane
UNION ALL SELECT 'agent', id, started_at FROM agent;

-- OR IGNORE keeps the rows above, dated by their own times.
INSERT OR IGNORE INTO legacy_id (entity, old, at)
SELECT entity, old, COALESCE(MIN(at), strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) FROM (
  SELECT 'task' AS entity, task_id AS old, NULL AS at FROM agent
  UNION ALL SELECT 'pane', pane_id, NULL FROM agent
  UNION ALL SELECT 'task', session_id, NULL FROM pane
  UNION ALL SELECT 'task', task_id, NULL FROM task_member
  UNION ALL SELECT 'worktree', worktree_id, NULL FROM task_member
  UNION ALL SELECT 'agent', agent_id, NULL FROM conversation
  UNION ALL SELECT 'agent', agent_id, NULL FROM status
  UNION ALL SELECT 'worktree', worktree_id, started_at FROM setup_run
  UNION ALL SELECT 'pane', pane_id, started_at FROM setup_run
  UNION ALL SELECT 'task', id, NULL FROM session
  UNION ALL SELECT 'task', key, NULL FROM session
  UNION ALL SELECT 'task', session_id, taken_at FROM snapshot
  UNION ALL SELECT 'pane', p.value ->> 'id', s.taken_at
    FROM snapshot s, json_each(s.layout, '$.windows') w, json_each(w.value, '$.panes') p
    WHERE json_type(s.layout, '$.windows') = 'array' AND json_type(w.value, '$.panes') = 'array'
      AND p.value ->> 'id' <> ''
  UNION ALL SELECT 'task', task_id, NULL FROM port_block
  UNION ALL SELECT 'agent', agent_id, at FROM status_history
  UNION ALL SELECT 'pane', pane_id, at FROM status_history
  UNION ALL SELECT 'task', task_id, at FROM event
  UNION ALL SELECT 'pane', actor_pane, at FROM event
) WHERE old IS NOT NULL
GROUP BY entity, old;

UPDATE legacy_id SET qid = wisp_legacy_qid(entity, old, at);
UPDATE legacy_id SET display_id = wisp_display_id(qid);

-- Rebuild the four tables, SQLite's way to change a primary key: build the
-- new table, copy the rows with their rowids (the picker lists panes in
-- rowid order), drop the old one, then rename the new one to the old name.
-- The CHECKs refuse a write that still makes an old 8-character id.
--
-- The references above name task, worktree, pane and agent, so they reach
-- the new tables once those are renamed. The old table is never renamed
-- out of the way first: SQLite would rewrite the references to follow it
-- to its new name, and dropping it would leave them pointing at nothing.
-- The runner has foreign keys off, so dropping an old table deletes
-- nothing through CASCADE or SET NULL, and it fails the migration on any
-- reference left broken.
CREATE TABLE task_new (
  id              TEXT PRIMARY KEY CHECK (id GLOB 'qid::task:*'),
  display_id      TEXT NOT NULL UNIQUE CHECK (length(display_id) = 8),
  name            TEXT NOT NULL UNIQUE,         -- ENG-3794, or backend/feat for an old-layout record
  folder          TEXT NOT NULL,                -- the task folder, or an old-layout record's worktree
  about           TEXT,
  migrate_rebuild INTEGER NOT NULL DEFAULT 0,
  migrate_finish  INTEGER NOT NULL DEFAULT 0,
  migrate_name    TEXT,
  created_at      TEXT NOT NULL
);
INSERT INTO task_new (rowid, id, display_id, name, folder, about, migrate_rebuild, migrate_finish, migrate_name, created_at)
SELECT t.rowid, l.qid, l.display_id, t.name, t.folder, t.about, t.migrate_rebuild, t.migrate_finish, t.migrate_name, t.created_at
FROM task t JOIN legacy_id l ON l.entity = 'task' AND l.old = t.id;
DROP TABLE task;
ALTER TABLE task_new RENAME TO task;

CREATE TABLE worktree_new (
  id               TEXT PRIMARY KEY CHECK (id GLOB 'qid::worktree:*'),
  display_id       TEXT NOT NULL UNIQUE CHECK (length(display_id) = 8),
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
INSERT INTO worktree_new (rowid, id, display_id, repo, repo_name, name, path, archived, adopted, missing, created_at, last_activity_at)
SELECT w.rowid, l.qid, l.display_id, w.repo, w.repo_name, w.name, w.path, w.archived, w.adopted, w.missing, w.created_at, w.last_activity_at
FROM worktree w JOIN legacy_id l ON l.entity = 'worktree' AND l.old = w.id;
DROP TABLE worktree;
ALTER TABLE worktree_new RENAME TO worktree;
CREATE INDEX worktree_name ON worktree(name);

CREATE TABLE pane_new (
  id         TEXT PRIMARY KEY CHECK (id GLOB 'qid::pane:*'),  -- tmux option @ws_pane
  display_id TEXT NOT NULL UNIQUE CHECK (length(display_id) = 8),
  session_id TEXT NOT NULL REFERENCES session(id) ON DELETE CASCADE,
  tmux_pane  TEXT,                              -- %N while live
  window     TEXT,
  created_at TEXT NOT NULL
);
INSERT INTO pane_new (rowid, id, display_id, session_id, tmux_pane, window, created_at)
SELECT p.rowid, l.qid, l.display_id,
  (SELECT qid FROM legacy_id WHERE entity = 'task' AND old = p.session_id),
  p.tmux_pane, p.window, p.created_at
FROM pane p JOIN legacy_id l ON l.entity = 'pane' AND l.old = p.id;
DROP TABLE pane;
ALTER TABLE pane_new RENAME TO pane;
CREATE INDEX pane_session ON pane(session_id);

CREATE TABLE agent_new (
  id             TEXT PRIMARY KEY CHECK (id GLOB 'qid::agent:*'),
  display_id     TEXT NOT NULL UNIQUE CHECK (length(display_id) = 8),
  task_id        TEXT NOT NULL REFERENCES task(id) ON DELETE CASCADE,
  pane_id        TEXT REFERENCES pane(id) ON DELETE SET NULL,
  harness        TEXT NOT NULL,
  owner_pid      INTEGER,
  owner_started  TEXT,
  resume_command TEXT,
  resume_cwd     TEXT,
  restore_state  TEXT,
  started_at     TEXT NOT NULL,
  ended_at       TEXT
);
INSERT INTO agent_new (rowid, id, display_id, task_id, pane_id, harness, owner_pid, owner_started,
  resume_command, resume_cwd, restore_state, started_at, ended_at)
SELECT a.rowid, l.qid, l.display_id,
  (SELECT qid FROM legacy_id WHERE entity = 'task' AND old = a.task_id),
  (SELECT qid FROM legacy_id WHERE entity = 'pane' AND old = a.pane_id),
  a.harness, a.owner_pid, a.owner_started, a.resume_command, a.resume_cwd, a.restore_state,
  a.started_at, a.ended_at
FROM agent a JOIN legacy_id l ON l.entity = 'agent' AND l.old = a.id;
DROP TABLE agent;
ALTER TABLE agent_new RENAME TO agent;
CREATE UNIQUE INDEX agent_open_pane ON agent(pane_id) WHERE ended_at IS NULL;
CREATE INDEX agent_pane ON agent(pane_id, ended_at);

-- Then every other column that holds an id. A NULL stays NULL.
UPDATE task_member SET
  task_id = (SELECT qid FROM legacy_id WHERE entity = 'task' AND old = task_member.task_id),
  worktree_id = (SELECT qid FROM legacy_id WHERE entity = 'worktree' AND old = task_member.worktree_id);
UPDATE conversation SET
  agent_id = (SELECT qid FROM legacy_id WHERE entity = 'agent' AND old = conversation.agent_id);
UPDATE status SET
  agent_id = (SELECT qid FROM legacy_id WHERE entity = 'agent' AND old = status.agent_id)
WHERE agent_id IS NOT NULL;
UPDATE setup_run SET
  worktree_id = (SELECT qid FROM legacy_id WHERE entity = 'worktree' AND old = setup_run.worktree_id),
  pane_id = (SELECT qid FROM legacy_id WHERE entity = 'pane' AND old = setup_run.pane_id);
UPDATE session SET
  id = (SELECT qid FROM legacy_id WHERE entity = 'task' AND old = session.id),
  key = (SELECT qid FROM legacy_id WHERE entity = 'task' AND old = session.key);
UPDATE snapshot SET
  session_id = (SELECT qid FROM legacy_id WHERE entity = 'task' AND old = snapshot.session_id);
UPDATE port_block SET
  task_id = (SELECT qid FROM legacy_id WHERE entity = 'task' AND old = port_block.task_id);
UPDATE status_history SET
  agent_id = (SELECT qid FROM legacy_id WHERE entity = 'agent' AND old = status_history.agent_id),
  pane_id = (SELECT qid FROM legacy_id WHERE entity = 'pane' AND old = status_history.pane_id)
WHERE agent_id IS NOT NULL OR pane_id IS NOT NULL;
UPDATE event SET
  task_id = (SELECT qid FROM legacy_id WHERE entity = 'task' AND old = event.task_id),
  actor_pane = (SELECT qid FROM legacy_id WHERE entity = 'pane' AND old = event.actor_pane)
WHERE task_id IS NOT NULL OR actor_pane IS NOT NULL;

-- Each pane's id in a snapshot's layout, keeping the panes' and windows'
-- order and every other field. A window with no panes array, and a pane
-- whose id is empty or missing, is kept as it is. A subquery's or a CASE's
-- result may lose its JSON type, so each is passed through json():
-- json_set and json_group_array would store it as a string otherwise.
UPDATE snapshot SET layout = json_set(layout, '$.windows', json((
  SELECT json_group_array(json(CASE WHEN json_type(w.value, '$.panes') = 'array'
    THEN json_set(w.value, '$.panes', json((
      SELECT json_group_array(json(CASE WHEN p.value ->> 'id' IS NULL OR p.value ->> 'id' = ''
        THEN p.value
        ELSE json_set(p.value, '$.id',
          (SELECT qid FROM legacy_id WHERE entity = 'pane' AND old = p.value ->> 'id')) END) ORDER BY p.key)
      FROM json_each(w.value, '$.panes') p)))
    ELSE w.value END) ORDER BY w.key)
  FROM json_each(layout, '$.windows') w)))
WHERE json_type(layout, '$.windows') = 'array';

DROP TABLE legacy_id;
`},
	{17, "parent-done-added-by", `
-- Sub tasks, the done mark, and who added each worktree.
--
-- task.parent_id is a new foreign key, from task to itself: removing a task
-- sets its sub tasks' parent_id to NULL. SQLite adds a REFERENCES column in
-- place when its default is NULL, so no table is rebuilt, and every
-- reference to task and worktree stays as it is (Decision 2).
ALTER TABLE task ADD COLUMN parent_id TEXT REFERENCES task(id) ON DELETE SET NULL;
ALTER TABLE task ADD COLUMN done_reason TEXT;   -- why it's ready to remove; NULL when not marked
ALTER TABLE task ADD COLUMN done_at TEXT;
CREATE INDEX task_parent ON task(parent_id);
ALTER TABLE worktree ADD COLUMN added_by TEXT;  -- the actor's JSON (Decision 5); NULL when not known
-- PaneByTmuxPane looks a pane up by its %N on every hook.
CREATE INDEX pane_tmux_pane ON pane(tmux_pane);

-- The task an agent acted from, for each agent's task_created and
-- worktree_added event whose actor_task isn't the event's own task. It is
-- the first of: the task whose session holds the event's actor_pane; the
-- task_id of the newest event at or before it whose task is the actor_task
-- name, which is the task called that then. NULL when neither is known.
CREATE TABLE acting_task (event_id INTEGER PRIMARY KEY, task_id TEXT);
INSERT INTO acting_task (event_id, task_id)
SELECT e.id, COALESCE(
  (SELECT p.session_id FROM pane p WHERE p.id = e.actor_pane),
  (SELECT o.task_id FROM event o WHERE o.task = e.actor_task AND o.at <= e.at ORDER BY o.at DESC, o.id DESC LIMIT 1))
FROM event e
WHERE e.kind IN ('task_created', 'worktree_added') AND e.actor = 'agent'
  AND e.actor_task IS NOT NULL AND e.actor_task <> e.task;

-- A task's parent is the task its newest task_created event's agent acted
-- from. It is kept only if that task exists, is older than the child and
-- isn't the child: a parent no longer there means none. A task whose
-- newest task_created event is the user's has none.
UPDATE task SET parent_id = (
  SELECT p.id FROM task p
  WHERE p.id = (SELECT a.task_id FROM event e LEFT JOIN acting_task a ON a.event_id = e.id
      WHERE e.kind = 'task_created' AND e.task_id = task.id
      ORDER BY e.at DESC, e.id DESC LIMIT 1)
    AND p.id <> task.id AND p.created_at < task.created_at);

-- A worktree's added_by is the actor of the newest worktree_added event
-- with its member row's task_id and its repo_name; NULL when there's none.
-- The user is {"kind":"user"}. An agent is {"kind":"agent"} with its pane
-- and its task_id: the event's own task_id when the agent was the task's
-- own (actor_task = task), otherwise the task it acted from. The task it
-- acted from can still be the event's own: actor_task is the agent's
-- session's tmux name, which can differ from its task's name, and its pane
-- can be in the task's own session. NULLIF leaves task_id out then. So the
-- rule "only ones its task's agents added" (an agent's, whose task_id is
-- the worktree's task) allows exactly the worktrees today's rule
-- (actor_task = task) allows. json_patch adds no key whose value is NULL,
-- so keys with no value are left out.
UPDATE worktree SET added_by = (
  SELECT CASE e.actor
    WHEN 'user' THEN json_object('kind', 'user')
    WHEN 'agent' THEN json_patch(json_object('kind', 'agent'), json_object(
      'task_id', CASE WHEN e.actor_task = e.task THEN e.task_id ELSE NULLIF(a.task_id, e.task_id) END,
      'pane', e.actor_pane))
    END
  FROM task_member m
  JOIN event e ON e.kind = 'worktree_added' AND e.task_id = m.task_id AND e.repo = worktree.repo_name
  LEFT JOIN acting_task a ON a.event_id = e.id
  WHERE m.worktree_id = worktree.id
  ORDER BY e.at DESC, e.id DESC LIMIT 1);

DROP TABLE acting_task;
`},
	{18, "pending-notification", `
-- The waiting room status/notify owns: each row is a notification waiting
-- out its 2 seconds until due_at. Stage 7's timer reads the same rows. An
-- agent or a setup run has one row at most, and a row is deleted with its
-- agent, run or pane.
CREATE TABLE pending_notification (
  agent_id     TEXT UNIQUE REFERENCES agent(id) ON DELETE CASCADE,
  setup_run_id INTEGER UNIQUE REFERENCES setup_run(id) ON DELETE CASCADE,
  pane_id      TEXT NOT NULL REFERENCES pane(id) ON DELETE CASCADE,
  status_since TEXT NOT NULL,   -- the status's since, as status.since holds it
  due_at       TEXT NOT NULL,
  CHECK ((agent_id IS NULL) <> (setup_run_id IS NULL)));
CREATE INDEX pending_notification_due ON pending_notification(due_at);
`},
	{19, "workflow", `
-- Workflow runs, each run's activities, and the lock that keeps one run
-- per task. Each table has one owner folder in domain-platform-workflow:
-- run, activity and lock.
--
-- task_id is a plain qid with no foreign key, so a run outlives its task;
-- task is the task's name when the run started. caller is the actor's
-- JSON, without its scope. env is a JSON array of NAME=value, without
-- secret-named variables; the engine sets it NULL in the transaction that
-- ends the run. pivot is the pivot activity's seq, NULL for none, and
-- parked_seq the seq of the activity a parked run parked at, NULL when it
-- isn't parked. undo is 1 once the run has started undoing: a run parked
-- with it set finishes its undo when resumed. A run with no owner has a
-- NULL owner_pid and owner_started. A run is unfinished (running, undoing
-- or parked) exactly while its ended_at is NULL, and a task has one
-- unfinished run at most.
CREATE TABLE workflow_run (
  id            TEXT PRIMARY KEY CHECK (id GLOB 'qid::run:*'),
  display_id    TEXT NOT NULL UNIQUE CHECK (length(display_id) = 8),
  workflow      TEXT NOT NULL,
  version       INTEGER NOT NULL,
  task_id       TEXT NOT NULL,
  task          TEXT NOT NULL,
  input         TEXT,                                   -- JSON
  caller        TEXT NOT NULL,                          -- JSON
  env           TEXT,                                   -- JSON
  state         TEXT NOT NULL CHECK (state IN ('running', 'undoing', 'parked', 'completed', 'cancelled', 'failed')),
  pivot         INTEGER,
  reason        TEXT,                                   -- why it parked
  parked_seq    INTEGER,                                -- the activity it parked at
  error         TEXT,
  makes_task    INTEGER NOT NULL DEFAULT 0 CHECK (makes_task IN (0, 1)),
  owner_pid     INTEGER,
  owner_started TEXT,
  epoch         INTEGER NOT NULL DEFAULT 0,
  cancel        INTEGER NOT NULL DEFAULT 0 CHECK (cancel IN (0, 1)),
  undo          INTEGER NOT NULL DEFAULT 0 CHECK (undo IN (0, 1)),
  started_at    TEXT NOT NULL,
  updated_at    TEXT NOT NULL,
  ended_at      TEXT,
  CHECK ((ended_at IS NULL) = (state IN ('running', 'undoing', 'parked'))));
CREATE UNIQUE INDEX workflow_run_unfinished_task ON workflow_run(task_id) WHERE ended_at IS NULL;

-- A run's whole plan, saved when it starts: one row per activity, by seq.
CREATE TABLE workflow_activity (
  run_id      TEXT NOT NULL REFERENCES workflow_run(id) ON DELETE CASCADE,
  seq         INTEGER NOT NULL,
  name        TEXT NOT NULL,
  kind        TEXT NOT NULL CHECK (kind IN ('local', 'checked', 'unchecked')),
  args        TEXT,                                     -- JSON
  state       TEXT NOT NULL CHECK (state IN ('pending', 'started', 'done', 'failed', 'undone', 'skipped')),
  attempts    INTEGER NOT NULL DEFAULT 0,
  output      TEXT,                                     -- JSON
  error       TEXT,
  started_at  TEXT,
  finished_at TEXT,
  PRIMARY KEY (run_id, seq));

-- key is a task's qid. A run holds one key at most, until it ends.
CREATE TABLE workflow_lock (
  key    TEXT PRIMARY KEY,
  run_id TEXT NOT NULL UNIQUE REFERENCES workflow_run(id) ON DELETE CASCADE);

-- The run an event was written in; NULL outside a run. No foreign key: an
-- event outlives its run.
ALTER TABLE event ADD COLUMN run_id TEXT;
`},
	{20, "migrate-progress-converted", `
-- wisp migrate's progress on a task (migration 5's migrate_rebuild,
-- migrate_finish and migrate_name) becomes a parked migrate run, and the
-- three columns go (Decision 21). Each task with any of them set gets a
-- migrate v1 run, parked, started by the user, with no environment, the
-- input {task_id, name}, and the seven activities of the migrate
-- workflow; the run holds the task's lock:
--   finish = 1: stop through records are done, and stop's output is
--     {"stopped": rebuild}; it parks at settings.
--   finish = 0, rebuild = 1: stop is done, with {"stopped": true}; it
--     parks at move.
--   only a name: every activity is pending; it parks at stop.
-- The name is migrate_name. With none (or ''), it is the task's name once
-- its records moved, else what wisp migrate moves it as: a lone
-- worktree's own name (its folder is the worktree), or the task's.
-- A task has one unfinished run at most: one that another unfinished run
-- holds already (a run of the task, or the task's lock) keeps that run.
-- Its progress is dropped, and it gets an ended migrate run instead, as a
-- trace: cancelled, its seven activities pending, holding nothing, its
-- reason naming the progress dropped and the backup that keeps it, so
-- wisp workflow list --all and wisp workflow show keep a record until
-- ended runs are pruned.
--
-- A run's qid is wisp_legacy_qid('run', <its task's display id>, <the
-- migration's time>) (legacy.go): each run has its task's display id,
-- which no other run has, as there is one per task.
CREATE TEMP TABLE converted AS
SELECT wisp_legacy_qid('run', t.display_id, strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) AS run_id,
  t.id AS task_id, t.name AS task,
  COALESCE(NULLIF(t.migrate_name, ''),
    CASE WHEN t.migrate_finish THEN t.name END,
    (SELECT w.name FROM task_member m JOIN worktree w ON w.id = m.worktree_id
      WHERE m.task_id = t.id AND w.path = t.folder LIMIT 1),
    t.name) AS name,
  t.migrate_rebuild AS rebuild, t.migrate_finish AS finish, t.migrate_name AS migrate_name,
  EXISTS (SELECT 1 FROM workflow_run r WHERE r.task_id = t.id AND r.ended_at IS NULL)
    OR EXISTS (SELECT 1 FROM workflow_lock l WHERE l.key = t.id) AS held,
  strftime('%Y-%m-%dT%H:%M:%f000000Z', 'now') AS at
FROM task t
WHERE t.migrate_rebuild OR t.migrate_finish OR t.migrate_name IS NOT NULL;

INSERT INTO workflow_run (id, display_id, workflow, version, task_id, task, input, caller, env, state, pivot,
  reason, parked_seq, started_at, updated_at, ended_at)
SELECT run_id, wisp_display_id(run_id), 'migrate', 1, task_id, task, json_object('task_id', task_id, 'name', name),
  '{"kind":"user"}', NULL, CASE WHEN held THEN 'cancelled' ELSE 'parked' END, 5,
  CASE WHEN held THEN 'not converted: another unfinished run held the task, so the progress of a wisp migrate cut short ('
      || substr(CASE WHEN rebuild THEN ', rebuild' ELSE '' END || CASE WHEN finish THEN ', finish' ELSE '' END
        || CASE WHEN migrate_name IS NOT NULL THEN ', name "' || migrate_name || '"' ELSE '' END, 3)
      || ') was dropped; backups/wisp-before-20.db keeps it'
    ELSE 'converted from a wisp migrate that was cut short' END,
  CASE WHEN held THEN NULL WHEN finish THEN 6 WHEN rebuild THEN 2 ELSE 1 END, at, at,
  CASE WHEN held THEN at END
FROM converted;

WITH plan (seq, name, kind) AS (VALUES
  (1, 'stop', 'checked'), (2, 'move', 'checked'), (3, 'repair', 'checked'), (4, 'links', 'unchecked'),
  (5, 'records', 'local'), (6, 'settings', 'checked'), (7, 'rebuild', 'checked')),
step AS (
  SELECT c.run_id, c.rebuild, c.held, c.at, p.seq, p.name, p.kind,
    NOT c.held AND ((c.finish AND p.seq <= 5) OR (c.rebuild AND p.seq = 1)) AS done
  FROM converted c CROSS JOIN plan p)
INSERT INTO workflow_activity (run_id, seq, name, kind, state, attempts, output, started_at, finished_at)
SELECT run_id, seq, name, kind, CASE WHEN done THEN 'done' ELSE 'pending' END, done,
  CASE WHEN done AND seq = 1 THEN json_object('stopped', json(CASE WHEN rebuild THEN 'true' ELSE 'false' END)) END,
  CASE WHEN done THEN at END, CASE WHEN done THEN at END
FROM step;

INSERT INTO workflow_lock (key, run_id) SELECT task_id, run_id FROM converted WHERE NOT held;

DROP TABLE converted;
ALTER TABLE task DROP COLUMN migrate_rebuild;
ALTER TABLE task DROP COLUMN migrate_finish;
ALTER TABLE task DROP COLUMN migrate_name;
`},
	{21, "agent-token-hash", `
ALTER TABLE agent ADD COLUMN token_hash TEXT;
CREATE UNIQUE INDEX agent_token_hash ON agent(token_hash) WHERE token_hash IS NOT NULL;
`},
	{22, "event-envelope", `
-- event is rebuilt as the design's envelope (Decision 17), one row per old
-- row:
--   id: wisp_event_qid(old id, at) (legacy.go), a UUIDv7 of at's
--     millisecond with the old id in its random bits. It never fails: an
--     at that isn't RFC 3339 dates it at the Unix epoch.
--   seq: the old id, so the order stays. A new event takes MAX(seq) + 1 in
--     its BEGIN IMMEDIATE transaction, so seq follows commit order.
--   type: the old kind, unchanged.
--   partition_key: the task's id, or '' for none.
--   payload: the old detail, with task, task_id and repo added. A detail
--     that isn't a JSON object is kept, as text, under "detail"; none is {}.
--   produced_at: the old at, unchanged.
--   source: the actor's kind, task and pane, and the run, with the agent
--     open in the actor's pane at the time when the actor was an agent.
-- json_patch drops null members: a key with no value is left out of
-- payload and source, and in payload it also removes a detail key of the
-- same name (a detail's "repo" goes when the row's repo is NULL).
CREATE TABLE event_new (
  id            TEXT NOT NULL PRIMARY KEY CHECK (id GLOB 'qid::event:*'),
  seq           INTEGER NOT NULL UNIQUE, -- commit order
  type          TEXT NOT NULL,
  schema        INTEGER NOT NULL DEFAULT 1,
  partition_key TEXT NOT NULL DEFAULT '',
  payload       TEXT NOT NULL DEFAULT '{}',
  produced_at   TEXT NOT NULL,
  source        TEXT NOT NULL DEFAULT '{}'
);
INSERT INTO event_new (id, seq, type, schema, partition_key, payload, produced_at, source)
SELECT wisp_event_qid(e.id, e.at), e.id, e.kind, 1, coalesce(e.task_id, ''),
  json_patch(
    CASE WHEN e.detail IS NULL THEN '{}'
      WHEN NOT json_valid(e.detail) THEN json_object('detail', e.detail)
      WHEN json_type(e.detail) = 'object' THEN e.detail
      ELSE json_object('detail', e.detail) END,
    json_object('task', NULLIF(e.task, ''), 'task_id', NULLIF(e.task_id, ''), 'repo', NULLIF(e.repo, ''))),
  e.at,
  json_patch('{}', json_object('kind', e.actor, 'task', NULLIF(e.actor_task, ''), 'pane', NULLIF(e.actor_pane, ''),
    'run_id', NULLIF(e.run_id, ''),
    'agent_id', CASE WHEN e.actor = 'agent' THEN (SELECT a.id FROM agent a
      WHERE a.pane_id = e.actor_pane AND a.started_at <= e.at AND (a.ended_at IS NULL OR a.ended_at >= e.at)
      ORDER BY a.started_at DESC LIMIT 1) END))
FROM event e;
DROP TABLE event;
ALTER TABLE event_new RENAME TO event;
CREATE INDEX event_type ON event(type, seq);
CREATE INDEX event_partition ON event(partition_key, seq);

-- Each consumer's place in the log (Decision 18).
CREATE TABLE event_consumer (
  consumer      TEXT NOT NULL PRIMARY KEY,
  last_event_id TEXT,
  last_seq      INTEGER NOT NULL DEFAULT 0,
  failing_since TEXT,
  error         TEXT
);

-- The ids of the hook envelopes wispd has applied, so a spooled copy of
-- one applies once (Decision 19).
CREATE TABLE hook_inbox (
  id         TEXT NOT NULL PRIMARY KEY, -- the envelope's UUIDv7, not a qid
  harness    TEXT NOT NULL,
  applied_at TEXT NOT NULL
);
`},
	{23, "setup-run-qid", `
-- setup_run is rebuilt with a qid for each run, one row per old row, in
-- its rowid order:
--   id: wisp_seq_qid('setup_run', old id, started_at) (legacy.go), a
--     UUIDv7 of started_at's millisecond with the old id in its random
--     bits, so two runs of one millisecond never share one. It never
--     fails: a started_at that isn't RFC 3339 dates it at the Unix epoch.
--   display_id: wisp_display_id of it.
--   seq: the old id, so the order stays. A new run takes MAX(seq) + 1 in
--     its BEGIN IMMEDIATE transaction. A worktree's or a pane's newest run
--     is the one with the highest seq: qids order only by millisecond.
--   script: the commands a run ran, one per line; NULL for these.
--
-- setup_run_map maps each old id to its qid, and every column and JSON
-- field that holds an old id is rewritten through it, so it names the
-- same run:
--   status.setup_run_id and pending_notification.setup_run_id ->
--     setup_run(id), ON DELETE CASCADE, and status_history.setup_run_id,
--     with no foreign key: the three tables are rebuilt with text in the
--     column, keeping their rowids;
--   $.run in the output of each setup:<repo> activity of an unfinished
--     add run, which its undo and its windows read;
--   $.setup_run_id in each status.changed event's payload, which becomes
--     $.setup_run, its partition key the qid.
-- An old id whose run is gone (pruned, or removed with its worktree) names
-- no run after it. Nor does a history row or an event from before the run
-- with its id began: an INTEGER PRIMARY KEY reuses the highest id once its
-- row is deleted, so such a row is an earlier, gone run's. "Before" has a
-- second's slack, for clocks and julianday's rounding; a time julianday
-- can't read is taken as the run's.
-- A status_history row of a gone run keeps its pane and statuses with a
-- NULL setup_run_id; an output or a payload loses the field, and that
-- event's partition key is ''. A status or pending notification of a gone
-- run, which its foreign key would have deleted, goes. An ended add run's
-- outputs are left as they are: nothing reads them again.
CREATE TEMP TABLE setup_run_map (
  old   INTEGER PRIMARY KEY,
  id    TEXT NOT NULL,
  since REAL                -- julianday(started_at) less a second; NULL when unreadable
);
INSERT INTO setup_run_map (old, id, since)
SELECT id, wisp_seq_qid('setup_run', id, started_at), julianday(started_at) - 1.0 / 86400 FROM setup_run;

-- The old tables are dropped and the new ones renamed into their places,
-- as migration 16 did: the references name setup_run, so they reach the
-- new table once it has the name.
CREATE TABLE setup_run_new (                -- last 20 per worktree
  id              TEXT NOT NULL PRIMARY KEY CHECK (id GLOB 'qid::setup_run:*'),
  display_id      TEXT NOT NULL UNIQUE CHECK (length(display_id) = 8),
  seq             INTEGER NOT NULL UNIQUE,  -- the order the runs began in
  worktree_id     TEXT NOT NULL REFERENCES worktree(id) ON DELETE CASCADE,
  started_at      TEXT NOT NULL,
  finished_at     TEXT,
  exit_code       INTEGER,
  log_path        TEXT NOT NULL,
  lockfile_hashes TEXT,                     -- JSON, on success
  pane_id         TEXT,                     -- the setup window's pane, once it started the run
  script          TEXT                      -- the commands run, one per line
);
INSERT INTO setup_run_new (rowid, id, display_id, seq, worktree_id, started_at, finished_at, exit_code, log_path,
  lockfile_hashes, pane_id)
SELECT r.rowid, m.id, wisp_display_id(m.id), r.id, r.worktree_id, r.started_at, r.finished_at, r.exit_code, r.log_path,
  r.lockfile_hashes, r.pane_id
FROM setup_run r JOIN setup_run_map m ON m.old = r.id;
DROP TABLE setup_run;
ALTER TABLE setup_run_new RENAME TO setup_run;
CREATE INDEX setup_run_worktree ON setup_run(worktree_id, seq);
CREATE INDEX setup_run_pane ON setup_run(pane_id, seq);  -- a setup window's newest run (status's setup_pane)

CREATE TABLE status_new (
  agent_id     TEXT UNIQUE REFERENCES agent(id) ON DELETE CASCADE,
  setup_run_id TEXT UNIQUE REFERENCES setup_run(id) ON DELETE CASCADE,
  status       TEXT NOT NULL,
  reason       TEXT,
  since        TEXT NOT NULL,
  seen         INTEGER NOT NULL DEFAULT 1,
  CHECK ((agent_id IS NULL) <> (setup_run_id IS NULL)));
INSERT INTO status_new (rowid, agent_id, setup_run_id, status, reason, since, seen)
SELECT s.rowid, s.agent_id, m.id, s.status, s.reason, s.since, s.seen
FROM status s LEFT JOIN setup_run_map m ON m.old = s.setup_run_id
WHERE s.setup_run_id IS NULL OR m.id IS NOT NULL;
DROP TABLE status;
ALTER TABLE status_new RENAME TO status;

CREATE TABLE status_history_new (
  id           INTEGER PRIMARY KEY,
  agent_id     TEXT,
  setup_run_id TEXT,
  pane_id      TEXT,
  task         TEXT,
  at           TEXT NOT NULL,
  from_status  TEXT,
  to_status    TEXT,
  reason       TEXT,
  origin       TEXT NOT NULL);
INSERT INTO status_history_new (id, agent_id, setup_run_id, pane_id, task, at, from_status, to_status, reason, origin)
SELECT h.id, h.agent_id, m.id, h.pane_id, h.task, h.at, h.from_status, h.to_status, h.reason, h.origin
FROM status_history h LEFT JOIN setup_run_map m ON m.old = h.setup_run_id
  AND (m.since IS NULL OR julianday(h.at) IS NULL OR julianday(h.at) >= m.since);
DROP TABLE status_history;
ALTER TABLE status_history_new RENAME TO status_history;
CREATE INDEX status_history_at ON status_history(at);
CREATE INDEX status_history_agent ON status_history(agent_id, at);
CREATE INDEX status_history_pane ON status_history(pane_id, at);

CREATE TABLE pending_notification_new (
  agent_id     TEXT UNIQUE REFERENCES agent(id) ON DELETE CASCADE,
  setup_run_id TEXT UNIQUE REFERENCES setup_run(id) ON DELETE CASCADE,
  pane_id      TEXT NOT NULL REFERENCES pane(id) ON DELETE CASCADE,
  status_since TEXT NOT NULL,   -- the status's since, as status.since holds it
  due_at       TEXT NOT NULL,
  CHECK ((agent_id IS NULL) <> (setup_run_id IS NULL)));
INSERT INTO pending_notification_new (rowid, agent_id, setup_run_id, pane_id, status_since, due_at)
SELECT n.rowid, n.agent_id, m.id, n.pane_id, n.status_since, n.due_at
FROM pending_notification n LEFT JOIN setup_run_map m ON m.old = n.setup_run_id
WHERE n.setup_run_id IS NULL OR m.id IS NOT NULL;
DROP TABLE pending_notification;
ALTER TABLE pending_notification_new RENAME TO pending_notification;
CREATE INDEX pending_notification_due ON pending_notification(due_at);

-- A CASE, unlike AND, reads json_type only once json_valid has passed:
-- json_type fails the statement on text that isn't JSON.
UPDATE workflow_activity SET output = CASE
    WHEN (SELECT m.id FROM setup_run_map m WHERE m.old = workflow_activity.output ->> '$.run') IS NULL
      THEN json_remove(output, '$.run')
    ELSE json_set(output, '$.run', (SELECT m.id FROM setup_run_map m WHERE m.old = workflow_activity.output ->> '$.run')) END
WHERE name GLOB 'setup:*'
  AND CASE WHEN json_valid(output) THEN json_type(output, '$.run') END = 'integer'
  AND run_id IN (SELECT id FROM workflow_run WHERE workflow = 'add' AND ended_at IS NULL);

UPDATE event SET
  payload = CASE
    WHEN (SELECT m.id FROM setup_run_map m WHERE m.old = event.payload ->> '$.setup_run_id'
        AND (m.since IS NULL OR julianday(event.produced_at) IS NULL OR julianday(event.produced_at) >= m.since)) IS NULL
      THEN json_remove(payload, '$.setup_run_id')
    ELSE json_set(json_remove(payload, '$.setup_run_id'), '$.setup_run',
      (SELECT m.id FROM setup_run_map m WHERE m.old = event.payload ->> '$.setup_run_id')) END,
  partition_key = COALESCE((SELECT m.id FROM setup_run_map m WHERE m.old = event.payload ->> '$.setup_run_id'
    AND (m.since IS NULL OR julianday(event.produced_at) IS NULL OR julianday(event.produced_at) >= m.since)), '')
WHERE type = 'status.changed'
  AND CASE WHEN json_valid(payload) THEN json_type(payload, '$.setup_run_id') END = 'integer';

DROP TABLE setup_run_map;

-- The tool calls in flight in each agent's conversations, which tell a !
-- command you typed from the agent's own (Decision 37; 7b-5 F16, F17).
-- It is in this migration so one backup, wisp-before-23.db, covers 7b-5.
-- F17's columns and key, typed (fix round 1): ids and times are TEXT, as
-- elsewhere, the key, the session and the start are never NULL (every
-- PreToolUse carries a session id, and its start is known: F16), and the
-- flags are 0 or 1.
-- 7b.40 writes and reads it, and adds subagent, the subagent that made
-- the call (Claude's agent_id; '' for the conversation's own), whose call
-- may run on past its turn's Stop, and fingerprint, a hash of the call's
-- tool and input, by which a permission prompt approves only its own call.
-- A row with no session is wispd's own mark that it may have missed a call
-- (turn.Unsure): never a call heard.
CREATE TABLE tool_call (
  agent_id    TEXT NOT NULL,
  session_id  TEXT NOT NULL,
  tool_use_id TEXT NOT NULL,
  started_at  TEXT NOT NULL,
  until       TEXT,
  approved    INTEGER NOT NULL DEFAULT 0 CHECK (approved IN (0, 1)),
  background  INTEGER NOT NULL DEFAULT 0 CHECK (background IN (0, 1)),
  subagent    TEXT NOT NULL DEFAULT '',
  fingerprint TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (agent_id, tool_use_id));
`},
}
