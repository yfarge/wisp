package pane

import (
	"database/sql"
	"fmt"

	"wisp/lib/common/qid"
	"wisp/lib/domain-session/pane/internal/db"
	"wisp/lib/gateway/sqlite"
)

// fromRow reads a pane's row. A NULL tmux_pane or window reads as "".
func fromRow(r db.Pane) Pane {
	return Pane{
		ID: ID(r.ID), SessionID: qid.Qid(r.SessionID),
		TmuxPane: sqlite.Text(r.TmuxPane), Window: sqlite.Text(r.Window),
	}
}

// registerParams is a pane's row as Register writes it: an empty tmux pane
// or window is stored as empty text, and a pane registered again keeps its
// recorded place for it.
func registerParams(p Pane, displayID string, createdAt string) db.RegisterPaneParams {
	return db.RegisterPaneParams{
		ID: string(p.ID), DisplayID: displayID, SessionID: string(p.SessionID),
		TmuxPane:  sql.NullString{String: p.TmuxPane, Valid: true},
		Window:    sql.NullString{String: p.Window, Valid: true},
		CreatedAt: createdAt,
	}
}

// insertParams is a pane's row as Insert writes it: an empty tmux pane or
// window is NULL.
func insertParams(p Pane, displayID string, createdAt string) db.InsertPaneParams {
	return db.InsertPaneParams{
		ID: string(p.ID), DisplayID: displayID, SessionID: string(p.SessionID),
		TmuxPane: sqlite.NullText(p.TmuxPane), Window: sqlite.NullText(p.Window),
		CreatedAt: createdAt,
	}
}

// displayIDOf is a pane id's display id, refusing an id that isn't a pane
// qid. A pane's id comes from its tmux tag, which wisp sets to a new pane
// qid.
func displayIDOf(id ID) (string, error) {
	q, err := qid.ParseOf[qid.Pane](string(id))
	if err != nil {
		return "", fmt.Errorf("pane id %q is not a qid", id)
	}
	return q.DisplayID(), nil
}
