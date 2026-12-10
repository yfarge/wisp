// Package status keeps each pane's status (working, needs you, done, idle) in wisp.db, with a status_events row for every change, and derives what tmux shows from it: window icons and the queue of sessions waiting on you.
//
// Its readers (Get, ByTmuxPane, Live, Placed, SessionPanes) read pane rows, since status shares the panes table. They move to read through domain-session/pane with the schema split that keys status to the agent; pane registration is already there. `Set` also records the pane's harness name (`agent`), which moves to `domain-agent` with the split.
//
// claude.go maps Claude hook events and Claude's own report to statuses. That becomes domain-agent/turn (turn events status consumes) and the Claude adapter.
package status
