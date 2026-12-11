-- Queries for the workflow_lock table. sqlc turns each into Go in internal/db.

-- A key another run holds is left as it is.
-- name: TakeLock :exec
INSERT INTO workflow_lock (key, run_id) VALUES (sqlc.arg(key), sqlc.arg(run_id))
ON CONFLICT (key) DO NOTHING;

-- name: LockHolder :one
SELECT run_id FROM workflow_lock WHERE key = sqlc.arg(key);

-- name: ReleaseLock :exec
DELETE FROM workflow_lock WHERE run_id = sqlc.arg(run_id);

-- Regenerate: mise exec sqlc@1.31.1 -- sqlc generate (see README, SQL and sqlc)
