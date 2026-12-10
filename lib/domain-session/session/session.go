package session

import (
	"database/sql"
	"encoding/json"
	"strconv"
	"time"

	"wisp/lib/domain-session/snapshot"
	"wisp/lib/gateway/sqlite"
)

// Row is a session's restore state.
type Row struct {
	ID         string
	Name       string // tmux name
	Folder     string
	Snapshot   *snapshot.Snapshot
	SnapshotAt time.Time
	Stopped    bool
}

// activitySlack is how far the activity time may drift before an
// otherwise unchanged snapshot is written again.
const activitySlack = time.Minute

// Save stores a running session's snapshot when it changed, and clears
// stopped. It reports whether it wrote the snapshot.
func Save(st *sqlite.Store, sessionID string, snap snapshot.Snapshot) (bool, error) {
	cur, err := Get(st, sessionID)
	if err != nil {
		return false, err
	}
	if cur.Snapshot != nil && cur.Snapshot.Same(snap) && snap.Activity.Sub(cur.Snapshot.Activity) < activitySlack {
		if cur.Stopped {
			_, err := st.DB.Exec(`UPDATE task SET stopped = 0 WHERE id = ?`, sessionID)
			return false, err
		}
		return false, nil
	}
	data, err := json.Marshal(snap)
	if err != nil {
		return false, err
	}
	_, err = st.DB.Exec(`UPDATE task SET snapshot = ?, snapshot_at = ?, stopped = 0 WHERE id = ?`,
		string(data), sqlite.Now(), sessionID)
	return err == nil, err
}

// MoveSnapshotDirs moves the pane folders in a session's snapshot, in the
// caller's transaction: move gives each its new place, with agent true for
// a pane in a window agentWindow says is an agent's. window, when set,
// gives each window its new name. It returns, for each pane, whether it is
// in an agent's window. agentWindow and window may be nil.
func MoveSnapshotDirs(tx sqlite.Tx, sessionID string, move func(dir string, agent bool) string,
	agentWindow func(window string) bool, window func(name string) string) (map[string]bool, error) {
	agentPane := map[string]bool{}
	var raw *string
	if err := tx.QueryRow("SELECT snapshot FROM task WHERE id = ?", sessionID).Scan(&raw); err != nil {
		return nil, err
	}
	if raw != nil {
		var snap snapshot.Snapshot
		if json.Unmarshal([]byte(*raw), &snap) == nil {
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
			b, _ := json.Marshal(snap)
			s := string(b)
			raw = &s
		}
	}
	_, err := tx.Exec("UPDATE task SET snapshot = ? WHERE id = ?", raw, sessionID)
	return agentPane, err
}

// MarkGone marks stopped the sessions that the same tmux server (server is
// its start time) had and no longer has: they were stopped on purpose. A
// session last seen by another server died with it and stays restorable.
// live holds the running sessions' ids (@ws_session), not their names: a
// session renamed in tmux still runs.
func MarkGone(st *sqlite.Store, live map[string]bool, server string) error {
	rows, err := All(st)
	if err != nil {
		return err
	}
	for _, r := range rows {
		if r.Snapshot == nil || r.Stopped || live[r.ID] || r.Snapshot.Server != server {
			continue
		}
		if _, err := st.DB.Exec(`UPDATE task SET stopped = 1 WHERE id = ?`, r.ID); err != nil {
			return err
		}
	}
	return nil
}

// Get reads one session.
func Get(st *sqlite.Store, id string) (Row, error) {
	rows, err := query(st, `WHERE id = ?`, id)
	if err != nil || len(rows) == 0 {
		return Row{}, err
	}
	return rows[0], nil
}

// All reads every session.
func All(st *sqlite.Store) ([]Row, error) { return query(st, ``) }

func query(st *sqlite.Store, where string, args ...any) ([]Row, error) {
	rs, err := st.DB.Query(`SELECT id, tmux_name, folder, snapshot, COALESCE(snapshot_at, ''), stopped FROM task `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []Row
	for rs.Next() {
		var r Row
		var snap sql.NullString
		var at string
		if err := rs.Scan(&r.ID, &r.Name, &r.Folder, &snap, &at, &r.Stopped); err != nil {
			return nil, err
		}
		if snap.Valid {
			var s snapshot.Snapshot
			if json.Unmarshal([]byte(snap.String), &s) == nil {
				r.Snapshot = &s
			}
		}
		r.SnapshotAt, _ = time.Parse(time.RFC3339Nano, at)
		out = append(out, r)
	}
	return out, rs.Err()
}

// LastDeadServer is the start time of the newest tmux server, other than
// current, that left snapshots of sessions it was running: the server that
// died last. Sessions an earlier server lost, and that weren't resumed
// since, weren't running when tmux last died.
func LastDeadServer(rows []Row, current string) string {
	last := ""
	for _, r := range rows {
		// A stopped session's snapshot counts: its server still ran.
		if r.Snapshot == nil || r.Snapshot.Server == current {
			continue
		}
		if newerServer(r.Snapshot.Server, last) {
			last = r.Snapshot.Server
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
