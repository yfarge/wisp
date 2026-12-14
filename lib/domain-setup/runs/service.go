package runs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"

	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-setup/ports"
	"wisp/lib/domain-setup/runs/internal/db"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/scripts"
	"wisp/lib/gateway/sqlite"
)

// The services wisp's add, remove and rename call. Each checks the policy first, as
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

// TeardownTarget is a worktree wisp remove tears down, as read before
// anything changes: the worktree, with who added it, and its task; the
// folder teardown runs in (the worktree while it's there); its commands,
// each global then repo (config's TeardownFor); and the variables they
// get. wisp rename's hooks (RunRenameHooks) take one too: its commands
// are the after-worktree-rename hooks, run in the worktree.
type TeardownTarget struct {
	Worktree worktree.Worktree
	TaskID   qid.Qid
	Dir      string
	Commands []string
	Env      scripts.Env
}

// facts are what worktree/remove asks of w's worktree: its task, and the
// task whose agent added it ("" for the user, or when not known).
func (w TeardownTarget) facts() check.Facts {
	return check.Facts{Task: string(w.TaskID), Worktree: string(w.Worktree.ID), AddedByTask: w.Worktree.AddedBy.TaskID}
}

// Teardown runs w's teardown commands in turn, in w.Dir, with its
// variables, through scripts.RunContext: in a process group of their own,
// with no terminal input, ended past ctx's deadline. It stops at the first
// that fails, and its error names that command. It checks worktree/remove
// on w's worktree, as w.Worktree.AddedBy says.
func Teardown(ctx context.Context, w TeardownTarget) error {
	if err := check.Check(ctx, "worktree", "remove", w.facts()); err != nil {
		return err
	}
	return scripts.RunContext(ctx, "teardown", w.Commands, nil, w.Dir, w.Env)
}

// DeleteRunsFor deletes w's worktree's setup runs in tx, as its record
// goes; their status rows go with them (status.setup_run_id cascades).
// Their logs are RemoveLogs' job, before the transaction. It checks
// worktree/remove on w's worktree, as w.Worktree.AddedBy says.
func DeleteRunsFor(ctx context.Context, tx sqlite.Execer, w TeardownTarget) error {
	if err := check.Check(ctx, "worktree", "remove", w.facts()); err != nil {
		return err
	}
	return db.New(tx).DeleteRunsOf(background, string(w.Worktree.ID))
}

// RemoveLogFiles deletes w's worktree's setup files, as LogFiles named
// them before its runs' rows went; a file gone already is done. It checks
// worktree/remove on w's worktree, as w.Worktree.AddedBy says.
func RemoveLogFiles(ctx context.Context, w TeardownTarget, files []string) error {
	if err := check.Check(ctx, "worktree", "remove", w.facts()); err != nil {
		return err
	}
	var failed []error
	for _, f := range files {
		if err := os.Remove(f); err != nil && !errors.Is(err, fs.ErrNotExist) {
			failed = append(failed, err)
		}
	}
	return errors.Join(failed...)
}

// RenameHook is the hook wisp rename runs in each of the task's
// worktrees, once it has renamed the task.
const RenameHook = "after-worktree-rename"

// RunRenameHooks runs w's commands, the after-worktree-rename hooks, in
// turn, in w.Dir, with its variables and WISP_OLD_NAME, through
// scripts.RunContext: in a process group of their own, with no terminal
// input (scripts.InBackground), ended past ctx's deadline. A hook that
// fails is a warning on out, naming the worktree by its new name, as it
// always was: the rename is done. It checks task/rename on w's task.
func RunRenameHooks(ctx context.Context, w TeardownTarget, oldName, newName string, out io.Writer) error {
	if err := check.CheckWhy(ctx, check.Rename, string(w.TaskID)); err != nil {
		return err
	}
	env := w.Env
	env.OldName = oldName
	if err := scripts.RunContext(scripts.InBackground(ctx), RenameHook, w.Commands, nil, w.Dir, env); err != nil {
		renamed := w.Worktree
		renamed.Name = newName
		fmt.Fprintf(out, "wisp: warning: %s: %v\n", renamed.Qualified(), err)
	}
	return nil
}
