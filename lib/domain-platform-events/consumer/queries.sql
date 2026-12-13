-- Queries for event_consumer, each consumer's place in the event log.
-- sqlc turns each into Go in internal/db.

-- name: ConsumerPlace :one
SELECT consumer, last_event_id, last_seq, failing_since, error FROM event_consumer
WHERE consumer = sqlc.arg(consumer);

-- A consumer moves its place in the transaction of its own writes. Moving
-- on clears a failure.
-- name: SaveConsumerPlace :exec
INSERT INTO event_consumer (consumer, last_event_id, last_seq) VALUES (sqlc.arg(consumer), sqlc.arg(last_event_id), sqlc.arg(last_seq))
ON CONFLICT (consumer) DO UPDATE SET last_event_id = excluded.last_event_id, last_seq = excluded.last_seq,
  failing_since = NULL, error = NULL;

-- A failure keeps the time it began until the consumer moves on.
-- name: SaveConsumerFailure :exec
INSERT INTO event_consumer (consumer, failing_since, error) VALUES (sqlc.arg(consumer), sqlc.arg(failing_since), sqlc.arg(error))
ON CONFLICT (consumer) DO UPDATE SET failing_since = coalesce(event_consumer.failing_since, excluded.failing_since),
  error = excluded.error;

-- Regenerate: mise exec sqlc@1.31.1 -- sqlc generate (see README, SQL and sqlc)
