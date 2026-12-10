// Package status keeps each agent's status (working, needs you, done, idle) in the status table, with a status_history row for every change, and derives what tmux shows from it: window icons and the queue of sessions waiting on you.
//
// A status belongs to an agent or, for a setup window, which has no agent, to a setup run. Set writes it to the pane's open agent unless the change names a setup run. Readers ask by pane: a pane's status is its open agent's, or for a setup window its latest setup run's. A setup run records no pane; the history rows of its statuses do, and readers find a setup window's run through them. Events is the pane's agent's history, so a fresh start in a pane starts a fresh history.
//
// Its readers (Get, ByTmuxPane, Live, Placed, SessionPanes) read pane rows and agent rows by joins, until the composer reads across owners in stage 5. Pane registration is in domain-session/pane.
//
// claude.go maps Claude hook events and Claude's own report to statuses. That becomes domain-agent/turn (turn events status consumes) and the Claude adapter.
package status
