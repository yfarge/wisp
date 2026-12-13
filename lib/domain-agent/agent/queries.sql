-- Queries for the agent table. sqlc turns each into Go in internal/db.
--
-- Several queries below find a pane's latest agent: its open agent, or when
-- it has none (its task is stopped, or its harness quit), the agent that
-- left the pane last. An agent reopened in a pane keeps its old started_at,
-- so it is ordered by when it ended. The subquery is written out in each
-- query. domain-status's queries.sql has copies of it, which read agent's
-- table until stage 7: hooks read one pane at a time, and the status line
-- isn't an Item. TestEveryLatestAgentSubqueryIsTheSame checks that every
-- copy, here and there, is the same: change them together.

-- name: CurrentAgent :one
SELECT id FROM agent WHERE pane_id = sqlc.arg(pane_id) AND ended_at IS NULL;

-- name: LatestAgentOfPane :one
SELECT l.id FROM agent l WHERE l.pane_id = sqlc.arg(pane_id)
ORDER BY l.ended_at IS NULL DESC, l.ended_at DESC, l.started_at DESC, l.rowid DESC LIMIT 1;

-- name: AgentStartedAt :one
SELECT started_at FROM agent WHERE id = sqlc.arg(id);

-- The newest end of a pane's agents, empty when none has ended.
-- name: LastEndOfPane :one
SELECT CAST(COALESCE(MAX(ended_at), '') AS TEXT) FROM agent WHERE pane_id = sqlc.arg(pane_id);

-- name: InsertAgent :exec
INSERT INTO agent (id, display_id, task_id, pane_id, harness, started_at) VALUES (?, ?, ?, ?, ?, ?);

-- name: EndPaneAgent :exec
UPDATE agent SET ended_at = sqlc.arg(ended_at)
WHERE pane_id = sqlc.arg(pane_id) AND ended_at IS NULL AND started_at <= sqlc.arg(started_by);

-- name: EndAgent :exec
UPDATE agent SET ended_at = sqlc.arg(ended_at) WHERE id = sqlc.arg(id);

-- A reopened agent holds no token: the one it held before it ended stays
-- dead. wisp gives it a new one.
-- name: ReopenAgent :exec
UPDATE agent SET pane_id = sqlc.arg(pane_id), task_id = sqlc.arg(task_id), ended_at = NULL, token_hash = NULL
WHERE id = sqlc.arg(id);

-- agent reads conversation's table: a join of two folders of domain-agent.
-- conversation sits above agent.
-- name: LastAgentOfConversation :one
SELECT a.id, a.ended_at IS NOT NULL AS ended FROM conversation c JOIN agent a ON a.id = c.agent_id
WHERE c.session_id = sqlc.arg(session_id) ORDER BY c.started_at DESC, c.rowid DESC LIMIT 1;

-- agent reads conversation's table: a join of two folders of domain-agent.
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
-- session until stage 7: restore reads its own records.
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

-- name: AgentByID :one
SELECT id, task_id, pane_id, harness, ended_at IS NULL AS open, token_hash FROM agent WHERE id = sqlc.arg(id);

-- name: SetTokenHash :execrows
UPDATE agent SET token_hash = sqlc.arg(token_hash) WHERE id = sqlc.arg(id);

-- name: SetFirstTokenHash :execrows
UPDATE agent SET token_hash = sqlc.arg(token_hash)
WHERE id = sqlc.arg(id) AND ended_at IS NULL AND token_hash IS NULL;

-- Regenerate: mise exec sqlc@1.31.1 -- sqlc generate (see README, SQL and sqlc)
