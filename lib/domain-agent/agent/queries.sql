-- Queries for the agent table. sqlc turns each into Go in internal/db.
--
-- Several queries below find a pane's latest agent: its open agent, or when
-- it has none (its task is stopped, or its harness quit), the agent that
-- left the pane last. An agent reopened in a pane keeps its old started_at,
-- so it is ordered by when it ended. The subquery is written out in each
-- query. domain-status's queries.sql has copies of it, which read agent's
-- table until the composer (stage 5). TestEveryLatestAgentSubqueryIsTheSame
-- checks that every copy, here and there, is the same: change them together.

-- name: CurrentAgent :one
SELECT id FROM agent WHERE pane_id = sqlc.arg(pane_id) AND ended_at IS NULL;

-- name: LatestAgentOfPane :one
SELECT l.id FROM agent l WHERE l.pane_id = sqlc.arg(pane_id)
ORDER BY l.ended_at IS NULL DESC, l.ended_at DESC, l.started_at DESC, l.rowid DESC LIMIT 1;

-- name: InsertAgent :exec
INSERT INTO agent (id, display_id, task_id, pane_id, harness, started_at) VALUES (?, ?, ?, ?, ?, ?);

-- name: EndPaneAgent :exec
UPDATE agent SET ended_at = sqlc.arg(ended_at)
WHERE pane_id = sqlc.arg(pane_id) AND ended_at IS NULL AND started_at <= sqlc.arg(started_by);

-- name: EndAgent :exec
UPDATE agent SET ended_at = sqlc.arg(ended_at) WHERE id = sqlc.arg(id);

-- name: ReopenAgent :exec
UPDATE agent SET pane_id = sqlc.arg(pane_id), task_id = sqlc.arg(task_id), ended_at = NULL WHERE id = sqlc.arg(id);

-- agent reads conversation's table until the composer exists (stage 5):
-- conversation sits above agent.
-- name: LastAgentOfConversation :one
SELECT a.id, a.ended_at IS NOT NULL AS ended FROM conversation c JOIN agent a ON a.id = c.agent_id
WHERE c.session_id = sqlc.arg(session_id) ORDER BY c.started_at DESC, c.rowid DESC LIMIT 1;

-- agent reads conversation's table until the composer exists (stage 5).
-- name: ConversationOfPane :one
SELECT session_id, transcript_path, name, recap, recap_at, last_prompt, last_reply
FROM conversation WHERE agent_id = (SELECT l.id FROM agent l WHERE l.pane_id = sqlc.arg(pane_id)
  ORDER BY l.ended_at IS NULL DESC, l.ended_at DESC, l.started_at DESC, l.rowid DESC LIMIT 1)
ORDER BY started_at DESC, rowid DESC LIMIT 1;

-- name: SetResume :exec
UPDATE agent SET resume_command = sqlc.arg(resume_command), resume_cwd = sqlc.arg(resume_cwd),
  owner_pid = sqlc.arg(owner_pid), owner_started = sqlc.arg(owner_started), restore_state = NULL
WHERE id = sqlc.arg(id);

-- name: CountResumes :one
SELECT COUNT(*) FROM agent a WHERE a.id = (SELECT l.id FROM agent l WHERE l.pane_id = sqlc.arg(pane_id)
  ORDER BY l.ended_at IS NULL DESC, l.ended_at DESC, l.started_at DESC, l.rowid DESC LIMIT 1)
  AND a.resume_command IS NOT NULL;

-- name: SetOpenResumeCwd :exec
UPDATE agent SET resume_cwd = sqlc.arg(resume_cwd)
WHERE pane_id = sqlc.arg(pane_id) AND ended_at IS NULL AND resume_command IS NOT NULL;

-- name: ResumeDirsOfTask :many
SELECT id, pane_id, resume_cwd FROM agent WHERE task_id = sqlc.arg(task_id) AND resume_cwd IS NOT NULL;

-- name: SetResumeCwd :exec
UPDATE agent SET resume_cwd = sqlc.arg(resume_cwd) WHERE id = sqlc.arg(id);

-- name: ClearResume :exec
UPDATE agent SET resume_command = NULL, resume_cwd = NULL, owner_pid = NULL, owner_started = NULL, restore_state = NULL
WHERE id = (SELECT l.id FROM agent l WHERE l.pane_id = sqlc.arg(pane_id)
  ORDER BY l.ended_at IS NULL DESC, l.ended_at DESC, l.started_at DESC, l.rowid DESC LIMIT 1);

-- name: DeclineResume :exec
UPDATE agent SET resume_command = NULL, resume_cwd = NULL, owner_pid = NULL, owner_started = NULL,
  restore_state = sqlc.arg(restore_state)
