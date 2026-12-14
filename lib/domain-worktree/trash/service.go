package trash

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"wisp/lib/common/errs"
	"wisp/lib/common/paths"
	"wisp/lib/common/qid"
	"wisp/lib/common/stdio"
	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-worktree/worktree"
)

// Worktree is the service wisp remove calls to delete a worktree's folder.
// It checks the policy first, as the caller ctx carries (actor.With), and
// refuses with no caller (check.ErrNoCaller): worktree/remove on w, a
// worktree of the task taskID, as w.AddedBy says; and worktree/force-remove
// too when force or allowUnpushed, as wisp remove checks them.
//
// Unless force, a worktree with unsaved work is a conflict
// (worktree.RefuseUnsaved, which names it name), checked again now, since
// work may have been done in it since remove first checked.
// allowUnpushed lets commits on a branch through.
//
// It moves the folder into trashDir, for Purge to delete, which is instant
// (Trash), and gives the entry it made there. Where the trash refuses, it
// removes the worktree here, with git worktree remove, then whatever git
// leaves behind (ignored files such as node_modules), and gives "". wisp
// deletes only inside the folder that holds trashDir, the tasks folder or
// the old root: a path outside it is left to git, and a folder git doesn't
// remove stays where it is.
func Worktree(ctx context.Context, taskID qid.Qid, w worktree.Worktree, name, trashDir string, force, allowUnpushed bool, now time.Time) (entry string, err error) {
	f := check.Facts{Task: string(taskID), Worktree: string(w.ID), AddedByTask: w.AddedBy.TaskID}
	if err := check.Check(ctx, "worktree", "remove", f); err != nil {
		return "", err
	}
	if force || allowUnpushed {
		if err := check.Check(ctx, "worktree", "force-remove", check.Facts{}); err != nil {
			return "", err
		}
	}
	if !force {
		if err := worktree.RefuseUnsaved(ctx, w.Path, name, allowUnpushed); err != nil {
			return "", err
		}
	}
	root := filepath.Dir(trashDir)
	if worktree.Exists(w.Path) && paths.Inside(w.Path, root) {
		entry, err := Trash(ctx, w.Path, trashDir, Label(w), now)
		if err == nil {
			return entry, nil
		}
		fmt.Fprintf(stdio.Stderr(ctx), "wisp: warning: couldn't move %s to the trash (%v); removing it here\n", w.Path, err)
	}
	if worktree.IsWorktree(w.Path) {
		if err := worktree.Remove(ctx, w.Path); err != nil {
			return "", errs.New(errs.Internal, "failed to remove worktree: %w", err)
		}
	}
	if worktree.Exists(w.Path) {
		if paths.Inside(w.Path, root) {
			if err := os.RemoveAll(w.Path); err != nil {
				fmt.Fprintf(stdio.Stderr(ctx), "wisp: warning: removing %s: %v\n", w.Path, err)
			}
		} else {
			fmt.Fprintf(stdio.Stderr(ctx), "wisp: left %s in place: it's outside %s\n", w.Path, root)
		}
	}
	return "", nil
}

// Label is what Worktree names w's trash entries by: <repo>-<name>.
func Label(w worktree.Worktree) string { return w.RepoName + "-" + w.Name }

// stamp is what Trash puts after an entry's label and a dash: the time,
// and -<n> when an entry of that second is there already.
var stamp = regexp.MustCompile(`^\d{8}-\d{6}(-\d+)?$`)

// EntriesOf are the entries in trashDir that Worktree would have made for
// w, whether or not it made them: its label, then Trash's stamp. A
// worktree of the same repo and name removed before has entries there
// too, until the purge deletes them.
func EntriesOf(trashDir string, w worktree.Worktree) []string {
	entries, err := os.ReadDir(trashDir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if rest, ok := strings.CutPrefix(e.Name(), Label(w)+"-"); ok && stamp.MatchString(rest) {
			out = append(out, filepath.Join(trashDir, e.Name()))
		}
	}
	return out
}

// PurgeCommand is wisp's _purge, which empties the trash, at background
// priority (taskpolicy -b, on macOS, when lookPath finds it), so the
// deletion doesn't slow down what you're doing.
func PurgeCommand(exe string, lookPath func(string) (string, error)) []string {
	if tp, err := lookPath("taskpolicy"); err == nil {
		return []string{tp, "-b", exe, "_purge"}
	}
	return []string{exe, "_purge"}
}

// StartPurge calls start, which starts a purge of the trashes dirs
// (Purge), when any of them holds an entry, and gives its error. An empty
// trash, or none, starts nothing.
func StartPurge(dirs []string, start func() error) error {
	for _, d := range dirs {
		if len(trashEntries(d)) > 0 {
			return start()
		}
	}
	return nil
}

// Dirs are the trashes wisp moves worktrees into, and the purge empties:
// the tasks folder's, and the old root's when there is one, where a
// worktree not yet migrated is trashed.
func Dirs(tasksDir, oldRoot string) []string {
	dirs := []string{filepath.Join(tasksDir, ".trash")}
	if oldRoot != "" {
		dirs = append(dirs, filepath.Join(oldRoot, ".trash"))
	}
	return dirs
}

// DirFor is the trash path is moved into: the one in its own root, so the
// move is a rename on the same disk.
func DirFor(tasksDir, oldRoot, path string) string {
	if paths.Inside(path, oldRoot) && !paths.Inside(path, tasksDir) {
		return filepath.Join(oldRoot, ".trash")
	}
	return filepath.Join(tasksDir, ".trash")
}
