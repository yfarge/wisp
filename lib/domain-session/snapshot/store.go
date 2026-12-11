package snapshot

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-session/snapshot/internal/db"
	"wisp/lib/gateway/sqlite"
)

// Public functions take no context yet; stage 7 threads one through.
var background = context.Background()

// activitySlack is how far the activity time may drift before an
// otherwise unchanged snapshot is written again.
const activitySlack = time.Minute

// Get reads a session's snapshot: nil when it has none.
func Get(st *sqlite.Store, sessionID qid.Qid) (*Snapshot, error) {
	return get(st.DB, sessionID)
}

func get(q sqlite.Tx, sessionID qid.Qid) (*Snapshot, error) {
	layout, err := db.New(q).GetSnapshotLayout(background, string(sessionID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return decode(layout), nil
}

// All reads every session's snapshot, by session id.
func All(st *sqlite.Store) (map[qid.Qid]Snapshot, error) {
	rows, err := db.New(st.DB).ListSnapshots(background)
	if err != nil {
		return nil, err
	}
	out := map[qid.Qid]Snapshot{}
	for _, r := range rows {
		if s := decode(r.Layout); s != nil {
			out[qid.Qid(r.SessionID)] = *s
		}
	}
	return out, nil
}

// Save stores a running session's snapshot when it changed, and clears
// stopped (session.SetStopped), in one transaction that reads the session
// and its snapshot too. It reports whether it wrote the snapshot. A
// session wisp doesn't know, or that's removed meanwhile, gets none.
func Save(st *sqlite.Store, sessionID qid.Qid, snap Snapshot) (bool, error) {
	save, err := saveParams(sessionID, snap)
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
	if err := db.New(tx).SaveSnapshot(background, save); err != nil {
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
func MarkGone(st *sqlite.Store, live map[qid.Qid]bool, server string) error {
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
func markGone(tx sqlite.Execer, sessions []session.Session, snaps map[qid.Qid]Snapshot, live map[qid.Qid]bool, server string) error {
	for _, s := range sessions {
		snap, ok := snaps[s.ID]
		if !ok || s.Stopped || live[s.ID] || snap.Server != server {
			continue
		}
		// A session removed since it was read has nothing left to mark.
		if err := session.SetStopped(tx, s.ID, true); err != nil && !errors.Is(err, session.ErrNoSession) {
			return err
		}
	}
	return nil
}

// LastDeadServer is the start time of the newest tmux server, other than
// current, that left snapshots of sessions it was running: the server that
// died last. Sessions an earlier server lost, and that weren't resumed
// since, weren't running when tmux last died.
func LastDeadServer(snaps map[qid.Qid]Snapshot, current string) string {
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
func MoveDirs(tx sqlite.Tx, sessionID qid.Qid, move func(dir string, agent bool) string,
	agentWindow func(window string) bool, window func(name string) string) (map[pane.ID]bool, error) {
	agentPane := map[pane.ID]bool{}
	// Reads session beside snapshot to tell no snapshot from no session,
	// until the composer reads across owners (stage 5).
	layout, err := db.New(tx).SnapshotLayoutOfSession(background, string(sessionID))
	if err != nil {
		return nil, err
	}
	if !layout.Valid {
		return agentPane, nil
	}
	snap := decode(layout.String)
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
	err = db.New(tx).SetSnapshotLayout(background, db.SetSnapshotLayoutParams{Layout: string(data), SessionID: string(sessionID)})
	return agentPane, err
}
