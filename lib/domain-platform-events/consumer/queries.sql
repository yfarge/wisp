-- Queries for event_consumer, each consumer's place in the event log.
-- sqlc turns each into Go in internal/db.

-- name: ConsumerPlace :one
SELECT consumer, last_event_id, last_seq, failing_since, error FROM event_consumer
WHERE consumer = sqlc.arg(consumer);

-- A consumer first seen starts at the end of the log, so history isn't
-- replayed into it. One with a place keeps it. (WHERE true: SQLite needs
-- it before ON CONFLICT after a SELECT.)
-- name: PlaceConsumer :exec
INSERT INTO event_consumer (consumer, last_event_id, last_seq)
SELECT sqlc.arg(consumer), (SELECT id FROM event ORDER BY seq DESC LIMIT 1), coalesce((SELECT MAX(seq) FROM event), 0)
WHERE true
ON CONFLICT (consumer) DO NOTHING;

-- A consumer moves its place in the transaction of its own writes. Moving
-- on clears a failure.
-- name: SaveConsumerPlace :exec
INSERT INTO event_consumer (consumer, last_event_id, last_seq) VALUES (sqlc.arg(consumer), sqlc.arg(last_event_id), sqlc.arg(last_seq))
ON CONFLICT (consumer) DO UPDATE SET last_event_id = excluded.last_event_id, last_seq = excluded.last_seq,
  failing_since = NULL, error = NULL;

-- A failure keeps the time it began until the consumer moves on. A
-- consumer that fails before it has a place starts at the end of the log,
-- as PlaceConsumer places it.
-- name: SaveConsumerFailure :exec
INSERT INTO event_consumer (consumer, last_event_id, last_seq, failing_since, error)
SELECT sqlc.arg(consumer), (SELECT id FROM event ORDER BY seq DESC LIMIT 1), coalesce((SELECT MAX(seq) FROM event), 0),
  sqlc.arg(failing_since), sqlc.arg(error)
WHERE true
ON CONFLICT (consumer) DO UPDATE SET failing_since = coalesce(event_consumer.failing_since, excluded.failing_since),
  error = excluded.error;

-- The lowest place among the named consumers that have one: every event
-- at or below it they have all passed. placed is how many have one; with
-- none, lowest is 0 and means nothing.
-- name: LowestPlace :one
SELECT CAST(coalesce(MIN(last_seq), 0) AS INTEGER) AS lowest, COUNT(*) AS placed FROM event_consumer
WHERE consumer IN (sqlc.slice(names));

-- Regenerate: mise exec sqlc@1.31.1 -- sqlc generate (see README, SQL and sqlc)
