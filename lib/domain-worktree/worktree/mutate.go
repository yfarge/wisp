package worktree

import (
	"fmt"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/gateway/sqlite"
)

// Insert records a worktree in the caller's transaction and fills in its
// ID. It refuses a name already recorded in the same repo.
//
// legacyTaskID is written to worktree.task_id, which is NOT NULL until
// migration 15 drops it. Nothing reads it; task_member says which task a
// worktree is in.
func Insert(tx sqlite.Tx, w *Worktree, legacyTaskID string) error {
	taken, err := Recorded(tx, w.Repo, w.Name)
	if err != nil {
		return err
	}
	if taken {
		return fmt.Errorf("worktree '%s' already exists", w.Qualified())
	}
	id := qid.NewDisplayID()
	if _, err := tx.Exec(`INSERT INTO worktree
		(id, task_id, repo, repo_name, name, path, archived, adopted, missing, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, legacyTaskID, w.Repo, w.RepoName, w.Name, w.Path,
		w.Archived, w.Adopted, w.Missing, sqlite.Stamp(w.CreatedAt)); err != nil {
		return err
	}
	w.ID = id
	return nil
}

// Delete removes a worktree's row in the caller's transaction. The caller
// removes what points at it first: its setup runs (runs.DeleteFor) and its
// task_member row.
func Delete(tx sqlite.Execer, id string) error {
	_, err := tx.Exec("DELETE FROM worktree WHERE id = ?", id)
	return err
}

// SetPlace records a worktree's new name and path, for a rename or a move
// to another folder.
func SetPlace(tx sqlite.Execer, id, name, path string) error {
	_, err := tx.Exec("UPDATE worktree SET name = ?, path = ? WHERE id = ?", name, path, id)
	return err
}

// SetArchived archives or brings back these worktrees.
func SetArchived(tx sqlite.Execer, ids []string, archived bool) error {
	if len(ids) == 0 {
		return nil
	}
	in, args := inIDs(ids)
	_, err := tx.Exec("UPDATE worktree SET archived = ? WHERE id "+in, append([]any{archived}, args...)...)
	return err
}

// Touch records activity in these worktrees; an older time than the one
// recorded changes nothing.
func Touch(tx sqlite.Execer, ids []string, at time.Time) error {
	if len(ids) == 0 {
		return nil
	}
	stamp := sqlite.Stamp(at)
	in, args := inIDs(ids)
	_, err := tx.Exec(`UPDATE worktree SET last_activity_at = ?
		WHERE id `+in+` AND (last_activity_at IS NULL OR last_activity_at < ?)`,
		append(append([]any{stamp}, args...), stamp)...)
	return err
}
