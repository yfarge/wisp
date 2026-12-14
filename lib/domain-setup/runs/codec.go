package runs

import (
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-setup/runs/internal/db"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/sqlite"
)

// fromRow reads a run's row. A NULL pane_id reads as "", a NULL
// lockfile_hashes as no hashes, and a started_at or finished_at that isn't a
// time as the zero time: the old code ignored that error too.
func fromRow(r db.SetupRun) Run {
	run := Run{
		ID: ID(r.ID), WorktreeID: worktree.ID(r.WorktreeID), PaneID: pane.ID(sqlite.Text(r.PaneID)),
		LogPath: r.LogPath, LockfileHashes: map[string]string{},
	}
	run.StartedAt, _ = sqlite.ParseTime(r.StartedAt)
	if r.FinishedAt.Valid {
		t, _ := sqlite.ParseTime(r.FinishedAt.String)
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

// beginParams is a new run's row, id with its display id: it starts with
// no pane, no script, no finish and no hashes. Its seq is the query's.
func beginParams(id ID, worktreeID worktree.ID, started time.Time, logPath string) db.BeginRunParams {
	return db.BeginRunParams{ID: string(id), DisplayID: id.DisplayID(), WorktreeID: string(worktreeID),
		StartedAt: sqlite.Stamp(started), LogPath: logPath}
}

// setPaneParams is the pane a run is recorded in.
func setPaneParams(id ID, paneID pane.ID) db.SetRunPaneParams {
	return db.SetRunPaneParams{ID: string(id), PaneID: sqlite.Value(string(paneID))}
}

// scriptParams is the commands a run runs, one per line.
func scriptParams(id ID, cmds []string) db.SetRunScriptParams {
	return db.SetRunScriptParams{ID: string(id), Script: sqlite.Value(strings.Join(cmds, "\n"))}
}

// finishParams is how a run ended. Hashes are recorded only on success; nil
// stores NULL.
func finishParams(id ID, finished time.Time, code int, hashes map[string]string) db.FinishRunParams {
	p := db.FinishRunParams{
		ID: string(id), FinishedAt: sqlite.Value(sqlite.Stamp(finished)),
		ExitCode: sql.NullInt64{Int64: int64(code), Valid: true},
	}
	if hashes != nil {
		b, _ := json.Marshal(hashes)
		p.LockfileHashes = sqlite.Value(string(b))
	}
	return p
}
