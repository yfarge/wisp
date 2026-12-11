-- name: GetSnapshotLayout :one
SELECT layout FROM snapshot WHERE session_id = sqlc.arg(session_id);

-- name: ListSnapshots :many
SELECT session_id, layout FROM snapshot;

-- name: SaveSnapshot :exec
INSERT INTO snapshot (session_id, layout, taken_at) VALUES (?, ?, ?)
ON CONFLICT(session_id) DO UPDATE SET layout = excluded.layout, taken_at = excluded.taken_at;

-- name: SetSnapshotLayout :exec
UPDATE snapshot SET layout = sqlc.arg(layout) WHERE session_id = sqlc.arg(session_id);

-- The layout of a session's snapshot, NULL when it has none; no row when the
-- session doesn't exist. Reads session beside snapshot, until the composer
-- reads across owners (stage 5).
-- name: SnapshotLayoutOfSession :one
SELECT snapshot.layout FROM session
LEFT JOIN snapshot ON snapshot.session_id = session.id WHERE session.id = sqlc.arg(session_id);

-- Regenerate: mise exec sqlc@1.31.1 -- sqlc generate (see README, SQL and sqlc)
