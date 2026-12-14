-- Queries for the status and status_history tables. sqlc turns each into Go
-- in internal/db.
--
-- A pane's latest agent is its open agent, or when it has none (its task is
-- stopped, or its harness quit), the agent that left the pane last. An agent
-- reopened in a pane keeps its old started_at, so it is ordered by when it
-- ended. The subquery that finds it belongs to domain-agent, which writes it
-- out in its own queries.sql. Panes and LatestAgentOfPane below are copies of
-- it, reading agent's table until stage 7: hooks read one pane at a time, and
-- the status line isn't an Item. Change it in domain-agent first:
-- TestEveryLatestAgentSubqueryIsTheSame there checks that every copy, these
-- included, is the same.

-- status reads pane's table, which domain-session owns, until stage 7: hooks
-- read one pane at a time.
-- name: PaneRegistered :one
SELECT 1 FROM pane WHERE id = sqlc.arg(id);

-- A status belongs to an agent or, for a setup window, to a setup run. Each
-- read and write of one has a query for each.
-- name: AgentStatus :one
SELECT * FROM status WHERE agent_id = sqlc.arg(agent_id);

-- name: RunStatus :one
SELECT * FROM status WHERE setup_run_id = sqlc.arg(setup_run_id);

-- name: InsertStatus :exec
INSERT INTO status (agent_id, setup_run_id, status, reason, since, seen) VALUES (?, ?, ?, ?, ?, ?);

-- name: UpdateAgentStatus :exec
UPDATE status SET status = sqlc.arg(status), reason = sqlc.arg(reason), since = sqlc.arg(since), seen = sqlc.arg(seen)
WHERE agent_id = sqlc.arg(agent_id);

-- name: UpdateRunStatus :exec
UPDATE status SET status = sqlc.arg(status), reason = sqlc.arg(reason), since = sqlc.arg(since), seen = sqlc.arg(seen)
WHERE setup_run_id = sqlc.arg(setup_run_id);

-- name: DeleteAgentStatus :exec
DELETE FROM status WHERE agent_id = sqlc.arg(agent_id);

-- name: DeleteRunStatus :exec
DELETE FROM status WHERE setup_run_id = sqlc.arg(setup_run_id);

-- A row names its pane's session by its tmux name, read from session's table,
-- which domain-session owns, until stage 7: hooks read one pane at a time.
-- name: InsertHistory :exec
INSERT INTO status_history (agent_id, setup_run_id, pane_id, task, at, from_status, to_status, reason, origin)
VALUES (sqlc.narg(agent_id), sqlc.narg(setup_run_id), sqlc.narg(pane_id),
  (SELECT s.tmux_name FROM pane p JOIN session s ON s.id = p.session_id WHERE p.id = sqlc.narg(pane_id)),
  sqlc.arg(at), sqlc.narg(from_status), sqlc.narg(to_status), sqlc.narg(reason), sqlc.arg(origin));

-- A pane's status is its open agent's or, for a pane with no open agent, its
-- latest setup run's: the newest run recorded in the pane, the highest seq.
-- setup_pane is each setup window's pane and its latest run; pane_status is
-- each pane's status. Panes reads pane, agent and setup_run across their
-- owners until stage 7: hooks read one pane at a time, and the status line
-- isn't an Item. The composer reads panes through Reporting, which filters
-- Panes.
--
-- A pane's agent and harness are its latest agent's; a setup window has no
-- agent, and its setup runs name it. Its filters are optional: each given
-- one applies, and with none it reads every pane. PaneByID and
-- PaneByTmuxPane below are copies for one pane; change all three together.
-- name: Panes :many
WITH setup_pane AS (
  SELECT pane_id, id AS run_id FROM setup_run AS r
  WHERE pane_id IS NOT NULL AND seq = (SELECT MAX(n.seq) FROM setup_run AS n WHERE n.pane_id = r.pane_id)),
pane_status AS (
  SELECT a.pane_id, s.setup_run_id, s.status, s.reason, s.since, s.seen
  FROM status s JOIN agent a ON a.id = s.agent_id
  WHERE a.ended_at IS NULL
  UNION ALL
  SELECT sp.pane_id, s.setup_run_id, s.status, s.reason, s.since, s.seen
  FROM setup_pane sp JOIN status s ON s.setup_run_id = sp.run_id
  WHERE NOT EXISTS (SELECT 1 FROM agent a WHERE a.pane_id = sp.pane_id AND a.ended_at IS NULL))
SELECT p.id, p.session_id, p.tmux_pane, p.window, a.id AS agent_id, a.harness, sp.pane_id IS NOT NULL AS setup_window,
  ps.status, ps.reason, ps.since, COALESCE(ps.seen, 1) AS seen, ps.setup_run_id
