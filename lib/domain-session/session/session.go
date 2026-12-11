package session

import (
	"database/sql"
	"errors"
	"fmt"

	"wisp/lib/gateway/sqlite"
)

// Session is a tmux session wisp keeps: its id (the @ws_session tag), the
// key its owner gave it, its tmux name, whether it was stopped on purpose,
// and the window it was last on.
type Session struct {
	ID, Key    string
	Name       string // tmux name
	Stopped    bool
	LastWindow string
}

// Create records a session for key, named tmuxName in tmux, in the
// caller's transaction. Its id is its key, its task's qid: sessions get no
// qid of their own, so a session's @ws_session tag names its task.
func Create(tx sqlite.Execer, key, tmuxName string) (id string, err error) {
	id = key
	if _, err := tx.Exec(`INSERT INTO session (id, key, tmux_name) VALUES (?, ?, ?)`, id, key, tmuxName); err != nil {
		return "", fmt.Errorf("session '%s': %w", tmuxName, err)
	}
	return id, nil
}

// ErrNoSession is the error a write to a session that doesn't exist
// wraps.
var ErrNoSession = errors.New("no session")

// Get reads one session: the zero Session when there's none.
func Get(st *sqlite.Store, id string) (Session, error) {
	return GetIn(st.DB, id)
}

// GetIn is Get inside a transaction, for a write that depends on the
// session.
func GetIn(q sqlite.Tx, id string) (Session, error) {
	s, err := scan(q.QueryRow(`SELECT `+columns+` FROM session WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, nil
	}
	return s, err
}

// All reads every session.
func All(st *sqlite.Store) ([]Session, error) {
	rows, err := st.DB.Query(`SELECT ` + columns + ` FROM session ORDER BY rowid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Session
	for rows.Next() {
		s, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// Rename gives a session a new tmux name, in the caller's transaction.
func Rename(tx sqlite.Execer, id, tmuxName string) error {
	return updateOne(tx, id, `UPDATE session SET tmux_name = ? WHERE id = ?`, tmuxName, id)
}

// SetStopped records whether a session was stopped on purpose, in the
// caller's transaction.
func SetStopped(tx sqlite.Execer, id string, stopped bool) error {
	return updateOne(tx, id, `UPDATE session SET stopped = ? WHERE id = ?`, stopped, id)
}

// Delete removes a session, in the caller's transaction. Its snapshot goes
// with it.
func Delete(tx sqlite.Execer, id string) error {
	_, err := tx.Exec(`DELETE FROM session WHERE id = ?`, id)
	return err
}

// updateOne runs an update of session id, which fails when there's no such
// session.
func updateOne(tx sqlite.Execer, id, query string, args ...any) error {
	res, err := tx.Exec(query, args...)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return fmt.Errorf("%w %s", ErrNoSession, id)
	}
	return nil
}

const columns = `id, key, tmux_name, stopped, COALESCE(last_window, '')`

func scan(row interface{ Scan(...any) error }) (Session, error) {
	var s Session
	err := row.Scan(&s.ID, &s.Key, &s.Name, &s.Stopped, &s.LastWindow)
	return s, err
}
