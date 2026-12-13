-- A pending notification is keyed by its owner, an agent or a setup run,
-- and waits until due_at. Scheduling again keeps a pending row whose
-- status_since is newer: stamps have 9 fractional digits and end in Z, so
-- they compare as strings. There is one query for each owner, as each has
-- its own unique column.
-- name: ScheduleForAgent :exec
INSERT INTO pending_notification (agent_id, pane_id, status_since, due_at)
VALUES (sqlc.arg(agent_id), sqlc.arg(pane_id), sqlc.arg(status_since), sqlc.arg(due_at))
ON CONFLICT (agent_id) DO UPDATE SET
  pane_id = excluded.pane_id, status_since = excluded.status_since, due_at = excluded.due_at
WHERE excluded.status_since > pending_notification.status_since;

-- name: ScheduleForRun :exec
INSERT INTO pending_notification (setup_run_id, pane_id, status_since, due_at)
VALUES (sqlc.arg(setup_run_id), sqlc.arg(pane_id), sqlc.arg(status_since), sqlc.arg(due_at))
ON CONFLICT (setup_run_id) DO UPDATE SET
  pane_id = excluded.pane_id, status_since = excluded.status_since, due_at = excluded.due_at
WHERE excluded.status_since > pending_notification.status_since;

-- name: DropPane :exec
DELETE FROM pending_notification WHERE pane_id = sqlc.arg(pane_id);

-- Claims the rows due by now: one statement deletes them and returns them,
-- so two passes at once never both get a row.
-- name: ClaimDue :many
DELETE FROM pending_notification WHERE due_at <= sqlc.arg(now)
RETURNING agent_id, setup_run_id, pane_id, status_since, due_at;

-- Regenerate: mise exec sqlc@1.31.1 -- sqlc generate (see README, SQL and sqlc)
