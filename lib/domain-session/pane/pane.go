package pane

import "wisp/lib/gateway/sqlite"

// Pane is a pane's registration: wisp's id for it, the session it belongs
// to, and where it is in tmux.
type Pane struct {
	ID        string // tmux @ws_pane
	SessionID string
	TmuxPane  string // %N while live
	Window    string // tmux window id, @N
}

// Register records a pane in its session, created now, or updates where it
// is. A pane registered again keeps its session and creation time. It is
// one statement, so two processes registering the same new pane at once
// leave one row.
//
// task_id is still written, equal to the session, until migration 13
// drops it.
func Register(st *sqlite.Store, p Pane) error {
	_, err := st.DB.Exec(`
		INSERT INTO pane (id, session_id, task_id, tmux_pane, window, created_at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
		  tmux_pane = COALESCE(NULLIF(excluded.tmux_pane, ''), tmux_pane),
		  window    = COALESCE(NULLIF(excluded.window, ''), window)`,
		p.ID, p.SessionID, p.SessionID, p.TmuxPane, p.Window, sqlite.Now())
	return err
}

// Insert adds a pane that isn't registered yet to its session, created
// now, inside the caller's transaction. An empty tmux pane or window is
// stored as none. task_id is still written, equal to the session, until
// migration 13 drops it.
func Insert(tx sqlite.Execer, p Pane) error {
	_, err := tx.Exec(`INSERT INTO pane (id, session_id, task_id, tmux_pane, window, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		p.ID, p.SessionID, p.SessionID, nullIfEmpty(p.TmuxPane), nullIfEmpty(p.Window), sqlite.Now())
	return err
}

// Place updates where a pane is, inside the caller's transaction. An empty
// tmux pane or window keeps the one recorded.
func Place(tx sqlite.Execer, id, tmuxPane, window string) error {
	_, err := tx.Exec(`UPDATE pane SET
		tmux_pane = COALESCE(?, tmux_pane), window = COALESCE(?, window) WHERE id = ?`,
		nullIfEmpty(tmuxPane), nullIfEmpty(window), id)
	return err
}

// Forget drops a pane's tmux place: it's gone.
func Forget(st *sqlite.Store, id string) error {
	_, err := st.DB.Exec(`UPDATE pane SET tmux_pane = NULL WHERE id = ?`, id)
	return err
}

// Of finds the tmux pane a process runs in by following its parents
// up to a pane's shell. parents maps pid to parent pid; panePids maps each
// pane's shell pid to its %N.
func Of(pid int, parents map[int]int, panePids map[int]string) string {
	for i := 0; i < 64 && pid > 1; i++ {
		if p, ok := panePids[pid]; ok {
			return p
		}
		pid = parents[pid]
	}
	return ""
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}
