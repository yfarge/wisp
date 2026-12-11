package runs

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"os"

	"wisp/lib/common/errs"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-setup/ports"
	"wisp/lib/domain-setup/runs/internal/db"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/sqlite"
)

// The services wisp add's workflow calls. Each checks the policy first, as
// the caller ctx carries (actor.With), and refuses with no caller
// (check.ErrNoCaller).

// BeginIn records a new run of t's setup in tx, as Begin does, with its
// log in t.Logs, and fills in t.Number. tookBlock says it gave the task
// its number now: the block is then the run's to give back (DeleteRun).
// It checks task/setup on t's task.
func BeginIn(ctx context.Context, tx sqlite.Tx, t *Target) (id int64, tookBlock bool, err error) {
	if err := check.Check(ctx, "task", "setup", check.Facts{Task: string(t.TaskID)}); err != nil {
		return 0, false, err
	}
	if t.Logs == "" {
		return 0, false, errs.New(errs.Internal, "%s's setup run has no folder for its log", t.Label)
	}
	return begin(tx, t)
}

// DeleteRun deletes t's run id and its log, in tx, and gives the task's
// port block back when freeBlock (the run took it). A run already gone is
// done; another worktree's run is an error. It checks worktree/remove on
// t's worktree, as its record says who added it.
func DeleteRun(ctx context.Context, tx sqlite.Tx, t *Target, id int64, freeBlock bool) error {
	f := check.Facts{Task: string(t.TaskID), Worktree: string(t.ID)}
	rows, err := worktree.ForIDs(tx, []worktree.ID{t.ID})
	if err != nil {
		return err
	}
	f.AddedByTask = rows[t.ID].AddedBy.TaskID
	if err := check.Check(ctx, "worktree", "remove", f); err != nil {
		return err
	}
	q := db.New(tx)
	switch r, err := q.GetRun(background, id); {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return err
	case r.WorktreeID != string(t.ID):
		return errs.New(errs.Internal, "setup run %d is another worktree's, not %s's", id, t.Label)
	default:
		if err := q.DeleteRun(background, id); err != nil {
			return err
		}
		if err := os.Remove(r.LogPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	if freeBlock {
		return ports.Free(tx, t.TaskID)
	}
	return nil
}
