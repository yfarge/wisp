-- WHERE true: SQLite needs a WHERE on an INSERT ... SELECT that has an upsert
-- clause.
-- name: TakePortBlock :execrows
INSERT INTO port_block (task_id, number, assigned_at)
SELECT sqlc.arg(task_id), (
  SELECT MIN(n) FROM (SELECT 1 AS n UNION ALL SELECT number + 1 FROM port_block)
  WHERE n NOT IN (SELECT number FROM port_block)), sqlc.arg(assigned_at)
WHERE true
ON CONFLICT(task_id) DO NOTHING;

-- name: PortBlockNumber :one
SELECT number FROM port_block WHERE task_id = sqlc.arg(task_id);

-- name: PortBlockNumbers :many
SELECT task_id, number FROM port_block;

-- name: FreePortBlock :exec
DELETE FROM port_block WHERE task_id = sqlc.arg(task_id);

-- Regenerate: mise exec sqlc@1.31.1 -- sqlc generate (see README, SQL and sqlc)
