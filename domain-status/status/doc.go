// Package status keeps each pane's status (working, needs you, done, idle) in wisp.db, with a status_events row for every change, and derives what tmux shows from it: window icons and the queue of sessions waiting on you.
//
// It also still holds pane registration, agent info, conversation titles and resume records, all as columns of panes. They move to domain-session/pane, domain-agent/agent and domain-agent/conversation with the schema split that keys status to the agent.
//
// claude.go maps Claude hook events and Claude's own report to statuses. That becomes domain-agent/turn (turn events status consumes) and the Claude adapter; PaneOf goes to domain-session/pane.
package status
