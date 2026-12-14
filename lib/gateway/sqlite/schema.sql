-- Generated from the migrations in schema.go by: go test ./lib/gateway/sqlite -run TestSchemaFileIsCurrent -update. Do not edit.

CREATE TABLE "agent" (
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
, token_hash TEXT);

CREATE TABLE conversation (
  agent_id TEXT NOT NULL REFERENCES agent(id) ON DELETE CASCADE, session_id TEXT NOT NULL,
  transcript_path TEXT, name TEXT, name_pending TEXT, name_set TEXT, name_checked_goal TEXT,
  last_prompt TEXT, last_reply TEXT, recap TEXT, recap_at TEXT, started_at TEXT NOT NULL,
  PRIMARY KEY (agent_id, session_id));

CREATE TABLE "event" (
  id            TEXT NOT NULL PRIMARY KEY CHECK (id GLOB 'qid::event:*'),
  seq           INTEGER NOT NULL UNIQUE, -- commit order
  type          TEXT NOT NULL,
  schema        INTEGER NOT NULL DEFAULT 1,
  partition_key TEXT NOT NULL DEFAULT '',
  payload       TEXT NOT NULL DEFAULT '{}',
  produced_at   TEXT NOT NULL,
  source        TEXT NOT NULL DEFAULT '{}'
);

CREATE TABLE event_consumer (
  consumer      TEXT NOT NULL PRIMARY KEY,
  last_event_id TEXT,
  last_seq      INTEGER NOT NULL DEFAULT 0,
  failing_since TEXT,
  error         TEXT
);

CREATE TABLE hook_inbox (
  id         TEXT NOT NULL PRIMARY KEY, -- the envelope's UUIDv7, not a qid
  harness    TEXT NOT NULL,
  applied_at TEXT NOT NULL
);

CREATE TABLE "pane" (
  id         TEXT PRIMARY KEY CHECK (id GLOB 'qid::pane:*'),  -- tmux option @ws_pane
  display_id TEXT NOT NULL UNIQUE CHECK (length(display_id) = 8),
  session_id TEXT NOT NULL REFERENCES session(id) ON DELETE CASCADE,
  tmux_pane  TEXT,                              -- %N while live
  window     TEXT,
  created_at TEXT NOT NULL
);

CREATE TABLE "pending_notification" (
  agent_id     TEXT UNIQUE REFERENCES agent(id) ON DELETE CASCADE,
  setup_run_id TEXT UNIQUE REFERENCES setup_run(id) ON DELETE CASCADE,
  pane_id      TEXT NOT NULL REFERENCES pane(id) ON DELETE CASCADE,
  status_since TEXT NOT NULL,   -- the status's since, as status.since holds it
  due_at       TEXT NOT NULL,
  CHECK ((agent_id IS NULL) <> (setup_run_id IS NULL)));

CREATE TABLE port_block (
  task_id     TEXT PRIMARY KEY,               -- no foreign key
  number      INTEGER NOT NULL UNIQUE,        -- WISP_NUMBER
  assigned_at TEXT NOT NULL);

CREATE TABLE session (
  id          TEXT PRIMARY KEY,               -- tmux option @ws_session
  key         TEXT NOT NULL UNIQUE,           -- the owning task's id; no foreign key
  tmux_name   TEXT NOT NULL UNIQUE,
  stopped     INTEGER NOT NULL DEFAULT 0,     -- ended while tmux was running
  last_window TEXT);

CREATE TABLE "setup_run" (                -- last 20 per worktree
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

CREATE TABLE snapshot (
  session_id TEXT PRIMARY KEY REFERENCES session(id) ON DELETE CASCADE,
  layout     TEXT NOT NULL,                   -- JSON: windows, layouts, panes
  taken_at   TEXT NOT NULL);

CREATE TABLE "status" (
  agent_id     TEXT UNIQUE REFERENCES agent(id) ON DELETE CASCADE,
  setup_run_id TEXT UNIQUE REFERENCES setup_run(id) ON DELETE CASCADE,
  status       TEXT NOT NULL,
  reason       TEXT,
  since        TEXT NOT NULL,
  seen         INTEGER NOT NULL DEFAULT 1,
  CHECK ((agent_id IS NULL) <> (setup_run_id IS NULL)));

CREATE TABLE "status_history" (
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

CREATE TABLE "task" (
  id              TEXT PRIMARY KEY CHECK (id GLOB 'qid::task:*'),
  display_id      TEXT NOT NULL UNIQUE CHECK (length(display_id) = 8),
  name            TEXT NOT NULL UNIQUE,         -- ENG-3794, or backend/feat for an old-layout record
  folder          TEXT NOT NULL,                -- the task folder, or an old-layout record's worktree
  about           TEXT,
  created_at      TEXT NOT NULL
, parent_id TEXT REFERENCES task(id) ON DELETE SET NULL, done_reason TEXT, done_at TEXT);

CREATE TABLE task_member (
  worktree_id TEXT PRIMARY KEY REFERENCES worktree(id),  -- a worktree is in one task
  task_id     TEXT NOT NULL REFERENCES task(id)
);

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

CREATE TABLE "worktree" (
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

CREATE UNIQUE INDEX agent_open_pane ON agent(pane_id) WHERE ended_at IS NULL;

CREATE INDEX agent_pane ON agent(pane_id, ended_at);

CREATE UNIQUE INDEX agent_token_hash ON agent(token_hash) WHERE token_hash IS NOT NULL;

CREATE INDEX conversation_session ON conversation(session_id);

CREATE INDEX event_partition ON event(partition_key, seq);

CREATE INDEX event_type ON event(type, seq);

CREATE INDEX pane_session ON pane(session_id);

CREATE INDEX pane_tmux_pane ON pane(tmux_pane);

CREATE INDEX pending_notification_due ON pending_notification(due_at);

CREATE INDEX setup_run_pane ON setup_run(pane_id, seq);

CREATE INDEX setup_run_worktree ON setup_run(worktree_id, seq);

CREATE INDEX status_history_agent ON status_history(agent_id, at);

CREATE INDEX status_history_at ON status_history(at);

CREATE INDEX status_history_pane ON status_history(pane_id, at);

CREATE INDEX task_member_task ON task_member(task_id);

CREATE INDEX task_parent ON task(parent_id);

CREATE UNIQUE INDEX workflow_run_unfinished_task ON workflow_run(task_id) WHERE ended_at IS NULL;

CREATE INDEX worktree_name ON worktree(name);

