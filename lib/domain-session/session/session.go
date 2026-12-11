package session

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/domain-session/session/internal/db"
	"wisp/lib/gateway/sqlite"
)

// Public functions take no context yet; stage 7 threads one through.
var background = context.Background()

// Session is a tmux session wisp keeps: its id (the @ws_session tag), the
// key its owner gave it, its tmux name, whether it was stopped on purpose,
// and the window it was last on. The id and key are a task's qid, which
// session doesn't interpret.
type Session struct {
	ID, Key    qid.Qid
	Name       string // tmux name
	Stopped    bool
	LastWindow string
}

// Create records a session for key, named tmuxName in tmux, in the
// caller's transaction. Its id is its key, its task's qid: sessions get no
// qid of their own, so a session's @ws_session tag names its task.
func Create(tx sqlite.Execer, key qid.Qid, tmuxName string) (id qid.Qid, err error) {
	id = key
	if err := db.New(tx).InsertSession(background, db.InsertSessionParams{ID: string(id), Key: string(key), TmuxName: tmuxName}); err != nil {
		return "", fmt.Errorf("session '%s': %w", tmuxName, err)
	}
	return id, nil
}

// ErrNoSession is the error a write to a session that doesn't exist
// wraps.
var ErrNoSession = errs.New(errs.NotFound, "no session")

// Get reads one session: the zero Session when there's none.
func Get(st *sqlite.Store, id qid.Qid) (Session, error) {
	return GetIn(st.DB, id)
}

// GetIn is Get inside a transaction, for a write that depends on the
// session.
func GetIn(q sqlite.Tx, id qid.Qid) (Session, error) {
	r, err := db.New(q).GetSession(background, string(id))
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, nil
	}
	if err != nil {
		return Session{}, err
	}
	return fromRow(r), nil
}

// All reads every session.
func All(st *sqlite.Store) ([]Session, error) {
	rows, err := db.New(st.DB).ListSessions(background)
	if err != nil {
		return nil, err
	}
	var out []Session
	for _, r := range rows {
		out = append(out, fromRow(r))
	}
	return out, nil
}

// Rename gives a session a new tmux name, in the caller's transaction.
func Rename(tx sqlite.Execer, id qid.Qid, tmuxName string) error {
	n, err := db.New(tx).RenameSession(background, db.RenameSessionParams{TmuxName: tmuxName, ID: string(id)})
	return wroteOne(n, err, id)
}

// SetStopped records whether a session was stopped on purpose, in the
// caller's transaction.
func SetStopped(tx sqlite.Execer, id qid.Qid, stopped bool) error {
	n, err := db.New(tx).SetSessionStopped(background, db.SetSessionStoppedParams{Stopped: stopped, ID: string(id)})
	return wroteOne(n, err, id)
}

// Delete removes a session, in the caller's transaction. Its snapshot goes
// with it.
func Delete(tx sqlite.Execer, id qid.Qid) error {
	return db.New(tx).DeleteSession(background, string(id))
}

// wroteOne turns the result of an update of session id into an error when
// it failed or found no such session.
func wroteOne(rows int64, err error, id qid.Qid) error {
	if err != nil {
		return err
	}
	if rows == 0 {
		return fmt.Errorf("%w %s", ErrNoSession, id)
	}
	return nil
}
