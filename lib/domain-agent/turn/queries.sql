-- Queries for hook_inbox, the ids of the hook envelopes wispd has applied.
-- sqlc turns each into Go in internal/db.

-- name: InInbox :one
SELECT EXISTS (SELECT 1 FROM hook_inbox WHERE id = sqlc.arg(id));

-- An envelope's id goes in with what it changed, in one transaction.
-- name: AddToInbox :exec
INSERT INTO hook_inbox (id, harness, applied_at) VALUES (sqlc.arg(id), sqlc.arg(harness), sqlc.arg(applied_at));

-- Regenerate: mise exec sqlc@1.31.1 -- sqlc generate (see README, SQL and sqlc)
