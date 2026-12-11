package session

import (
	"wisp/lib/common/qid"
	"wisp/lib/domain-session/session/internal/db"
	"wisp/lib/gateway/sqlite"
)

// fromRow reads a session's row. A NULL last_window reads as "".
func fromRow(r db.Session) Session {
	return Session{
		ID: qid.Qid(r.ID), Key: qid.Qid(r.Key), Name: r.TmuxName,
		Stopped: r.Stopped, LastWindow: sqlite.Text(r.LastWindow),
	}
}
