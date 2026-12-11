-- name: ListWorktrees :many
SELECT * FROM worktree ORDER BY repo_name, name;

-- name: WorktreesNamed :many
SELECT * FROM worktree WHERE name = sqlc.arg(name) ORDER BY repo_name, name;

-- name: WorktreesByID :many
SELECT * FROM worktree WHERE id IN (sqlc.slice(ids)) ORDER BY repo_name, name;

-- name: WorktreeInRepoNamed :one
SELECT * FROM worktree WHERE repo_name = sqlc.arg(repo_name) AND name = sqlc.arg(name);

-- name: WorktreeRecorded :one
SELECT EXISTS (SELECT 1 FROM worktree WHERE repo = sqlc.arg(repo) AND name = sqlc.arg(name));

-- name: WorktreeNameTaken :one
SELECT EXISTS (
  SELECT 1 FROM worktree
  WHERE ((repo = sqlc.arg(repo) AND repo != '') OR repo_name = sqlc.arg(repo_name))
    AND name = sqlc.arg(name) AND id != sqlc.arg(except_id));

-- name: RepoRecorded :one
SELECT EXISTS (SELECT 1 FROM worktree WHERE repo_name = sqlc.arg(repo_name));

-- name: WorktreeIDByDisplayID :one
SELECT id FROM worktree WHERE display_id = sqlc.arg(display_id);

-- name: InsertWorktree :exec
INSERT INTO worktree
  (id, display_id, repo, repo_name, name, path, archived, adopted, missing, created_at, added_by)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: DeleteWorktree :exec
DELETE FROM worktree WHERE id = sqlc.arg(id);

-- name: SetWorktreePlace :exec
UPDATE worktree SET name = sqlc.arg(name), path = sqlc.arg(path) WHERE id = sqlc.arg(id);

-- name: SetWorktreesArchived :exec
UPDATE worktree SET archived = sqlc.arg(archived) WHERE id IN (sqlc.slice(ids));

-- name: TouchWorktrees :exec
UPDATE worktree SET last_activity_at = sqlc.arg(at)
WHERE id IN (sqlc.slice(ids)) AND (last_activity_at IS NULL OR last_activity_at < sqlc.arg(at));

-- Queries for the worktree table. sqlc turns each into Go in internal/db;
-- after editing this file or schema.sql, run: mise exec -- sqlc generate.
--
-- Rule for a query with sqlc.slice: write every sqlc.arg before the first
-- sqlc.slice. sqlc 1.31.1 numbers a ? after a slice as if the slice were one
-- value, so an arg written after the list binds to the wrong parameter once
-- the list has two or more ids. An arg used twice (TouchWorktrees' at) is
-- numbered ?N and is safe, but only when its first use is before the slice.

-- Regenerate: mise exec sqlc@1.31.1 -- sqlc generate (see README, SQL and sqlc)