FROM pane p
LEFT JOIN agent a ON a.id = (SELECT l.id FROM agent l WHERE l.pane_id = p.id
  ORDER BY l.ended_at IS NULL DESC, l.ended_at DESC, l.started_at DESC, l.rowid DESC LIMIT 1)
LEFT JOIN pane_status ps ON ps.pane_id = p.id
LEFT JOIN setup_pane sp ON sp.pane_id = p.id
WHERE (p.session_id = sqlc.narg(session_id) OR sqlc.narg(session_id) IS NULL)
  AND (p.window = sqlc.narg(window) OR sqlc.narg(window) IS NULL)
  AND (ps.status IS NOT NULL OR NOT CAST(sqlc.arg(with_status) AS BOOLEAN))
  AND (p.tmux_pane IS NOT NULL OR NOT CAST(sqlc.arg(placed) AS BOOLEAN))
ORDER BY p.rowid;

-- One pane by its id, which is the pane table's primary key. Panes without the
-- filters, so a lookup doesn't scan every pane. Same columns and joins.
-- name: PaneByID :one
WITH setup_pane AS (
  SELECT pane_id, id AS run_id FROM setup_run AS r
  WHERE pane_id IS NOT NULL AND seq = (SELECT MAX(n.seq) FROM setup_run AS n WHERE n.pane_id = r.pane_id)),
pane_status AS (
  SELECT a.pane_id, s.setup_run_id, s.status, s.reason, s.since, s.seen
  FROM status s JOIN agent a ON a.id = s.agent_id
  WHERE a.ended_at IS NULL
  UNION ALL
  SELECT sp.pane_id, s.setup_run_id, s.status, s.reason, s.since, s.seen
  FROM setup_pane sp JOIN status s ON s.setup_run_id = sp.run_id
  WHERE NOT EXISTS (SELECT 1 FROM agent a WHERE a.pane_id = sp.pane_id AND a.ended_at IS NULL))
SELECT p.id, p.session_id, p.tmux_pane, p.window, a.id AS agent_id, a.harness, sp.pane_id IS NOT NULL AS setup_window,
  ps.status, ps.reason, ps.since, COALESCE(ps.seen, 1) AS seen, ps.setup_run_id
FROM pane p
LEFT JOIN agent a ON a.id = (SELECT l.id FROM agent l WHERE l.pane_id = p.id
  ORDER BY l.ended_at IS NULL DESC, l.ended_at DESC, l.started_at DESC, l.rowid DESC LIMIT 1)
LEFT JOIN pane_status ps ON ps.pane_id = p.id
LEFT JOIN setup_pane sp ON sp.pane_id = p.id
WHERE p.id = sqlc.arg(id);

-- One pane by its tmux %N, through the pane_tmux_pane index. Same as PaneByID otherwise; the lowest rowid wins if two panes share it, as Panes did.
-- name: PaneByTmuxPane :one
WITH setup_pane AS (
  SELECT pane_id, id AS run_id FROM setup_run AS r
  WHERE pane_id IS NOT NULL AND seq = (SELECT MAX(n.seq) FROM setup_run AS n WHERE n.pane_id = r.pane_id)),
pane_status AS (
  SELECT a.pane_id, s.setup_run_id, s.status, s.reason, s.since, s.seen
  FROM status s JOIN agent a ON a.id = s.agent_id
  WHERE a.ended_at IS NULL
  UNION ALL
  SELECT sp.pane_id, s.setup_run_id, s.status, s.reason, s.since, s.seen
  FROM setup_pane sp JOIN status s ON s.setup_run_id = sp.run_id
  WHERE NOT EXISTS (SELECT 1 FROM agent a WHERE a.pane_id = sp.pane_id AND a.ended_at IS NULL))
SELECT p.id, p.session_id, p.tmux_pane, p.window, a.id AS agent_id, a.harness, sp.pane_id IS NOT NULL AS setup_window,
  ps.status, ps.reason, ps.since, COALESCE(ps.seen, 1) AS seen, ps.setup_run_id
FROM pane p
LEFT JOIN agent a ON a.id = (SELECT l.id FROM agent l WHERE l.pane_id = p.id
  ORDER BY l.ended_at IS NULL DESC, l.ended_at DESC, l.started_at DESC, l.rowid DESC LIMIT 1)
LEFT JOIN pane_status ps ON ps.pane_id = p.id
LEFT JOIN setup_pane sp ON sp.pane_id = p.id
WHERE p.tmux_pane = sqlc.arg(tmux_pane)
ORDER BY p.rowid
LIMIT 1;

-- The sessions waiting on you read each pane's session's tmux name from
-- session's table, which domain-session owns, and pane, agent and setup_run
-- as Panes does, until stage 7: the status line isn't an Item. Its
-- setup_pane and pane_status are Panes's.
-- name: Waiting :many
WITH setup_pane AS (
  SELECT pane_id, id AS run_id FROM setup_run AS r
  WHERE pane_id IS NOT NULL AND seq = (SELECT MAX(n.seq) FROM setup_run AS n WHERE n.pane_id = r.pane_id)),
