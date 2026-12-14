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

// record is a status row: whose status it is, the status, and whether you
// have seen it.
type record struct {
	owner  owner
	status Status
	reason string
	since  time.Time
	seen   bool
}

// fromStatusRow reads a status row. A NULL reason reads as "", a NULL owner
// column as no agent or run, and a since that isn't a time as the zero time,
// as before sqlc.
func fromStatusRow(r db.Status) record {
	rec := record{
		owner:  owner{agentID: agent.ID(sqlite.Text(r.AgentID)), runID: qid.Qid(sqlite.Text(r.SetupRunID))},
		status: Status(r.Status), reason: sqlite.Text(r.Reason), seen: r.Seen,
	}
	rec.since, _ = sqlite.ParseTime(r.Since)
	return rec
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

func (o owner) runColumn() sql.NullString { return sqlite.NullText(string(o.runID)) }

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
	e := Event{
		PaneID: pane.ID(sqlite.Text(r.PaneID)),
		From:   Status(sqlite.Text(r.FromStatus)), To: Status(sqlite.Text(r.ToStatus)),
		Reason: sqlite.Text(r.Reason), Source: r.Origin,
	}
	e.At, _ = sqlite.ParseTime(r.At)
	return e
}

// fromPaneRow reads a pane and its status. A pane with no status reads with
// None, seen, and no setup run; a NULL column reads as "". A pane's Agent is
// its latest agent's harness, or "setup" for a setup window, which has none,
// and its AgentID that agent's id.
func fromPaneRow(r db.PanesRow) *Pane {
	p := &Pane{
		ID: pane.ID(r.ID), SessionID: qid.Qid(r.SessionID), TmuxPane: sqlite.Text(r.TmuxPane), Window: sqlite.Text(r.Window),
		Agent: sqlite.Text(r.Harness), Status: Status(sqlite.Text(r.Status)), Reason: sqlite.Text(r.Reason),
		StatusSince: sqlite.Time(r.Since), Seen: r.Seen, SetupRunID: qid.Qid(sqlite.Text(r.SetupRunID)),
		AgentID: agent.ID(sqlite.Text(r.AgentID)),
	}
	if !r.Harness.Valid && r.SetupWindow {
		p.Agent = "setup"
	}
	return p
}

// fromWaitingRow reads a pane waiting on you as a queue entry of one pane.
// A NULL reason reads as "", and a since that isn't a time as the zero time.
func fromWaitingRow(r db.WaitingRow) Entry {
	e := Entry{
		Session: r.TmuxName, Status: Status(r.Status), Reason: sqlite.Text(r.Reason),
		Count: 1, TmuxPane: sqlite.Text(r.TmuxPane),
	}
	e.Since, _ = sqlite.ParseTime(r.Since)
	return e
}
