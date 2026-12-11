// Package status keeps each agent's status (working, needs you, done, idle) in the status table, with a status_history row for every change, and derives what tmux shows from it: window icons and the queue of sessions waiting on you.
//
// A status belongs to an agent or, for a setup window, which has no agent, to a setup run. Set writes it to the pane's open agent unless the change names a setup run. Readers ask by pane: a pane's status is its open agent's, or for a setup window its latest setup run's. A setup window's latest run is the newest run recorded in its pane, which domain-setup writes as the window starts each run. A new setup run clears the statuses of its worktree's earlier runs. Events is the pane's agent's history, so a fresh start in a pane starts a fresh history.
//
// Its statements are in queries.sql, run through sqlc. Its readers (Get, ByTmuxPane, Live, Placed, SessionPanes) read pane, agent and setup_run rows by joins, until the composer reads across owners in stage 5. They find a pane's latest agent by a copy of domain-agent's subquery. A pane belongs to the session in pane.session_id: SessionPanes lists a session's panes by it, and each status_history row and Queue entry name the pane's session by its tmux name, read from session's table. Pane registration is in domain-session/pane.
//
// claude.go maps Claude hook events and Claude's own report to statuses. That becomes domain-agent/turn (turn events status consumes) and the Claude adapter.
package status
