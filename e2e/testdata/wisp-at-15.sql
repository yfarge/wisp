-- An empty wisp.db at migration 15, dumped with sqlite3's .dump. Migrations
-- 1 to 15 never change, so neither does this. Tests load it to record rows
-- as a build from before migration 16 did.
PRAGMA foreign_keys=OFF;
BEGIN TRANSACTION;
CREATE TABLE migration (
			id         INTEGER PRIMARY KEY,
			name       TEXT NOT NULL,
			applied_at TEXT NOT NULL
		);
INSERT INTO migration VALUES(1,'initial','2026-12-10T23:26:10.934653000Z');
INSERT INTO migration VALUES(2,'tasks-and-worktrees','2026-12-10T23:26:10.936199000Z');
INSERT INTO migration VALUES(3,'events','2026-12-10T23:26:10.936464000Z');
INSERT INTO migration VALUES(4,'task-about','2026-12-10T23:26:10.936670000Z');
INSERT INTO migration VALUES(5,'migrate-progress','2026-12-10T23:26:10.936997000Z');
INSERT INTO migration VALUES(6,'setup-runs-worktree','2026-12-10T23:26:10.937523000Z');
INSERT INTO migration VALUES(7,'conversation-titles','2026-12-10T23:26:10.937792000Z');
INSERT INTO migration VALUES(8,'conversation-title-reminders','2026-12-10T23:26:10.937958000Z');
INSERT INTO migration VALUES(9,'singular-table-names','2026-12-10T23:26:10.939238000Z');
INSERT INTO migration VALUES(10,'agent-conversation-status','2026-12-10T23:26:10.939623000Z');
INSERT INTO migration VALUES(11,'pane-columns-moved','2026-12-10T23:26:10.940392000Z');
INSERT INTO migration VALUES(12,'session-snapshot-port-block','2026-12-10T23:26:10.940923000Z');
INSERT INTO migration VALUES(13,'task-pane-columns-moved','2026-12-10T23:26:10.941992000Z');
INSERT INTO migration VALUES(14,'task-member','2026-12-10T23:26:10.942223000Z');
INSERT INTO migration VALUES(15,'worktree-task-moved','2026-12-10T23:26:10.942774000Z');
CREATE TABLE IF NOT EXISTS "setup_run" (                   -- last 20 per workspace
  id              INTEGER PRIMARY KEY,
  worktree_id    TEXT NOT NULL REFERENCES "worktree"(id) ON DELETE CASCADE,
  started_at      TEXT NOT NULL,
  finished_at     TEXT,
  exit_code       INTEGER,
  log_path        TEXT NOT NULL,
  lockfile_hashes TEXT                      -- JSON, on success
, pane_id TEXT);
CREATE TABLE IF NOT EXISTS "event" (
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
CREATE TABLE migrations (
  id         INTEGER PRIMARY KEY,
  name       TEXT NOT NULL,
  applied_at TEXT NOT NULL
);
INSERT INTO migrations VALUES(1,'initial','2026-12-10T23:26:10.934653000Z');
INSERT INTO migrations VALUES(2,'tasks-and-worktrees','2026-12-10T23:26:10.936199000Z');
INSERT INTO migrations VALUES(3,'events','2026-12-10T23:26:10.936464000Z');
INSERT INTO migrations VALUES(4,'task-about','2026-12-10T23:26:10.936670000Z');
INSERT INTO migrations VALUES(5,'migrate-progress','2026-12-10T23:26:10.936997000Z');
INSERT INTO migrations VALUES(6,'setup-runs-worktree','2026-12-10T23:26:10.937523000Z');
INSERT INTO migrations VALUES(7,'conversation-titles','2026-12-10T23:26:10.937792000Z');
INSERT INTO migrations VALUES(8,'conversation-title-reminders','2026-12-10T23:26:10.937958000Z');
INSERT INTO migrations VALUES(999,'newer-wisp-singular-tables','2026-12-10T23:26:10Z');
CREATE TABLE agent (
  id TEXT PRIMARY KEY, task_id TEXT NOT NULL REFERENCES task(id) ON DELETE CASCADE,
  pane_id TEXT REFERENCES pane(id) ON DELETE SET NULL, harness TEXT NOT NULL,
  owner_pid INTEGER, owner_started TEXT, resume_command TEXT, resume_cwd TEXT,
  restore_state TEXT, started_at TEXT NOT NULL, ended_at TEXT);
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
CREATE TABLE IF NOT EXISTS "task" (
  id              TEXT PRIMARY KEY,
  name            TEXT NOT NULL UNIQUE,         -- split-billing, or backend/feat for an old-layout record
  folder          TEXT NOT NULL,                -- the task folder, or an old-layout record's worktree
  about           TEXT,
  migrate_rebuild INTEGER NOT NULL DEFAULT 0,
  migrate_finish  INTEGER NOT NULL DEFAULT 0,
  migrate_name    TEXT,
  created_at      TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS "pane" (
  id         TEXT PRIMARY KEY,                  -- tmux option @ws_pane
  session_id TEXT NOT NULL REFERENCES session(id) ON DELETE CASCADE,
  tmux_pane  TEXT,                              -- %N while live
  window     TEXT,
  created_at TEXT NOT NULL
);
CREATE TABLE task_member (
  worktree_id TEXT PRIMARY KEY REFERENCES worktree(id),  -- a worktree is in one task
  task_id     TEXT NOT NULL REFERENCES task(id)
);
CREATE TABLE IF NOT EXISTS "worktree" (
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
CREATE INDEX events_task ON "event"(task, at);
CREATE INDEX events_kind ON "event"(kind, at);
CREATE INDEX setup_runs_worktree ON "setup_run"(worktree_id, started_at);
CREATE UNIQUE INDEX agent_open_pane ON agent(pane_id) WHERE ended_at IS NULL;
CREATE INDEX status_history_at ON status_history(at);
CREATE INDEX status_history_agent ON status_history(agent_id, at);
CREATE INDEX status_history_pane ON status_history(pane_id, at);
CREATE INDEX agent_pane ON agent(pane_id, ended_at);
CREATE INDEX conversation_session ON conversation(session_id);
CREATE INDEX pane_session ON pane(session_id);
CREATE INDEX task_member_task ON task_member(task_id);
CREATE INDEX worktree_name ON worktree(name);
COMMIT;
