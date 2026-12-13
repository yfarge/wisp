-- Queries for the event table. sqlc turns each into Go in internal/db.

-- seq is the next after the newest. The writing transaction is BEGIN
-- IMMEDIATE, so no other writer comes between, and seq follows commit order.
-- name: InsertEvent :exec
INSERT INTO event (id, seq, type, schema, partition_key, payload, produced_at, source)
VALUES (sqlc.arg(id), (SELECT coalesce(MAX(seq), 0) + 1 FROM event), sqlc.arg(type), 1,
  sqlc.arg(partition_key), sqlc.arg(payload), sqlc.arg(produced_at), sqlc.arg(source));

-- name: EventsAfter :many
SELECT id, seq, type, schema, partition_key, payload, produced_at, source FROM event
WHERE seq > sqlc.arg(after)
ORDER BY seq
LIMIT sqlc.arg(max_events);

-- A NULL type, task, repo or task_id matches any. The task, its id and the
-- repo are the payload's.
-- name: FindEvents :many
SELECT id, seq, type, schema, partition_key, payload, produced_at, source FROM event
WHERE (type = sqlc.narg(type) OR sqlc.narg(type) IS NULL)
  AND (json_extract(payload, '$.task') = CAST(sqlc.narg(task) AS TEXT) OR sqlc.narg(task) IS NULL)
  AND (json_extract(payload, '$.repo') = CAST(sqlc.narg(repo) AS TEXT) OR sqlc.narg(repo) IS NULL)
  AND (json_extract(payload, '$.task_id') = CAST(sqlc.narg(task_id) AS TEXT) OR sqlc.narg(task_id) IS NULL)
ORDER BY produced_at DESC, seq DESC;

-- Decision 24: the events of types produced before `before` that every
-- consumer has passed (seq at most up_to). The newest event is never
-- deleted, so the next seq is past every consumer's place (F12). The
-- slice comes last: sqlc numbers the arguments before it.
-- name: PruneEvents :execrows
DELETE FROM event
WHERE event.produced_at < sqlc.arg(before) AND event.seq <= sqlc.arg(up_to)
  AND event.seq < (SELECT MAX(newest.seq) FROM event AS newest)
  AND event.type IN (sqlc.slice(types));

-- Regenerate: mise exec sqlc@1.31.1 -- sqlc generate (see README, SQL and sqlc)
