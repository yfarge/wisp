-- Queries for the workflow_run table. sqlc turns each into Go in internal/db.

-- name: InsertRun :exec
INSERT INTO workflow_run (id, display_id, workflow, version, task_id, task, input, caller, env,
  state, pivot, reason, parked_seq, error, makes_task, owner_pid, owner_started, epoch, cancel, undo,
  started_at, updated_at, ended_at)
VALUES (sqlc.arg(id), sqlc.arg(display_id), sqlc.arg(workflow), sqlc.arg(version), sqlc.arg(task_id),
  sqlc.arg(task), sqlc.narg(input), sqlc.arg(caller), sqlc.narg(env), sqlc.arg(state), sqlc.narg(pivot),
  sqlc.narg(reason), sqlc.narg(parked_seq), sqlc.narg(error), sqlc.arg(makes_task), sqlc.narg(owner_pid), sqlc.narg(owner_started),
  sqlc.arg(epoch), sqlc.arg(cancel), sqlc.arg(undo), sqlc.arg(started_at), sqlc.arg(updated_at), sqlc.narg(ended_at));

-- name: RunByID :many
SELECT * FROM workflow_run WHERE id = sqlc.arg(id);

-- name: RunByDisplayID :many
SELECT * FROM workflow_run WHERE display_id = sqlc.arg(display_id);

-- A run is unfinished (running, undoing or parked) exactly while its
-- ended_at is NULL: the table checks it, and these queries ask only that.

-- Oldest first.
-- name: UnfinishedRuns :many
SELECT * FROM workflow_run WHERE ended_at IS NULL
ORDER BY started_at, id;

-- Newest first; all lists ended runs too.
-- name: ListRuns :many
SELECT * FROM workflow_run WHERE ended_at IS NULL OR CAST(sqlc.arg(all) AS BOOLEAN)
ORDER BY started_at DESC, id DESC;

-- Stamps sort as text, so before is a time.
-- name: SweepRuns :execrows
DELETE FROM workflow_run WHERE ended_at IS NOT NULL AND ended_at < CAST(sqlc.arg(before) AS TEXT);

-- name: CheckpointRun :execrows
UPDATE workflow_run SET updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id) AND epoch = sqlc.arg(epoch) AND ended_at IS NULL;

-- Every write the engine makes after claiming a run carries its epoch:
-- a write that changes no row means another process took the run, or
-- ended it. Checkpoint and EndRun also refuse an ended run, so a process
-- that read another's epoch can't write to a run that has ended.

-- Claiming bumps the epoch, so the last claimant's writes are the only
-- ones that land. An ended run is never claimed. Claiming a parked run
-- forgets where it parked. One parked going forward also forgets a cancel
-- asked before it parked: resuming it goes on. One parked while it was
-- undone (undo) keeps its cancel and its error: resuming it finishes the
-- undo.
-- name: ClaimRun :execrows
UPDATE workflow_run SET epoch = epoch + 1, owner_pid = sqlc.arg(owner_pid), owner_started = sqlc.arg(owner_started),
  cancel = CASE WHEN state = 'parked' AND undo = 0 THEN 0 ELSE cancel END,
  state = sqlc.arg(state), reason = NULL, parked_seq = NULL, updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id) AND epoch = sqlc.arg(epoch) AND ended_at IS NULL;

-- A parked run keeps its lock and has no owner. parked_seq is the
-- activity it parked at. It keeps undo, cancel and error.
-- name: ParkRun :execrows
UPDATE workflow_run SET state = 'parked', reason = sqlc.arg(reason), parked_seq = sqlc.arg(parked_seq),
  owner_pid = NULL, owner_started = NULL, updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id) AND epoch = sqlc.arg(epoch);

-- An ended run has no owner and no environment.
-- name: EndRun :execrows
UPDATE workflow_run SET state = sqlc.arg(state), error = sqlc.narg(error), env = NULL, owner_pid = NULL,
  owner_started = NULL, updated_at = sqlc.arg(ended_at), ended_at = sqlc.arg(ended_at)
WHERE id = sqlc.arg(id) AND epoch = sqlc.arg(epoch) AND ended_at IS NULL;

-- Undoing keeps the owner, and sets undo, which a park keeps. cancel says
-- whether the run ends cancelled (a cancel) or failed (a failure, whose
-- error is kept).
-- name: UndoRun :execrows
UPDATE workflow_run SET state = 'undoing', undo = 1, cancel = sqlc.arg(cancel), error = sqlc.narg(error),
  updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id) AND epoch = sqlc.arg(epoch);

-- A released run keeps its state and its lock, with no owner: the next
-- process to need it finishes it.
-- name: ReleaseRun :execrows
UPDATE workflow_run SET owner_pid = NULL, owner_started = NULL, updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id) AND epoch = sqlc.arg(epoch);

-- Asked by any process, not only the owner, so it carries no epoch; the
-- owner reads it between activities. Only a running run is asked: a
-- parked one has no owner to see it, so a cancel that raced a park is
-- refused rather than lost. Nor is one whose pivot has started (or any
-- activity after it), so a cancel that raced the owner starting it is
-- refused too.
-- name: RequestCancel :execrows
UPDATE workflow_run SET cancel = 1 WHERE id = sqlc.arg(id) AND state = 'running' AND ended_at IS NULL
  AND NOT EXISTS (SELECT 1 FROM workflow_activity a WHERE a.run_id = workflow_run.id AND a.seq >= workflow_run.pivot
    AND a.state IN ('started', 'done', 'skipped'));

-- name: CancelRequested :one
SELECT cancel FROM workflow_run WHERE id = sqlc.arg(id);

-- Regenerate: mise exec sqlc@1.31.1 -- sqlc generate (see README, SQL and sqlc)
