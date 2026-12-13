package worktree

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"

	"wisp/lib/common/errs"
	"wisp/lib/common/probe"
	"wisp/lib/common/qid"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/gateway/git"
	"wisp/lib/gateway/sqlite"
)

// The services wisp's add, remove and migrate call. Each checks the
// policy first, as the caller ctx carries (actor.With), and refuses with
// no caller (check.ErrNoCaller).

// Record records w in tx as a worktree of the task taskID, with the id the
// plan gave it (Insert). It checks task/add-repo on that task. Its member
// row is domain-task's.
func Record(ctx context.Context, tx sqlite.Tx, taskID qid.Qid, w *Worktree) error {
	if err := check.Check(ctx, "task", "add-repo", check.Facts{Task: string(taskID)}); err != nil {
		return err
	}
	return Insert(tx, w)
}

// Made is what Checkout made: the commit the new worktree is at, and
// whether its branch is new. Uncheckout reads it to undo only that. Found
// says Checkout found the worktree already there and made nothing: it
// can't tell whose that worktree is, so an undo must not remove it.
type Made struct {
	Head          string `json:"head"`
	BranchCreated bool   `json:"branch_created"`
	Found         bool   `json:"found,omitempty"`
}

// Checkout makes a worktree of the repo at repoDir, at path, on branch
// (CreateIn): the branch when it exists, else a new one from baseRef. It
// checks task/add-repo on the task taskID.
//
// A try whose git worktree add fails with the worktree made, as when a
// post-checkout hook fails, gives what it made, and prints git's failure
// on out as a warning.
//
// It may be tried again after a try that made the worktree, then failed:
// a worktree already at path on branch (CheckedOut) is given as it is,
// at its HEAD, with Found set and BranchCreated false: Checkout can't
// tell whether that try, or someone else, made it or the branch, so an
// undo keeps both. An add's
// worktree record, made before its checkout, keeps any other wisp add from
// making one there meanwhile.
func Checkout(ctx context.Context, taskID qid.Qid, repoDir, path, branch, baseRef string, out io.Writer) (Made, error) {
	if err := check.Check(ctx, "task", "add-repo", check.Facts{Task: string(taskID)}); err != nil {
		return Made{}, err
	}
	if CheckedOut(path, branch) == probe.Happened {
		head, err := git.Commit(ctx, path, "HEAD")
		if err != nil {
			return Made{}, fmt.Errorf("reading the worktree %s's HEAD: %w", path, err)
		}
		return Made{Head: head, Found: true}, nil
	}
	created := !git.LocalBranchExists(ctx, repoDir, branch)
	if err := CreateIn(ctx, repoDir, path, branch, baseRef); err != nil {
		// git worktree add exits non-zero when a post-checkout hook fails,
		// with the worktree made: this try made it, so it is given as made,
		// and git's failure is a warning.
		if !Exists(path) || CheckedOut(path, branch) != probe.Happened {
			return Made{}, err
		}
		fmt.Fprintf(out, "wisp: warning: git made the worktree %s, but failed after: %v\n", path, err)
	}
	head, err := git.Commit(ctx, path, "HEAD")
	if err != nil {
		return Made{BranchCreated: created}, fmt.Errorf("reading the new worktree %s's HEAD: %w", path, err)
	}
	return Made{Head: head, BranchCreated: created}, nil
}

// CheckedOut is Checkout's probe: Happened when path is a worktree on
// branch, NotHappened when nothing is at path, and Unknown for anything
// else (a plain folder, a worktree on another branch, a path it can't read).
func CheckedOut(path, branch string) probe.Outcome {
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		return probe.NotHappened
	} else if err != nil {
		return probe.Unknown
	}
	if IsLinked(path) && Branch(path) == branch {
		return probe.Happened
	}
	return probe.Unknown
}

