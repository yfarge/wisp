-- Queries for the conversation table. sqlc turns each into Go in internal/db.

-- name: LatestSession :one
SELECT session_id FROM conversation WHERE agent_id = sqlc.arg(agent_id)
ORDER BY started_at DESC, rowid DESC LIMIT 1;

-- Each agent's newest conversation, ordered as LatestSession and
-- domain-agent's ConversationOfPane order them: started_at, then rowid.
-- name: LatestConversations :many
SELECT c.agent_id, c.session_id, c.transcript_path, c.name, c.recap, c.recap_at, c.last_prompt, c.last_reply
FROM conversation c
WHERE c.agent_id IN (sqlc.slice(ids))
  AND c.rowid = (SELECT n.rowid FROM conversation n WHERE n.agent_id = c.agent_id
    ORDER BY n.started_at DESC, n.rowid DESC LIMIT 1);

-- When the agent last entered any conversation; empty when it has none.
-- name: LatestStart :one
SELECT CAST(COALESCE(MAX(started_at), '') AS TEXT) FROM conversation WHERE agent_id = sqlc.arg(agent_id);

-- name: EnsureConversation :exec
INSERT INTO conversation (agent_id, session_id, started_at) VALUES (?, ?, ?)
ON CONFLICT (agent_id, session_id) DO NOTHING;

-- started_at is when the agent last entered the conversation: a
-- conversation it goes back to is its current one again, with nothing known.
-- name: EnterConversation :exec
INSERT INTO conversation (agent_id, session_id, started_at) VALUES (?, ?, ?)
ON CONFLICT (agent_id, session_id) DO UPDATE SET transcript_path = NULL, name = NULL,
  name_pending = NULL, name_set = NULL, name_checked_goal = NULL, last_prompt = NULL,
  last_reply = NULL, recap = NULL, recap_at = NULL, started_at = excluded.started_at;

-- Empty fields keep their old values.
-- name: SaveConversation :exec
UPDATE conversation SET
  transcript_path = COALESCE(sqlc.narg(transcript_path), transcript_path),
  name            = COALESCE(sqlc.narg(name), name),
  recap           = COALESCE(sqlc.narg(recap), recap),
  recap_at        = COALESCE(sqlc.narg(recap_at), recap_at),
  last_prompt     = COALESCE(sqlc.narg(last_prompt), last_prompt),
  last_reply      = COALESCE(sqlc.narg(last_reply), last_reply)
WHERE agent_id = sqlc.arg(agent_id) AND session_id = sqlc.arg(session_id);

-- The exchange and recap are replaced as given, empty ones clearing.
-- name: SaveTranscriptOf :exec
UPDATE conversation SET
  transcript_path = COALESCE(sqlc.narg(transcript_path), transcript_path),
  name            = COALESCE(sqlc.narg(name), name),
  recap = sqlc.arg(recap), recap_at = sqlc.arg(recap_at),
  last_prompt = sqlc.arg(last_prompt), last_reply = sqlc.arg(last_reply)
WHERE agent_id = sqlc.arg(agent_id) AND session_id = sqlc.arg(session_id);

-- name: TitlesOf :one
SELECT name_pending, name, name_checked_goal IS NOT NULL AS checked, name_checked_goal
FROM conversation WHERE agent_id = sqlc.arg(agent_id) AND session_id = sqlc.arg(session_id);

-- name: SetTitleChecked :exec
UPDATE conversation SET name_checked_goal = sqlc.arg(goal)
WHERE agent_id = sqlc.arg(agent_id) AND session_id = sqlc.arg(session_id);

-- name: SetTitleAsked :exec
UPDATE conversation SET name_pending = sqlc.arg(title)
WHERE agent_id = sqlc.arg(agent_id) AND session_id = sqlc.arg(session_id);

-- name: SetTitle :exec
UPDATE conversation SET name = sqlc.arg(title), name_set = sqlc.arg(title), name_pending = NULL
WHERE agent_id = sqlc.arg(agent_id) AND session_id = sqlc.arg(session_id);

-- conversation reads agent's table for the task of each agent: a join of two
-- folders of domain-agent.
-- name: TranscriptsOfTask :many
SELECT DISTINCT c.transcript_path FROM conversation c JOIN agent a ON a.id = c.agent_id
WHERE a.task_id = sqlc.arg(task_id) AND COALESCE(c.transcript_path, '') != '';

-- Regenerate: mise exec sqlc@1.31.1 -- sqlc generate (see README, SQL and sqlc)
