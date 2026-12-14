-- Queries for hook_inbox, the ids of the hook envelopes wispd has applied.
-- sqlc turns each into Go in internal/db.

-- name: InInbox :one
SELECT EXISTS (SELECT 1 FROM hook_inbox WHERE id = sqlc.arg(id));

-- An envelope's id goes in with what it changed, in one transaction. A
-- second copy inserts nothing: it was applied.
-- name: AddToInbox :execrows
INSERT INTO hook_inbox (id, harness, applied_at) VALUES (sqlc.arg(id), sqlc.arg(harness), sqlc.arg(applied_at))
ON CONFLICT (id) DO NOTHING;

-- The ids applied before `before`: an envelope that old is dropped
-- unapplied, so its id tells no copy apart.
-- name: ForgetInbox :execrows
DELETE FROM hook_inbox WHERE applied_at < sqlc.arg(before);

-- The tool calls whose end, or whose timeout, came before `before`: until
-- is when a call stops counting as in flight. A call with no until (a
-- background call's, until its agent ends) stays, and so does each agent's
-- latest end, which CallsInFlight's since reads. Every call of an agent
-- that ended, or has no row, goes: nothing reads them.
-- name: ForgetCalls :execrows
DELETE FROM tool_call
WHERE agent_id NOT IN (SELECT id FROM agent WHERE ended_at IS NULL)
  OR (until IS NOT NULL AND until < CAST(sqlc.arg(before) AS TEXT)
    AND until < (SELECT MAX(k.until) FROM tool_call k WHERE k.agent_id = tool_call.agent_id));

-- The calls in flight (calls.go): a row is a tool call wispd heard the
-- PreToolUse of. until is when it stops counting as in flight: its
-- timeout, or its end once it ended. A background call's is NULL until its
-- agent ends. A row with no session is wispd's mark that it may have
-- missed a call (Unsure).

-- A copy replayed from the spool changes nothing, except that a background
-- call's mark is kept whatever came first: a PostToolUse that says the
-- call went to the background inserts it too.
-- name: BeginCall :exec
INSERT INTO tool_call (agent_id, session_id, tool_use_id, started_at, until, background, subagent, fingerprint)
VALUES (sqlc.arg(agent_id), sqlc.arg(session_id), sqlc.arg(tool_use_id), sqlc.arg(started_at), sqlc.narg(until),
  sqlc.arg(background), sqlc.arg(subagent), sqlc.arg(fingerprint))
ON CONFLICT (agent_id, tool_use_id) DO UPDATE SET background = 1, until = NULL
WHERE excluded.background = 1;

-- A call ends at its end, or earlier when it ended earlier. A background
-- call's mark stays: its job runs on.
-- name: EndCall :exec
UPDATE tool_call SET until = MIN(until, CAST(sqlc.arg(at) AS TEXT))
WHERE agent_id = sqlc.arg(agent_id) AND tool_use_id = sqlc.arg(tool_use_id) AND background = 0;

-- The conversation's calls in flight at `at`, of the subagent, whose
-- fingerprint is the prompt's, at most two: a prompt approves only the
-- one.
-- name: MatchingInFlight :many
SELECT tool_use_id FROM tool_call
WHERE agent_id = sqlc.arg(agent_id) AND session_id = sqlc.arg(session_id) AND session_id <> ''
  AND subagent = sqlc.arg(subagent) AND fingerprint = sqlc.arg(fingerprint) AND fingerprint <> ''
  AND started_at <= CAST(sqlc.arg(at) AS TEXT) AND (until IS NULL OR until > CAST(sqlc.arg(at) AS TEXT))
ORDER BY tool_use_id LIMIT 2;

-- name: ApproveCall :exec
UPDATE tool_call SET approved = 1 WHERE agent_id = sqlc.arg(agent_id) AND tool_use_id = sqlc.arg(tool_use_id);

-- A turn's end ends the conversation's own calls that began by then, and
-- wispd's marks that it may have missed one: not a background call's mark,
-- nor a subagent's call, which may run on.
-- name: StopCalls :exec
UPDATE tool_call SET until = MIN(until, CAST(sqlc.arg(at) AS TEXT))
WHERE agent_id = sqlc.arg(agent_id) AND (session_id = sqlc.arg(session_id) OR session_id = '')
  AND background = 0 AND subagent = '' AND started_at <= CAST(sqlc.arg(at) AS TEXT);

-- name: ForgetEndedCalls :exec
DELETE FROM tool_call WHERE agent_id = sqlc.arg(agent_id) AND until IS NOT NULL AND until <= CAST(sqlc.arg(at) AS TEXT);

-- What is left after ForgetEndedCalls is in flight: kept as background,
-- never to time out into something seen.
-- name: KeepCallsInFlight :exec
UPDATE tool_call SET background = 1, until = NULL WHERE agent_id = sqlc.arg(agent_id);

-- name: ForgetAgentCalls :exec
DELETE FROM tool_call WHERE agent_id = sqlc.arg(agent_id);

-- wispd's mark that it may have missed a call of each open agent: a call
-- in flight with no session, which no prompt approves and Stop ends.
-- name: UnsureAll :exec
INSERT INTO tool_call (agent_id, session_id, tool_use_id, started_at, until)
SELECT id, '', CAST(sqlc.arg(tool_use_id) AS TEXT), CAST(sqlc.arg(started_at) AS TEXT), CAST(sqlc.arg(until) AS TEXT)
FROM agent WHERE ended_at IS NULL
ON CONFLICT (agent_id, tool_use_id) DO NOTHING;

-- The mark for one agent, whose router call wispd couldn't read.
-- name: Unsure :exec
INSERT INTO tool_call (agent_id, session_id, tool_use_id, started_at, until)
VALUES (sqlc.arg(agent_id), '', sqlc.arg(tool_use_id), sqlc.arg(started_at), CAST(sqlc.arg(until) AS TEXT))
ON CONFLICT (agent_id, tool_use_id) DO NOTHING;

-- A call is heard when it has a session: wispd's marks aren't.
-- name: CallsInFlight :one
SELECT CAST(COALESCE(SUM(session_id <> ''), 0) AS INTEGER) AS seen,
  CAST(COALESCE(SUM(until IS NULL OR until > CAST(sqlc.arg(now) AS TEXT)), 0) AS INTEGER) AS calls,
  CAST(COALESCE(SUM((until IS NULL OR until > CAST(sqlc.arg(now) AS TEXT)) AND approved = 0), 0) AS INTEGER) AS unapproved,
  CAST(COALESCE(SUM(until IS NULL AND background = 1), 0) AS INTEGER) AS background,
  CAST(COALESCE(MAX(started_at), '') AS TEXT) AS last_start,
  CAST(COALESCE(MAX(CASE WHEN until <= CAST(sqlc.arg(now) AS TEXT) THEN until END), '') AS TEXT) AS last_end
FROM tool_call WHERE agent_id = sqlc.arg(agent_id);

-- Regenerate: mise exec sqlc@1.31.1 -- sqlc generate (see README, SQL and sqlc)