WHERE id = (SELECT l.id FROM agent l WHERE l.pane_id = sqlc.arg(pane_id)
  ORDER BY l.ended_at IS NULL DESC, l.ended_at DESC, l.started_at DESC, l.rowid DESC LIMIT 1);

-- name: CountDeclinedResumes :one
SELECT COUNT(*) FROM agent a WHERE a.id = (SELECT l.id FROM agent l WHERE l.pane_id = sqlc.arg(pane_id)
  ORDER BY l.ended_at IS NULL DESC, l.ended_at DESC, l.started_at DESC, l.rowid DESC LIMIT 1)
  AND a.resume_command IS NULL AND a.restore_state = sqlc.arg(restore_state);

-- name: MarkRestore :exec
UPDATE agent SET restore_state = sqlc.arg(restore_state), owner_pid = NULL, owner_started = NULL
WHERE id = (SELECT l.id FROM agent l WHERE l.pane_id = sqlc.arg(pane_id)
  ORDER BY l.ended_at IS NULL DESC, l.ended_at DESC, l.started_at DESC, l.rowid DESC LIMIT 1);

-- The three reads of a pane's resume record differ in their WHERE only, so
-- each is one static query. They read pane's table for the pane's place and
-- session until the composer exists (stage 5).
-- name: ResumeOfPane :many
SELECT p.id, p.session_id, p.tmux_pane, a.resume_command, a.resume_cwd, a.owner_pid, a.owner_started, a.restore_state
FROM pane p LEFT JOIN agent a ON a.id = (SELECT l.id FROM agent l WHERE l.pane_id = p.id
  ORDER BY l.ended_at IS NULL DESC, l.ended_at DESC, l.started_at DESC, l.rowid DESC LIMIT 1)
WHERE p.id = sqlc.arg(pane_id);

-- name: RecordedResumes :many
SELECT p.id, p.session_id, p.tmux_pane, a.resume_command, a.resume_cwd, a.owner_pid, a.owner_started, a.restore_state
FROM pane p LEFT JOIN agent a ON a.id = (SELECT l.id FROM agent l WHERE l.pane_id = p.id
  ORDER BY l.ended_at IS NULL DESC, l.ended_at DESC, l.started_at DESC, l.rowid DESC LIMIT 1)
WHERE a.resume_command IS NOT NULL AND p.tmux_pane IS NOT NULL;

-- name: SessionResumes :many
SELECT p.id, p.session_id, p.tmux_pane, a.resume_command, a.resume_cwd, a.owner_pid, a.owner_started, a.restore_state
FROM pane p LEFT JOIN agent a ON a.id = (SELECT l.id FROM agent l WHERE l.pane_id = p.id
  ORDER BY l.ended_at IS NULL DESC, l.ended_at DESC, l.started_at DESC, l.rowid DESC LIMIT 1)
WHERE a.resume_command IS NOT NULL AND p.session_id = sqlc.arg(session_id);

-- A pane's status is its open agent's, or for a setup window, which has no
-- agent, its latest setup run's, the newest run recorded in the pane. This
-- reads pane, agent, conversation, status and setup_run across their owners
-- until the composer replaces it in stage 5. The setup_pane rule is also
-- written in domain-status's Panes and Waiting: change them together.
-- name: ListedPanes :many
WITH setup_pane AS (
  SELECT pane_id, MAX(id) AS run_id FROM setup_run
  WHERE pane_id IS NOT NULL GROUP BY pane_id)
SELECT p.id, p.session_id, p.tmux_pane, p.window, COALESCE(a.harness, '') AS harness,
  s.status, s.reason, s.since, s.seen,
  c.session_id AS conversation_session_id, c.transcript_path, c.name, c.recap, c.recap_at, c.last_prompt, c.last_reply
FROM pane p
LEFT JOIN agent a ON a.id = (SELECT l.id FROM agent l WHERE l.pane_id = p.id
  ORDER BY l.ended_at IS NULL DESC, l.ended_at DESC, l.started_at DESC, l.rowid DESC LIMIT 1)
LEFT JOIN setup_pane sp ON sp.pane_id = p.id
JOIN status s ON CASE WHEN a.id IS NOT NULL AND a.ended_at IS NULL THEN s.agent_id = a.id
  ELSE s.setup_run_id = sp.run_id END
LEFT JOIN conversation c ON c.rowid = (SELECT rowid FROM conversation WHERE agent_id = a.id
  ORDER BY started_at DESC, rowid DESC LIMIT 1)
WHERE p.tmux_pane IS NOT NULL
ORDER BY p.rowid;

-- Regenerate: mise exec sqlc@1.31.1 -- sqlc generate (see README, SQL and sqlc)
