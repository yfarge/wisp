-- name: BeginRun :execlastid
INSERT INTO setup_run (worktree_id, started_at, log_path) VALUES (?, ?, ?);

-- name: SetRunPane :exec
UPDATE setup_run SET pane_id = sqlc.arg(pane_id) WHERE id = sqlc.arg(id);

-- name: FinishRun :exec
UPDATE setup_run SET finished_at = ?, exit_code = ?, lockfile_hashes = ? WHERE id = ?;

-- name: GetRun :one
SELECT * FROM setup_run WHERE id = sqlc.arg(id);

-- name: LatestRun :one
SELECT * FROM setup_run WHERE worktree_id = sqlc.arg(worktree_id) ORDER BY id DESC LIMIT 1;

-- name: LatestSuccessfulRun :one
SELECT * FROM setup_run WHERE worktree_id = sqlc.arg(worktree_id) AND exit_code = 0 ORDER BY id DESC LIMIT 1;

-- The newest run recorded in a pane: the latest started_at, then the higher id.
-- name: LatestRunInPane :one
SELECT * FROM setup_run WHERE pane_id = sqlc.arg(pane_id) ORDER BY started_at DESC, id DESC LIMIT 1;

-- name: RunsPastKeep :many
SELECT id, log_path FROM setup_run WHERE worktree_id = sqlc.arg(worktree_id) ORDER BY id DESC LIMIT -1 OFFSET sqlc.arg(keep);

-- name: DeleteRun :exec
DELETE FROM setup_run WHERE id = sqlc.arg(id);

-- name: DeleteRunsOf :exec
DELETE FROM setup_run WHERE worktree_id = sqlc.arg(worktree_id);

-- name: LogPathsOf :many
SELECT log_path FROM setup_run WHERE worktree_id = sqlc.arg(worktree_id);
