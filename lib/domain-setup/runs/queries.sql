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

-- Each worktree's newest run: the highest id, as LatestRun orders.
-- name: LatestRuns :many
SELECT setup_run.* FROM setup_run WHERE setup_run.id IN (
  SELECT MAX(newest.id) FROM setup_run AS newest
  WHERE newest.worktree_id IN (sqlc.slice(ids)) GROUP BY newest.worktree_id);

-- Each worktree's newest successful run, as LatestSuccessfulRun orders.
-- name: LatestSuccessfulRuns :many
SELECT setup_run.* FROM setup_run WHERE setup_run.id IN (
  SELECT MAX(newest.id) FROM setup_run AS newest
  WHERE newest.exit_code = 0 AND newest.worktree_id IN (sqlc.slice(ids)) GROUP BY newest.worktree_id);

-- The newest run recorded in a pane: the highest id, as domain-status reads it.
-- name: LatestRunInPane :one
SELECT * FROM setup_run WHERE pane_id = sqlc.arg(pane_id) ORDER BY id DESC LIMIT 1;

-- name: RunsPastKeep :many
SELECT id, log_path FROM setup_run WHERE worktree_id = sqlc.arg(worktree_id) ORDER BY id DESC LIMIT -1 OFFSET sqlc.arg(keep);

-- name: DeleteRun :exec
DELETE FROM setup_run WHERE id = sqlc.arg(id);

-- name: DeleteRunsOf :exec
DELETE FROM setup_run WHERE worktree_id = sqlc.arg(worktree_id);

-- name: LogPathsOf :many
SELECT log_path FROM setup_run WHERE worktree_id = sqlc.arg(worktree_id);

-- Regenerate: mise exec sqlc@1.31.1 -- sqlc generate (see README, SQL and sqlc)