// Uncheckout removes a worktree an add made: a conflict when it has
// changes or its HEAD isn't m.Head; its branch only when m.BranchCreated
// and the branch is still at m.Head. discard moves the worktree's folder
// out of path, as add's undo moves it into the trash, so files that
// .gitignore lists inside it, which no change check sees, aren't deleted
// with it; git then forgets the worktree. A nil discard removes it with
// git worktree remove --force, ignored files and all, as a run from
// before the trash did.
//
// It checks worktree/remove on the worktree id of the task taskID, added
// by the task addedByTask ("" for the user): what the worktree's record
// says, which the caller reads while it has it. A worktree already gone is
// undone: git forgets it, and its branch goes as above. So it may be
// called again after it moved the folder.
func Uncheckout(ctx context.Context, taskID qid.Qid, id ID, addedByTask, repoDir, path, branch string, m Made, discard func(path string) error) error {
	f := check.Facts{Task: string(taskID), Worktree: string(id), AddedByTask: addedByTask}
	if err := check.Check(ctx, "worktree", "remove", f); err != nil {
		return err
	}
	if Exists(path) {
		if err := unchanged(ctx, path, branch, m); err != nil {
			return err
		}
		if discard == nil {
			if err := git.WorktreeRemove(ctx, path); err != nil {
				return fmt.Errorf("removing the worktree %s: %w", path, err)
			}
		} else if err := discard(path); err != nil {
			return fmt.Errorf("moving the worktree %s into the trash: %w", path, err)
		}
	}
	ForgetMissing(ctx, repoDir, path)
	if !m.BranchCreated {
		return nil
	}
	if at, err := git.Commit(ctx, repoDir, "refs/heads/"+branch); err != nil || at != m.Head {
		return nil // gone already, or it has commits since: kept
	}
	if out, err := git.DeleteBranch(ctx, repoDir, branch); err != nil {
		return fmt.Errorf("deleting the branch %s: %w: %s", branch, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// unchanged is nil when the worktree at path is as Checkout made it: a
// linked worktree on branch, at m.Head, with no changes. Else a conflict
// saying what changed.
func unchanged(ctx context.Context, path, branch string, m Made) error {
	if !IsLinked(path) {
		return errs.New(errs.Conflict, "%s isn't the worktree wisp made", path)
	}
	if got := Branch(path); got != branch {
		return errs.New(errs.Conflict, "%s is on %s, not %s", path, got, branch)
	}
	head, err := git.Commit(ctx, path, "HEAD")
	if err != nil {
		return fmt.Errorf("reading %s's HEAD: %w", path, err)
	}
	if head != m.Head {
		return errs.New(errs.Conflict, "%s has commits wisp didn't make", path)
	}
	changes, err := git.StatusPorcelain(ctx, path)
	if err != nil {
		return fmt.Errorf("reading %s's changes: %w", path, err)
	}
	if len(strings.TrimSpace(string(changes))) > 0 {
		return errs.New(errs.Conflict, "%s has changes", path)
	}
	return nil
}

// removeFacts are what worktree/remove asks of w, a worktree of the task
// taskID: its task, and the task whose agent added it ("" for the user, or
// when not known).
func removeFacts(taskID qid.Qid, w Worktree) check.Facts {
	return check.Facts{Task: string(taskID), Worktree: string(w.ID), AddedByTask: w.AddedBy.TaskID}
}

// Gone is remove's probe that a worktree's folder went: Happened when
// nothing is at path, NotHappened when something is, and Unknown when it
// can't tell.
func Gone(path string) probe.Outcome {
	switch _, err := os.Lstat(path); {
	case errors.Is(err, fs.ErrNotExist):
		return probe.Happened
	case err != nil:
		return probe.Unknown
	}
	return probe.NotHappened
}

// Forget makes git in the repo at repoDir forget w, a worktree of the task
// taskID whose folder is gone (ForgetMissing): one deleted by hand, or
// trashed while its .git file pointed elsewhere. Its branch is then free,
// and a worktree of the same name can be made again. A repo not found ("")
// has nothing to forget. It checks worktree/remove on w, as w.AddedBy says.
func Forget(ctx context.Context, taskID qid.Qid, w Worktree, repoDir string) error {
	if err := check.Check(ctx, "worktree", "remove", removeFacts(taskID, w)); err != nil {
		return err
	}
	if repoDir != "" {
		ForgetMissing(ctx, repoDir, w.Path)
	}
	return nil
}

// Forgotten is Forget's probe: NotHappened while git in the repo at
// repoDir still records a worktree at path whose folder is gone, else
// Happened. A repo not found ("") has nothing to forget.
func Forgotten(ctx context.Context, repoDir, path string) probe.Outcome {
	if repoDir != "" && missingRegistration(ctx, repoDir, path) != "" {
		return probe.NotHappened
	}
	return probe.Happened
}

// DeleteBranch deletes branch, w's, from the repo at repoDir, but only
// when it's merged (DeleteMergedBranch); the error says why it was kept.
// w is a worktree of the task taskID. It checks worktree/remove on w, as
// w.AddedBy says.
func DeleteBranch(ctx context.Context, taskID qid.Qid, w Worktree, repoDir, branch, base string) error {
	if err := check.Check(ctx, "worktree", "remove", removeFacts(taskID, w)); err != nil {
		return err
	}
	return DeleteMergedBranch(ctx, repoDir, branch, base)
}

// DeleteRecord deletes w's row in tx (Delete); a row already gone is
// done. What points at it goes first: its member row (domain-task's) and
// its setup runs (domain-setup's). w is a worktree of the task taskID. It
// checks worktree/remove on w, as its row says who added it.
func DeleteRecord(ctx context.Context, tx sqlite.Tx, taskID qid.Qid, w Worktree) error {
	rows, err := ForIDs(tx, []ID{w.ID})
	if err != nil {
		return err
	}
	row, ok := rows[w.ID]
	if ok {
		w.AddedBy = row.AddedBy
	}
	if err := check.Check(ctx, "worktree", "remove", removeFacts(taskID, w)); err != nil {
		return err
	}
	if !ok {
		return nil
	}
	return Delete(tx, w.ID)
}

// Repair tells git that the worktree at from moved to to (git worktree
// repair), as wisp migrate and wisp rename move a task's folder, and as
// their undo moves it back. A folder at to that holds no linked worktree,
// or none, is left as it is. The repo is found through git's record of
// the worktree (repoOf); one not found is not_found. It checks task/<why>
// on the task taskID.
func Repair(ctx context.Context, why check.Why, taskID qid.Qid, from, to string) error {
	if err := check.CheckWhy(ctx, why, string(taskID)); err != nil {
		return err
	}
	if !IsLinked(to) {
		return nil
	}
	repo := repoOf(ctx, from, to)
	if repo == "" {
		return errs.New(errs.NotFound, "can't find the repo of %s, so git couldn't follow its move to %s", from, to)
	}
	if out, err := git.WorktreeRepair(ctx, repo, to); err != nil {
		return fmt.Errorf("git couldn't follow the move of %s to %s: %s", from, to, strings.TrimSpace(string(out)))
	}
	return nil
}

// RenameBranch renames the branch from to to in the repo at repoDir (git
// branch -m), as wisp rename --branch renames a task's branch; git moves
// a worktree that has it checked out to the new name. A branch to with
// no branch from is renamed already, so it is safe to run again. Its
// error is git's first line. It checks task/rename on the task taskID.
func RenameBranch(ctx context.Context, taskID qid.Qid, repoDir, from, to string) error {
	if err := check.CheckWhy(ctx, check.Rename, string(taskID)); err != nil {
		return err
	}
	if !git.ShowRefExists(ctx, repoDir, "refs/heads/"+from) && git.ShowRefExists(ctx, repoDir, "refs/heads/"+to) {
		return nil
	}
	out, err := git.RenameBranch(ctx, repoDir, from, to)
	if err == nil {
		return nil
	}
	if msg, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n"); msg != "" {
		return errors.New(msg)
	}
	return err
}
