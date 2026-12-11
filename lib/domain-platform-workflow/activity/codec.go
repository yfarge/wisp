package activity

import (
	"database/sql"
	"encoding/json"

	"wisp/lib/common/qid"
	"wisp/lib/domain-platform-workflow/activity/internal/db"
	"wisp/lib/gateway/sqlite"
)

// fromRow reads an activity's row. A NULL args, output or error reads as
// none, and a NULL time, or one that isn't a time, as the zero time.
func fromRow(r db.WorkflowActivity) Row {
	return Row{
		Seq: int(r.Seq), Name: r.Name, Kind: Kind(r.Kind), Args: jsonOf(r.Args),
		State: State(r.State), Attempts: int(r.Attempts), Output: jsonOf(r.Output), Error: sqlite.Text(r.Error),
		StartedAt: sqlite.Time(r.StartedAt), FinishedAt: sqlite.Time(r.FinishedAt),
	}
}

// insertParams is a new activity's row.
func insertParams(runID qid.Qid, r Row) db.InsertActivityParams {
	return db.InsertActivityParams{
		RunID: string(runID), Seq: int64(r.Seq), Name: r.Name, Kind: string(r.Kind), Args: jsonText(r.Args),
		State: string(r.State), Attempts: int64(r.Attempts), Output: jsonText(r.Output), Error: sqlite.NullText(r.Error),
		StartedAt: sqlite.NullTime(r.StartedAt), FinishedAt: sqlite.NullTime(r.FinishedAt),
	}
}

// setParams is what Set writes of r.
func setParams(runID qid.Qid, r Row) db.SetActivityParams {
	return db.SetActivityParams{
		State: string(r.State), Attempts: int64(r.Attempts), Output: jsonText(r.Output), Error: sqlite.NullText(r.Error),
		StartedAt: sqlite.NullTime(r.StartedAt), FinishedAt: sqlite.NullTime(r.FinishedAt),
		RunID: string(runID), Seq: int64(r.Seq),
	}
}

// jsonText is a JSON column: NULL for none.
func jsonText(j json.RawMessage) sql.NullString { return sqlite.NullText(string(j)) }

// jsonOf reads a JSON column: nil for NULL.
func jsonOf(n sql.NullString) json.RawMessage {
	if !n.Valid {
		return nil
	}
	return json.RawMessage(n.String)
}
