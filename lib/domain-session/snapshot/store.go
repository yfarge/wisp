package snapshot

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"wisp/lib/domain-session/session"
	"wisp/lib/gateway/sqlite"
)

// activitySlack is how far the activity time may drift before an
// otherwise unchanged snapshot is written again.
const activitySlack = time.Minute

// Get reads a session's snapshot: nil when it has none.
func Get(st *sqlite.Store, sessionID string) (*Snapshot, error) {
	return get(st.DB, sessionID)
}

func get(q sqlite.Tx, sessionID string) (*Snapshot, error) {
	var layout string
	err := q.QueryRow(`SELECT layout FROM snapshot WHERE session_id = ?`, sessionID).Scan(&layout)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return decode(layout), nil
}

// All reads every session's snapshot, by session id.
func All(st *sqlite.Store) (map[string]Snapshot, error) {
	rows, err := st.DB.Query(`SELECT session_id, layout FROM snapshot`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Snapshot{}
	for rows.Next() {
		var id, layout string
		if err := rows.Scan(&id, &layout); err != nil {
			return nil, err
		}
		if s := decode(layout); s != nil {
			out[id] = *s
		}
	}
	return out, rows.Err()
}

// decode reads a stored layout; one that doesn't parse is no snapshot.
func decode(layout string) *Snapshot {
	var s Snapshot
	if json.Unmarshal([]byte(layout), &s) != nil {
		return nil
	}
	return &s
}

// Save stores a running session's snapshot when it changed, and clears
// stopped (session.SetStopped), in one transaction that reads the session
// and its snapshot too. It reports whether it wrote the snapshot. A
// session wisp doesn't know, or that's removed meanwhile, gets none.
func Save(st *sqlite.Store, sessionID string, snap Snapshot) (bool, error) {
	data, err := json.Marshal(snap)
	if err != nil {
		return false, err
	}
	tx, err := st.DB.Begin()
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	s, err := session.GetIn(tx, sessionID)
	if err != nil || s.ID == "" {
		return false, err
	}
	cur, err := get(tx, sessionID)
	if err != nil {
		return false, err
	}
	if cur != nil && cur.Same(snap) && snap.Activity.Sub(cur.Activity) < activitySlack {
		if !s.Stopped {
			return false, nil
		}
		if err := session.SetStopped(tx, sessionID, false); err != nil {
			return false, err
		}
		return false, tx.Commit()
	}
	if _, err := tx.Exec(`INSERT INTO snapshot (session_id, layout, taken_at) VALUES (?, ?, ?)
		ON CONFLICT(session_id) DO UPDATE SET layout = excluded.layout, taken_at = excluded.taken_at`,
		sessionID, string(data), sqlite.Now()); err != nil {
		return false, err
	}
	if err := session.SetStopped(tx, sessionID, false); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// MarkGone marks stopped the sessions that the same tmux server (server is
// its start time) had and no longer has: they were stopped on purpose. A
// session last seen by another server died with it and stays restorable.
// live holds the running sessions' ids (@ws_session), not their names: a
// session renamed in tmux still runs.
func MarkGone(st *sqlite.Store, live map[string]bool, server string) error {
	sessions, err := session.All(st)
	if err != nil {
		return err
	}
	snaps, err := All(st)
	if err != nil {
		return err
	}
	return markGone(st.DB, sessions, snaps, live, server)
}

// markGone is MarkGone on the sessions and snapshots it read.
func markGone(db sqlite.Execer, sessions []session.Session, snaps map[string]Snapshot, live map[string]bool, server string) error {
	for _, s := range sessions {
		snap, ok := snaps[s.ID]
		if !ok || s.Stopped || live[s.ID] || snap.Server != server {
			continue
		}
		// A session removed since it was read has nothing left to mark.
		if err := session.SetStopped(db, s.ID, true); err != nil && !errors.Is(err, session.ErrNoSession) {
			return err
		}
	}
	return nil
}

// LastDeadServer is the start time of the newest tmux server, other than
// current, that left snapshots of sessions it was running: the server that
// died last. Sessions an earlier server lost, and that weren't resumed
// since, weren't running when tmux last died.
func LastDeadServer(snaps map[string]Snapshot, current string) string {
	last := ""
	for _, s := range snaps {
		// A stopped session's snapshot counts: its server still ran.
		if s.Server == current {
			continue
		}
		if newerServer(s.Server, last) {
			last = s.Server
		}
	}
	return last
}

// newerServer compares tmux start times, which are Unix seconds.
func newerServer(a, b string) bool {
	x, errA := strconv.ParseInt(a, 10, 64)
	y, errB := strconv.ParseInt(b, 10, 64)
	if errA != nil || errB != nil {
		return a > b
	}
	return x > y
}

// MoveDirs moves the pane folders in a session's snapshot, in the caller's
// transaction: move gives each its new place, with agent true for a pane
// in a window agentWindow says is an agent's. window, when set, gives each
// window its new name. It returns, for each pane, whether it is in an
// agent's window. agentWindow and window may be nil. A session with no
// snapshot keeps none; a session that doesn't exist fails the move.
func MoveDirs(tx sqlite.Tx, sessionID string, move func(dir string, agent bool) string,
	agentWindow func(window string) bool, window func(name string) string) (map[string]bool, error) {
	agentPane := map[string]bool{}
	var layout *string
	// Reads session beside snapshot to tell no snapshot from no session,
	// until the composer reads across owners (stage 5).
	if err := tx.QueryRow(`SELECT snapshot.layout FROM session
		LEFT JOIN snapshot ON snapshot.session_id = session.id WHERE session.id = ?`, sessionID).Scan(&layout); err != nil {
		return nil, err
	}
	if layout == nil {
		return agentPane, nil
	}
	snap := decode(*layout)
	if snap == nil {
		return agentPane, nil
	}
	for i := range snap.Windows {
		w := &snap.Windows[i]
		agent := agentWindow != nil && agentWindow(w.Name)
		for j := range w.Panes {
			p := &w.Panes[j]
			agentPane[p.ID] = agent
			p.Dir = move(p.Dir, agent)
		}
		if window != nil {
			w.Name = window(w.Name)
		}
	}
	data, err := json.Marshal(snap)
	if err != nil {
		return nil, err
	}
	_, err = tx.Exec(`UPDATE snapshot SET layout = ? WHERE session_id = ?`, string(data), sessionID)
	return agentPane, err
}
