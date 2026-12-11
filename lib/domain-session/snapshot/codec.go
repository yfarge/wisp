package snapshot

import (
	"encoding/json"

	"wisp/lib/common/qid"
	"wisp/lib/domain-session/snapshot/internal/db"
	"wisp/lib/gateway/sqlite"
)

// decode reads a stored layout; one that doesn't parse is no snapshot.
func decode(layout string) *Snapshot {
	var s Snapshot
	if json.Unmarshal([]byte(layout), &s) != nil {
		return nil
	}
	return &s
}

// saveParams is the row Save writes for a session's snapshot, taken now.
func saveParams(sessionID qid.Qid, snap Snapshot) (db.SaveSnapshotParams, error) {
	data, err := json.Marshal(snap)
	if err != nil {
		return db.SaveSnapshotParams{}, err
	}
	return db.SaveSnapshotParams{SessionID: string(sessionID), Layout: string(data), TakenAt: sqlite.Now()}, nil
}
