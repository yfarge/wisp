package runs

import (
	"database/sql"
	"encoding/json"
	"time"

	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-setup/runs/internal/db"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/sqlite"
)

// fromRow reads a run's row. A NULL pane_id reads as "", a NULL
// lockfile_hashes as no hashes, and a started_at or finished_at that isn't a
// time as the zero time.
func fromRow(r db.SetupRun) Run {
	run := Run{
		ID: r.ID, WorktreeID: worktree.ID(r.WorktreeID), PaneID: pane.ID(sqlite.Text(r.PaneID)),
		LogPath: r.LogPath, LockfileHashes: map[string]string{},
	}
	run.StartedAt, _ = time.Parse(time.RFC3339Nano, r.StartedAt)
	if r.FinishedAt.Valid {
		t, _ := time.Parse(time.RFC3339Nano, r.FinishedAt.String)
		run.FinishedAt = &t
	}
	if r.ExitCode.Valid {
		c := int(r.ExitCode.Int64)
		run.ExitCode = &c
	}
	if r.LockfileHashes.Valid {
		_ = json.Unmarshal([]byte(r.LockfileHashes.String), &run.LockfileHashes)
	}
	return run
}

// beginParams is a new run's row: it starts with no pane, no finish and no
// hashes.
func beginParams(worktreeID worktree.ID, started time.Time, logPath string) db.BeginRunParams {
	return db.BeginRunParams{WorktreeID: string(worktreeID), StartedAt: sqlite.Stamp(started), LogPath: logPath}
}

// setPaneParams is the pane a run is recorded in.
func setPaneParams(id int64, paneID pane.ID) db.SetRunPaneParams {
	return db.SetRunPaneParams{ID: id, PaneID: sql.NullString{String: string(paneID), Valid: true}}
}

// finishParams is how a run ended. Hashes are recorded only on success; nil
// stores NULL.
func finishParams(id int64, finished time.Time, code int, hashes map[string]string) db.FinishRunParams {
	p := db.FinishRunParams{
		ID: id, FinishedAt: sql.NullString{String: sqlite.Stamp(finished), Valid: true},
		ExitCode: sql.NullInt64{Int64: int64(code), Valid: true},
	}
	if hashes != nil {
		b, _ := json.Marshal(hashes)
		p.LockfileHashes = sql.NullString{String: string(b), Valid: true}
	}
	return p
}
