package status

import (
	"database/sql"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-status/status/internal/db"
	"wisp/lib/gateway/sqlite"
)

// filter is a value to match a column against. An empty value is still a
// filter, which matches nothing, as it did before sqlc.
func filter(s string) sql.NullString {
	return sql.NullString{String: s, Valid: true}
}

// nullPane is a pane id to match a pane_id column against.
func nullPane(id pane.ID) sql.NullString { return filter(string(id)) }

// record is a status row: whose status it is, the status, and whether you
// have seen it.
type record struct {
	owner  owner
	status Status
	reason string
	since  time.Time
	seen   bool
}

// fromStatusRow reads a status row. A NULL reason reads as "", and a NULL
// owner column as no agent or run.
func fromStatusRow(r db.Status) record {
	return record{
		owner:  owner{agentID: agent.ID(sqlite.Text(r.AgentID)), runID: r.SetupRunID.Int64},
		status: Status(r.Status), reason: sqlite.Text(r.Reason), since: sqlite.Time(sqlite.NullText(r.Since)), seen: r.Seen,
	}
}

// insertParams is a new status row. The owner it doesn't have, and an empty
// reason, are NULL.
func insertParams(r record) db.InsertStatusParams {
	return db.InsertStatusParams{
		AgentID: r.owner.agentColumn(), SetupRunID: r.owner.runColumn(),
		Status: string(r.status), Reason: sqlite.NullText(r.reason), Since: sqlite.Stamp(r.since), Seen: r.seen,
	}
}

// updateAgentParams and updateRunParams are a status's new value, written
// to its owner's row.
func updateAgentParams(r record) db.UpdateAgentStatusParams {
	return db.UpdateAgentStatusParams{
		Status: string(r.status), Reason: sqlite.NullText(r.reason), Since: sqlite.Stamp(r.since), Seen: r.seen,
		AgentID: r.owner.agentColumn(),
	}
}

func updateRunParams(r record) db.UpdateRunStatusParams {
	return db.UpdateRunStatusParams{
		Status: string(r.status), Reason: sqlite.NullText(r.reason), Since: sqlite.Stamp(r.since), Seen: r.seen,
		SetupRunID: r.owner.runColumn(),
	}
}

// agentColumn and runColumn are the owner as the agent_id and setup_run_id
// columns: the one it doesn't have is NULL.
func (o owner) agentColumn() sql.NullString { return sqlite.NullText(string(o.agentID)) }

func (o owner) runColumn() sql.NullInt64 { return sql.NullInt64{Int64: o.runID, Valid: o.runID != 0} }

// historyParams is a status_history row: a change of o's status in a pane.
// An empty pane, status or reason, and the owner it doesn't have, are NULL.
func historyParams(o owner, e Event) db.InsertHistoryParams {
	return db.InsertHistoryParams{
		AgentID: o.agentColumn(), SetupRunID: o.runColumn(), PaneID: sqlite.NullText(string(e.PaneID)),
		At: sqlite.Stamp(e.At), FromStatus: sqlite.NullText(string(e.From)), ToStatus: sqlite.NullText(string(e.To)),
		Reason: sqlite.NullText(e.Reason), Origin: e.Source,
	}
}

// fromHistoryRow reads a status_history row as an event. A NULL column reads
// as "", and an at that isn't a time as the zero time.
func fromHistoryRow(r db.StatusHistory) Event {
	return Event{
		PaneID: pane.ID(sqlite.Text(r.PaneID)), At: sqlite.Time(sqlite.NullText(r.At)),
		From: Status(sqlite.Text(r.FromStatus)), To: Status(sqlite.Text(r.ToStatus)),
		Reason: sqlite.Text(r.Reason), Source: r.Origin,
	}
}

// fromPaneRow reads a pane and its status. A pane with no status reads with
// None, seen, and no setup run; a NULL column reads as "". A pane's Agent is
// its latest agent's harness, or "setup" for a setup window, which has none.
func fromPaneRow(r db.PanesRow) *Pane {
	p := &Pane{
		ID: pane.ID(r.ID), SessionID: qid.Qid(r.SessionID), TmuxPane: sqlite.Text(r.TmuxPane), Window: sqlite.Text(r.Window),
		Agent: sqlite.Text(r.Harness), Status: Status(sqlite.Text(r.Status)), Reason: sqlite.Text(r.Reason),
		StatusSince: sqlite.Time(r.Since), Seen: r.Seen, SetupRunID: r.SetupRunID.Int64,
	}
	if !r.Harness.Valid && r.SetupWindow {
		p.Agent = "setup"
	}
	return p
}

// fromWaitingRow reads a pane waiting on you as a queue entry of one pane.
// A NULL reason reads as "".
func fromWaitingRow(r db.WaitingRow) Entry {
	return Entry{
		Session: r.TmuxName, Status: Status(r.Status), Reason: sqlite.Text(r.Reason),
		Since: sqlite.Time(sqlite.NullText(r.Since)), Count: 1, TmuxPane: sqlite.Text(r.TmuxPane),
	}
}