pane_status AS (
  SELECT a.pane_id, s.setup_run_id, s.status, s.reason, s.since, s.seen
  FROM status s JOIN agent a ON a.id = s.agent_id
  WHERE a.ended_at IS NULL
  UNION ALL
  SELECT sp.pane_id, s.setup_run_id, s.status, s.reason, s.since, s.seen
  FROM setup_pane sp JOIN status s ON s.setup_run_id = sp.run_id
  WHERE NOT EXISTS (SELECT 1 FROM agent a WHERE a.pane_id = sp.pane_id AND a.ended_at IS NULL))
SELECT s.tmux_name, ps.status, ps.reason, ps.since, p.tmux_pane
FROM pane_status ps JOIN pane p ON p.id = ps.pane_id JOIN session s ON s.id = p.session_id
WHERE ps.status IN ('needs_you', 'done') AND p.tmux_pane IS NOT NULL
ORDER BY ps.since;

-- A pane's latest agent, whose history the pane shows.
-- name: LatestAgentOfPane :one
SELECT l.id FROM agent l WHERE l.pane_id = sqlc.arg(pane_id)
ORDER BY l.ended_at IS NULL DESC, l.ended_at DESC, l.started_at DESC, l.rowid DESC LIMIT 1;

-- A setup window's latest run, the highest seq, as setup_pane above has it.
-- status reads setup_run's table, which domain-setup owns, until stage 7:
-- explain, like hooks, reads one pane at a time.
-- name: LatestRunOfPane :one
SELECT id FROM setup_run WHERE pane_id = sqlc.arg(pane_id) ORDER BY seq DESC LIMIT 1;

-- When an owner's status last changed, empty for never: a None change
-- deletes its status row, and a change older than it must not bring one
-- back.
-- name: LastChangeOfAgent :one
SELECT CAST(COALESCE(MAX(at), '') AS TEXT) FROM status_history WHERE agent_id = sqlc.arg(agent_id);

-- name: LastChangeOfRun :one
SELECT CAST(COALESCE(MAX(at), '') AS TEXT) FROM status_history
WHERE setup_run_id = sqlc.arg(setup_run_id) AND pane_id = sqlc.arg(pane_id);

-- When a status in a pane was last set, whoever held it; empty for never.
-- The check's change to none, which it writes when it finds Claude gone,
-- doesn't count: it is as of its own pass, and a SessionStart that ran
-- after Claude was listed would look late. A hook's change to none (its
-- SessionEnd) counts.
-- name: LastChangeOfPane :one
SELECT CAST(COALESCE(MAX(at), '') AS TEXT) FROM status_history
WHERE pane_id = sqlc.arg(pane_id)
  AND NOT (COALESCE(to_status, '') = '' AND origin = 'check');

-- A pane's history is its agent's, its setup run's, or the rows recorded in
-- it: one query each, newest first.
-- name: HistoryOfAgent :many
SELECT * FROM status_history WHERE agent_id = sqlc.arg(agent_id) ORDER BY id DESC LIMIT sqlc.arg(max_rows);

-- name: HistoryOfRun :many
SELECT * FROM status_history WHERE setup_run_id = sqlc.arg(setup_run_id) AND pane_id = sqlc.arg(pane_id)
ORDER BY id DESC LIMIT sqlc.arg(max_rows);

-- name: HistoryOfPane :many
SELECT * FROM status_history WHERE pane_id = sqlc.arg(pane_id) ORDER BY id DESC LIMIT sqlc.arg(max_rows);

-- When a pane was last used: its newest row from a hook or a focus. It is
-- MAX(at) written as the newest row, so sqlc reads at as text.
-- name: LastUsed :one
SELECT at FROM status_history WHERE pane_id = sqlc.arg(pane_id) AND origin IN (sqlc.arg(hook), sqlc.arg(focus))
ORDER BY at DESC LIMIT 1;

-- The statuses of the setup runs of a run's worktree that came before it.
-- status reads setup_run's table, which domain-setup owns, until stage 7:
-- setup clears them as a run starts, which isn't an Item.
-- name: ClearEarlierRuns :exec
DELETE FROM status WHERE setup_run_id IN (
  SELECT e.id FROM setup_run e JOIN setup_run r ON r.id = sqlc.arg(run_id)
  WHERE e.worktree_id = r.worktree_id AND e.seq < r.seq);

-- name: PruneHistory :exec
DELETE FROM status_history WHERE at < sqlc.arg(before);

-- Regenerate: mise exec sqlc@1.31.1 -- sqlc generate (see README, SQL and sqlc)
