-- A run's seq is its place in the order runs began: a new one takes the
-- next, in Begin's BEGIN IMMEDIATE transaction, so two runs never share
-- one. The newest run is the one with the highest seq: a qid orders only
-- by its millisecond.
-- name: BeginRun :exec
INSERT INTO setup_run (id, display_id, seq, worktree_id, started_at, log_path)
VALUES (sqlc.arg(id), sqlc.arg(display_id), (SELECT coalesce(MAX(seq), 0) + 1 FROM setup_run),
  sqlc.arg(worktree_id), sqlc.arg(started_at), sqlc.arg(log_path));

-- name: SetRunPane :exec
UPDATE setup_run SET pane_id = sqlc.arg(pane_id) WHERE id = sqlc.arg(id);

-- name: SetRunScript :exec
UPDATE setup_run SET script = sqlc.arg(script) WHERE id = sqlc.arg(id);

-- name: FinishRun :exec
UPDATE setup_run SET finished_at = ?, exit_code = ?, lockfile_hashes = ? WHERE id = ?;

-- name: GetRun :one
SELECT * FROM setup_run WHERE id = sqlc.arg(id);

-- name: RunIDByDisplayID :one
SELECT id FROM setup_run WHERE display_id = sqlc.arg(display_id);

-- name: LatestRun :one
SELECT * FROM setup_run WHERE worktree_id = sqlc.arg(worktree_id) ORDER BY seq DESC LIMIT 1;

-- Each worktree's newest run: the highest seq, as LatestRun orders.
-- name: LatestRuns :many
SELECT setup_run.* FROM setup_run WHERE setup_run.seq IN (
  SELECT MAX(newest.seq) FROM setup_run AS newest
  WHERE newest.worktree_id IN (sqlc.slice(ids)) GROUP BY newest.worktree_id);

-- Each worktree's newest successful run: the highest seq with exit code 0.
-- name: LatestSuccessfulRuns :many
SELECT setup_run.* FROM setup_run WHERE setup_run.seq IN (
  SELECT MAX(newest.seq) FROM setup_run AS newest
  WHERE newest.exit_code = 0 AND newest.worktree_id IN (sqlc.slice(ids)) GROUP BY newest.worktree_id);

-- The newest run recorded in a pane: the highest seq, as domain-status reads it.
-- name: LatestRunInPane :one
SELECT * FROM setup_run WHERE pane_id = sqlc.arg(pane_id) ORDER BY seq DESC LIMIT 1;

-- name: RunsPastKeep :many
SELECT id, log_path FROM setup_run WHERE worktree_id = sqlc.arg(worktree_id) ORDER BY seq DESC LIMIT -1 OFFSET sqlc.arg(keep);

-- name: DeleteRun :exec
DELETE FROM setup_run WHERE id = sqlc.arg(id);

-- name: DeleteRunsOf :exec
DELETE FROM setup_run WHERE worktree_id = sqlc.arg(worktree_id);

-- name: LogPathsOf :many
SELECT log_path FROM setup_run WHERE worktree_id = sqlc.arg(worktree_id);

-- Regenerate: mise exec sqlc@1.31.1 -- sqlc generate (see README, SQL and sqlc)
