-- Queries for the event table. sqlc turns each into Go in internal/db.

-- name: InsertEvent :exec
INSERT INTO event (at, kind, task, task_id, repo, actor, actor_task, actor_pane, detail, run_id)
VALUES (sqlc.arg(at), sqlc.arg(kind), sqlc.arg(task), sqlc.narg(task_id), sqlc.narg(repo),
  sqlc.arg(actor), sqlc.narg(actor_task), sqlc.narg(actor_pane), sqlc.narg(detail), sqlc.narg(run_id));

-- A NULL kind, task, repo or task_id matches any.
-- name: FindEvents :many
SELECT at, kind, task, task_id, repo, actor, actor_task, actor_pane, detail, run_id FROM event
WHERE (kind = sqlc.narg(kind) OR sqlc.narg(kind) IS NULL)
  AND (task = sqlc.narg(task) OR sqlc.narg(task) IS NULL)
  AND (repo = sqlc.narg(repo) OR sqlc.narg(repo) IS NULL)
  AND (task_id = sqlc.narg(task_id) OR sqlc.narg(task_id) IS NULL)
ORDER BY at DESC, id DESC;

-- Regenerate: mise exec sqlc@1.31.1 -- sqlc generate (see README, SQL and sqlc)
