-- Queries for the workflow_activity table. sqlc turns each into Go in
-- internal/db.

-- name: InsertActivity :exec
INSERT INTO workflow_activity (run_id, seq, name, kind, args, state, attempts, output, error, started_at, finished_at)
VALUES (sqlc.arg(run_id), sqlc.arg(seq), sqlc.arg(name), sqlc.arg(kind), sqlc.narg(args), sqlc.arg(state),
  sqlc.arg(attempts), sqlc.narg(output), sqlc.narg(error), sqlc.narg(started_at), sqlc.narg(finished_at));

-- name: ActivitiesOfRun :many
SELECT * FROM workflow_activity WHERE run_id = sqlc.arg(run_id) ORDER BY seq;

-- name: ActivitiesOfRuns :many
SELECT * FROM workflow_activity WHERE run_id IN (sqlc.slice(run_ids)) ORDER BY run_id, seq;

-- name: SetActivity :execrows
UPDATE workflow_activity SET state = sqlc.arg(state), attempts = sqlc.arg(attempts), output = sqlc.narg(output),
  error = sqlc.narg(error), started_at = sqlc.narg(started_at), finished_at = sqlc.narg(finished_at)
WHERE run_id = sqlc.arg(run_id) AND seq = sqlc.arg(seq);

-- Regenerate: mise exec sqlc@1.31.1 -- sqlc generate (see README, SQL and sqlc)
