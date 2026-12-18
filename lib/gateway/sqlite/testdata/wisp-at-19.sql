-- An empty wisp.db at migration 19, dumped with sqlite3's .dump. Migrations
-- 1 to 19 never change, so neither does this. Tests load it for a database
-- behind this build, as one from before migration 20 is.
PRAGMA foreign_keys=OFF;
BEGIN TRANSACTION;
CREATE TABLE migration (
			id         INTEGER PRIMARY KEY,
			name       TEXT NOT NULL,
			applied_at TEXT NOT NULL
		);
INSERT INTO migration VALUES(1,'initial','2026-12-12T20:09:02.648136000Z');
INSERT INTO migration VALUES(2,'tasks-and-worktrees','2026-12-12T20:09:02.652995000Z');
INSERT INTO migration VALUES(3,'events','2026-12-12T20:09:02.653804000Z');
INSERT INTO migration VALUES(4,'task-about','2026-12-12T20:09:02.654385000Z');
INSERT INTO migration VALUES(5,'migrate-progress','2026-12-12T20:09:02.655320000Z');
INSERT INTO migration VALUES(6,'setup-runs-worktree','2026-12-12T20:09:02.656601000Z');
INSERT INTO migration VALUES(7,'conversation-titles','2026-12-12T20:09:02.657199000Z');
INSERT INTO migration VALUES(8,'conversation-title-reminders','2026-12-12T20:09:02.657635000Z');
INSERT INTO migration VALUES(9,'singular-table-names','2026-12-12T20:09:02.660552000Z');
INSERT INTO migration VALUES(10,'agent-conversation-status','2026-12-12T20:09:02.661359000Z');
INSERT INTO migration VALUES(11,'pane-columns-moved','2026-12-12T20:09:02.662950000Z');
INSERT INTO migration VALUES(12,'session-snapshot-port-block','2026-12-12T20:09:02.664142000Z');
INSERT INTO migration VALUES(13,'task-pane-columns-moved','2026-12-12T20:09:02.666182000Z');
INSERT INTO migration VALUES(14,'task-member','2026-12-12T20:09:02.666635000Z');
INSERT INTO migration VALUES(15,'worktree-task-moved','2026-12-12T20:09:02.667626000Z');
INSERT INTO migration VALUES(16,'qids','2026-12-12T20:09:02.671361000Z');
INSERT INTO migration VALUES(17,'parent-done-added-by','2026-12-12T20:09:02.673282000Z');
INSERT INTO migration VALUES(18,'pending-notification','2026-12-12T20:09:02.673684000Z');
INSERT INTO migration VALUES(19,'workflow','2026-12-12T20:09:02.674508000Z');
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
, run_id TEXT);
CREATE TABLE migrations (
  id         INTEGER PRIMARY KEY,
  name       TEXT NOT NULL,
  applied_at TEXT NOT NULL
);
INSERT INTO migrations VALUES(1,'initial','2026-12-12T20:09:02.648136000Z');
INSERT INTO migrations VALUES(2,'tasks-and-worktrees','2026-12-12T20:09:02.652995000Z');
INSERT INTO migrations VALUES(3,'events','2026-12-12T20:09:02.653804000Z');
INSERT INTO migrations VALUES(4,'task-about','2026-12-12T20:09:02.654385000Z');
INSERT INTO migrations VALUES(5,'migrate-progress','2026-12-12T20:09:02.655320000Z');
INSERT INTO migrations VALUES(6,'setup-runs-worktree','2026-12-12T20:09:02.656601000Z');
INSERT INTO migrations VALUES(7,'conversation-titles','2026-12-12T20:09:02.657199000Z');
INSERT INTO migrations VALUES(8,'conversation-title-reminders','2026-12-12T20:09:02.657635000Z');
INSERT INTO migrations VALUES(999,'newer-wisp-singular-tables','2026-12-12T20:09:02Z');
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
CREATE TABLE task_member (
  worktree_id TEXT PRIMARY KEY REFERENCES worktree(id),  -- a worktree is in one task
  task_id     TEXT NOT NULL REFERENCES task(id)
);
CREATE TABLE IF NOT EXISTS "task" (
  id              TEXT PRIMARY KEY CHECK (id GLOB 'qid::task:*'),
  display_id      TEXT NOT NULL UNIQUE CHECK (length(display_id) = 8),
  name            TEXT NOT NULL UNIQUE,         -- split-billing, or backend/feat for an old-layout record
  folder          TEXT NOT NULL,                -- the task folder, or an old-layout record's worktree
  about           TEXT,
  migrate_rebuild INTEGER NOT NULL DEFAULT 0,
  migrate_finish  INTEGER NOT NULL DEFAULT 0,
  migrate_name    TEXT,
  created_at      TEXT NOT NULL
, parent_id TEXT REFERENCES task(id) ON DELETE SET NULL, done_reason TEXT, done_at TEXT);
CREATE TABLE IF NOT EXISTS "worktree" (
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
  last_activity_at TEXT, added_by TEXT,
  UNIQUE (repo, name)
);
CREATE TABLE IF NOT EXISTS "pane" (
  id         TEXT PRIMARY KEY CHECK (id GLOB 'qid::pane:*'),  -- tmux option @ws_pane
  display_id TEXT NOT NULL UNIQUE CHECK (length(display_id) = 8),
  session_id TEXT NOT NULL REFERENCES session(id) ON DELETE CASCADE,
  tmux_pane  TEXT,                              -- %N while live
  window     TEXT,
  created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS "agent" (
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
CREATE TABLE pending_notification (
  agent_id     TEXT UNIQUE REFERENCES agent(id) ON DELETE CASCADE,
  setup_run_id INTEGER UNIQUE REFERENCES setup_run(id) ON DELETE CASCADE,
  pane_id      TEXT NOT NULL REFERENCES pane(id) ON DELETE CASCADE,
  status_since TEXT NOT NULL,   -- the status's since, as status.since holds it
  due_at       TEXT NOT NULL,
  CHECK ((agent_id IS NULL) <> (setup_run_id IS NULL)));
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
CREATE TABLE workflow_lock (
  key    TEXT PRIMARY KEY,
  run_id TEXT NOT NULL UNIQUE REFERENCES workflow_run(id) ON DELETE CASCADE);
CREATE INDEX events_task ON "event"(task, at);
CREATE INDEX events_kind ON "event"(kind, at);
CREATE INDEX setup_runs_worktree ON "setup_run"(worktree_id, started_at);
CREATE INDEX status_history_at ON status_history(at);
CREATE INDEX status_history_agent ON status_history(agent_id, at);
CREATE INDEX status_history_pane ON status_history(pane_id, at);
CREATE INDEX conversation_session ON conversation(session_id);
CREATE INDEX task_member_task ON task_member(task_id);
CREATE INDEX worktree_name ON worktree(name);
CREATE INDEX pane_session ON pane(session_id);
CREATE UNIQUE INDEX agent_open_pane ON agent(pane_id) WHERE ended_at IS NULL;
CREATE INDEX agent_pane ON agent(pane_id, ended_at);
CREATE INDEX task_parent ON task(parent_id);
CREATE INDEX pane_tmux_pane ON pane(tmux_pane);
CREATE INDEX pending_notification_due ON pending_notification(due_at);
CREATE UNIQUE INDEX workflow_run_unfinished_task ON workflow_run(task_id) WHERE ended_at IS NULL;
COMMIT;
