package sqlite

// migrations is the ordered schema history. Never edit or renumber an
// entry once it has shipped; add a new one.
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
-- reads it.
CREATE TABLE migrations (
  id         INTEGER PRIMARY KEY,
  name       TEXT NOT NULL,
  applied_at TEXT NOT NULL
);
INSERT INTO migrations (id, name, applied_at) SELECT id, name, applied_at FROM migration;
INSERT INTO migrations (id, name, applied_at)
  VALUES (999, 'newer-wisp-singular-tables', strftime('%Y-%m-%dT%H:%M:%SZ', 'now'));
`},
}
