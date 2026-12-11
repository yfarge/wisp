-- name: InsertSession :exec
INSERT INTO session (id, key, tmux_name) VALUES (?, ?, ?);

-- name: GetSession :one
SELECT * FROM session WHERE id = sqlc.arg(id);

-- name: ListSessions :many
SELECT * FROM session ORDER BY rowid;

-- name: RenameSession :execrows
UPDATE session SET tmux_name = sqlc.arg(tmux_name) WHERE id = sqlc.arg(id);

-- name: SetSessionStopped :execrows
UPDATE session SET stopped = sqlc.arg(stopped) WHERE id = sqlc.arg(id);

-- name: DeleteSession :exec
DELETE FROM session WHERE id = sqlc.arg(id);
