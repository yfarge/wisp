-- name: AddMember :exec
INSERT INTO task_member (worktree_id, task_id) VALUES (?, ?);

-- name: RemoveMember :exec
DELETE FROM task_member WHERE worktree_id = sqlc.arg(worktree_id);

-- name: TaskOfWorktree :one
SELECT task_id FROM task_member WHERE worktree_id = sqlc.arg(worktree_id);

-- name: WorktreesOfTask :many
SELECT worktree_id FROM task_member WHERE task_id = sqlc.arg(task_id);

-- name: AllMembers :many
SELECT * FROM task_member;

-- Queries for the task_member table. sqlc turns each into Go in internal/db;
-- after editing this file or schema.sql, run: mise exec -- sqlc generate.

-- Regenerate: mise exec sqlc@1.31.1 -- sqlc generate (see README, SQL and sqlc)
