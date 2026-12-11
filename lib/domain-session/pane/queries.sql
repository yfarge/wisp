-- name: RegisterPane :exec
INSERT INTO pane (id, display_id, session_id, tmux_pane, window, created_at) VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
  tmux_pane = COALESCE(NULLIF(excluded.tmux_pane, ''), tmux_pane),
  window    = COALESCE(NULLIF(excluded.window, ''), window);

-- name: InsertPane :exec
INSERT INTO pane (id, display_id, session_id, tmux_pane, window, created_at) VALUES (?, ?, ?, ?, ?, ?);

-- name: GetPane :one
SELECT * FROM pane WHERE id = sqlc.arg(id);

-- name: PaneIDByDisplayID :one
SELECT id FROM pane WHERE display_id = sqlc.arg(display_id);

-- name: PlacePane :exec
UPDATE pane SET
  tmux_pane = COALESCE(sqlc.narg(tmux_pane), tmux_pane), window = COALESCE(sqlc.narg(window), window)
WHERE id = sqlc.arg(id);

-- name: ForgetPane :exec
UPDATE pane SET tmux_pane = NULL WHERE id = sqlc.arg(id);

-- Regenerate: mise exec sqlc@1.31.1 -- sqlc generate (see README, SQL and sqlc)
