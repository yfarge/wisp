package notify

import (
	"database/sql"
	"fmt"
	"time"

	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-status/notify/internal/db"
	"wisp/lib/gateway/sqlite"
)

// pending is a pending_notification row: whose status it is, its pane, the
// status's since as status.since holds it, and when it is due.
type pending struct {
	owner  owner
	paneID pane.ID
	since  string
	due    time.Time
}

// fromRow reads a pending row. A NULL owner column reads as no agent or run.
// A due_at that isn't a time is an error that names it.
func fromRow(r db.PendingNotification) (pending, error) {
	p := pending{
		owner:  owner{agentID: agent.ID(sqlite.Text(r.AgentID)), runID: r.SetupRunID.Int64},
		paneID: pane.ID(r.PaneID), since: r.StatusSince,
	}
	due, err := sqlite.ParseTime(r.DueAt)
	if err != nil {
		return pending{}, fmt.Errorf("pending notification for pane %s has due_at %q, which isn't a time: %w", r.PaneID, r.DueAt, err)
	}
	p.due = due
	return p, nil
}

// agentParams is an agent's pending row, due Delay after since.
func agentParams(id agent.ID, paneID pane.ID, since time.Time) db.ScheduleForAgentParams {
	return db.ScheduleForAgentParams{
		AgentID: sqlite.Value(string(id)), PaneID: string(paneID),
		StatusSince: sqlite.Stamp(since), DueAt: sqlite.Stamp(since.Add(Delay)),
	}
}

// runParams is a setup run's pending row, due Delay after since.
func runParams(runID int64, paneID pane.ID, since time.Time) db.ScheduleForRunParams {
	return db.ScheduleForRunParams{
		SetupRunID: sql.NullInt64{Int64: runID, Valid: true}, PaneID: string(paneID),
		StatusSince: sqlite.Stamp(since), DueAt: sqlite.Stamp(since.Add(Delay)),
	}
}
