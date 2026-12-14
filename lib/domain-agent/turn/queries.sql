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
-- background call's, until SessionEnd) stays.
-- name: ForgetCalls :execrows
DELETE FROM tool_call WHERE until IS NOT NULL AND until < CAST(sqlc.arg(before) AS TEXT);

-- The calls in flight (calls.go): a row is a Bash call wispd heard the
-- PreToolUse of. until is when it stops counting as in flight: its
-- timeout, or its end once it ended. A background call's is NULL until its
-- agent ends.

-- A copy replayed from the spool changes nothing, except that a background
-- call's mark is kept whatever came first.
-- name: BeginCall :exec
INSERT INTO tool_call (agent_id, session_id, tool_use_id, started_at, until, background, subagent)
VALUES (sqlc.arg(agent_id), sqlc.arg(session_id), sqlc.arg(tool_use_id), sqlc.arg(started_at), sqlc.narg(until),
  sqlc.arg(background), sqlc.arg(subagent))
ON CONFLICT (agent_id, tool_use_id) DO UPDATE SET background = 1, until = NULL
WHERE excluded.background = 1;

-- A call ends at its end, or earlier when it ended earlier. A background
-- call's mark stays: its job runs on.
-- name: EndCall :exec
UPDATE tool_call SET until = MIN(until, CAST(sqlc.arg(at) AS TEXT))
WHERE agent_id = sqlc.arg(agent_id) AND tool_use_id = sqlc.arg(tool_use_id) AND background = 0;

-- The conversation's unapproved calls in flight at `at`, at most two: a
-- prompt approves only the one.
-- name: UnapprovedInFlight :many
SELECT tool_use_id FROM tool_call
WHERE agent_id = sqlc.arg(agent_id) AND session_id = sqlc.arg(session_id) AND approved = 0
  AND started_at <= CAST(sqlc.arg(at) AS TEXT) AND (until IS NULL OR until > CAST(sqlc.arg(at) AS TEXT))
ORDER BY tool_use_id LIMIT 2;

-- name: ApproveCall :exec
UPDATE tool_call SET approved = 1 WHERE agent_id = sqlc.arg(agent_id) AND tool_use_id = sqlc.arg(tool_use_id);

-- A turn's end ends the conversation's own calls that began by then: not a
-- background call's mark, nor a subagent's call, which may run on.
-- name: StopCalls :exec
UPDATE tool_call SET until = MIN(until, CAST(sqlc.arg(at) AS TEXT))
WHERE agent_id = sqlc.arg(agent_id) AND session_id = sqlc.arg(session_id) AND background = 0 AND subagent = 0
  AND started_at <= CAST(sqlc.arg(at) AS TEXT);

-- name: ForgetEndedCalls :exec
DELETE FROM tool_call WHERE agent_id = sqlc.arg(agent_id) AND until IS NOT NULL AND until <= CAST(sqlc.arg(at) AS TEXT);

-- What is left after ForgetEndedCalls is in flight: kept as background,
-- never to time out into something seen.
-- name: KeepCallsInFlight :exec
UPDATE tool_call SET background = 1, until = NULL WHERE agent_id = sqlc.arg(agent_id);

-- name: ForgetAgentCalls :exec
DELETE FROM tool_call WHERE agent_id = sqlc.arg(agent_id);

-- name: CallsInFlight :one
SELECT CAST(COUNT(*) AS INTEGER) AS seen,
  CAST(COALESCE(SUM(until IS NULL OR until > CAST(sqlc.arg(now) AS TEXT)), 0) AS INTEGER) AS calls,
  CAST(COALESCE(SUM((until IS NULL OR until > CAST(sqlc.arg(now) AS TEXT)) AND approved = 0), 0) AS INTEGER) AS unapproved,
  CAST(COALESCE(SUM(until IS NULL AND background = 1), 0) AS INTEGER) AS background
FROM tool_call WHERE agent_id = sqlc.arg(agent_id);

-- Regenerate: mise exec sqlc@1.31.1 -- sqlc generate (see README, SQL and sqlc)
