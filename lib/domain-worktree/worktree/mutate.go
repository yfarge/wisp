package worktree

import (
	"database/sql"
	"fmt"
	"time"

	"wisp/lib/domain-worktree/worktree/internal/db"
	"wisp/lib/gateway/sqlite"
)

// Insert records a worktree in the caller's transaction and fills in its
// ID. It refuses a name already recorded in the same repo.
func Insert(tx sqlite.Tx, w *Worktree) error {
	taken, err := Recorded(tx, w.Repo, w.Name)
	if err != nil {
		return err
	}
	if taken {
		return fmt.Errorf("worktree '%s' already exists", w.Qualified())
	}
	id := NewID(w.CreatedAt)
	if err := db.New(tx).InsertWorktree(ctx, db.InsertWorktreeParams{
		ID: string(id), DisplayID: id.DisplayID(), Repo: w.Repo, RepoName: w.RepoName,
		Name: w.Name, Path: w.Path,
		Archived: flag(w.Archived), Adopted: flag(w.Adopted), Missing: flag(w.Missing),
		CreatedAt: sqlite.Stamp(w.CreatedAt),
	}); err != nil {
		return err
	}
	w.ID = id
	return nil
}

// Delete removes a worktree's row in the caller's transaction. The caller
// removes what points at it first: its setup runs (runs.DeleteFor) and its
// task_member row.
func Delete(tx sqlite.Execer, id ID) error {
	return db.New(tx).DeleteWorktree(ctx, string(id))
}

// SetPlace records a worktree's new name and path, for a rename or a move
// to another folder.
func SetPlace(tx sqlite.Execer, id ID, name, path string) error {
	return db.New(tx).SetWorktreePlace(ctx, db.SetWorktreePlaceParams{ID: string(id), Name: name, Path: path})
}

// SetArchived archives or brings back these worktrees.
func SetArchived(tx sqlite.Execer, ids []ID, archived bool) error {
	if len(ids) == 0 {
		return nil
	}
	return db.New(tx).SetWorktreesArchived(ctx, db.SetWorktreesArchivedParams{Archived: flag(archived), Ids: idStrings(ids)})
}

// Touch records activity in these worktrees; an older time than the one
// recorded changes nothing.
func Touch(tx sqlite.Execer, ids []ID, at time.Time) error {
	if len(ids) == 0 {
		return nil
	}
	return db.New(tx).TouchWorktrees(ctx, db.TouchWorktreesParams{
		At: sql.NullString{String: sqlite.Stamp(at), Valid: true}, Ids: idStrings(ids),
	})
}
