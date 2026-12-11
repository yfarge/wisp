-- name: InsertTask :exec
INSERT INTO task (id, display_id, name, folder, created_at, parent_id) VALUES (?, ?, ?, ?, ?, ?);

-- A task's number is read from ports' table, port_block, until the composer
-- (stage 5). id and name are optional filters: with neither it reads every
-- task. Each is written col = narg before narg IS NULL, so sqlc types the
-- parameter from the column.
-- name: TasksWithNumber :many
SELECT id, name, folder, about, parent_id, done_reason, done_at,
  CAST(COALESCE((SELECT number FROM port_block WHERE port_block.task_id = task.id), 0) AS INTEGER) AS number
FROM task
WHERE (id = sqlc.narg(id) OR sqlc.narg(id) IS NULL)
  AND (name = sqlc.narg(name) OR sqlc.narg(name) IS NULL);

-- name: TaskExists :one
SELECT COUNT(*) FROM task WHERE id = sqlc.arg(id);

-- name: TaskParents :many
SELECT id, parent_id FROM task WHERE parent_id IS NOT NULL;

-- A NULL reason and time clear the done mark.
-- name: SetDone :execrows
UPDATE task SET done_reason = sqlc.arg(done_reason), done_at = sqlc.arg(done_at) WHERE id = sqlc.arg(id);

-- name: TaskNamed :one
SELECT id, folder FROM task WHERE name = sqlc.arg(name);

-- name: TaskNameTaken :one
SELECT COUNT(*) FROM task WHERE name = sqlc.arg(name) AND id != sqlc.arg(except_id);

-- name: TaskIDByDisplayID :one
SELECT id FROM task WHERE display_id = sqlc.arg(display_id);

-- name: Abouts :many
SELECT id, about FROM task WHERE about IS NOT NULL AND about != '';

-- name: SetAbout :exec
UPDATE task SET about = sqlc.arg(about) WHERE id = sqlc.arg(id);

-- name: RenameTask :exec
UPDATE task SET name = sqlc.arg(name), folder = sqlc.arg(folder) WHERE id = sqlc.arg(id);

-- name: MigrateTask :exec
UPDATE task SET name = sqlc.arg(name), folder = sqlc.arg(folder), migrate_finish = 1 WHERE id = sqlc.arg(id);

-- name: MigrateState :one
SELECT migrate_rebuild, migrate_finish, migrate_name FROM task WHERE id = sqlc.arg(id);

-- name: SetMigrateName :exec
UPDATE task SET migrate_name = sqlc.arg(migrate_name) WHERE id = sqlc.arg(id);

-- name: SetMigrateRebuild :exec
UPDATE task SET migrate_rebuild = 1 WHERE id = sqlc.arg(id);

-- name: FinishMigrate :exec
UPDATE task SET migrate_rebuild = 0, migrate_finish = 0, migrate_name = NULL WHERE id = sqlc.arg(id);

-- name: DeleteTask :execrows
DELETE FROM task WHERE id = sqlc.arg(id);

-- Queries for the task table. sqlc turns each into Go in internal/db; after
-- editing this file or schema.sql, run: mise exec -- sqlc generate.

-- Regenerate: mise exec sqlc@1.31.1 -- sqlc generate (see README, SQL and sqlc)
