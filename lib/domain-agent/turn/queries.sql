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
-- is when a call stops counting as in flight, and a call with no until
-- stays. Nothing records a tool call (7b.40 was dropped), so this deletes
-- nothing; the events chore runs it for a later attempt's rows.
-- name: ForgetCalls :execrows
DELETE FROM tool_call WHERE until IS NOT NULL AND until < CAST(sqlc.arg(before) AS TEXT);

-- Regenerate: mise exec sqlc@1.31.1 -- sqlc generate (see README, SQL and sqlc)
