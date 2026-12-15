package command

import (
	"io"
	"os"
	"path/filepath"

	"wisp/config"
	"wisp/lib/client"
	"wisp/lib/common/errs"
	taskconfig "wisp/lib/domain-task/config"
	worktreeconfig "wisp/lib/domain-worktree/config"
	"wisp/lib/domain-worktree/trash"
)

// trashDir is where remove moves worktrees, for _purge to delete. It's
// inside the tasks folder, so the move is a rename on the same disk.
func trashDir(tasks taskconfig.Section, worktrees worktreeconfig.Section) string {
	return trashDirs(tasks, worktrees)[0]
}

// trashDirs are the trashes _purge empties (trash.Dirs).
func trashDirs(tasks taskconfig.Section, worktrees worktreeconfig.Section) []string {
	return trash.Dirs(tasks.TasksDir, worktrees.OldRoot)
}

// purgeAll purges each trash in turn, returning the first failure. Tests
// replace it.
var purgeAll = func(dirs []string, log io.Writer) error {
	var first error
	for _, d := range dirs {
		if _, err := trash.Purge(d, log); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// purgeLog is the purge's log, in logs/ beside wisp.db.
func purgeLog() string { return stateLog("purge.log") }

// stateLog is a log file in logs/ in wisp's state folder. With no
// XDG_STATE_HOME and no home folder, the folder is relative, as the
// store's is.
func stateLog(name string) string {
	p, err := client.DefaultPaths()
	if err != nil {
		p = client.PathsIn(filepath.Join(".local", "state", "wisp"))
	}
	return p.LogFile(name)
}

// RunPurge is the internal _purge: it empties the trash, logging to
// purgeLog. If another purge is running, that one finishes the job.
// Only wispd runs it, as its purge chore's child at background priority
// (7b-5 F10); agents may run it too: it only deletes what a checked add
// or remove put in the trash. A purge that fails says why in its log, and
// fails quietly.
func RunPurge(args []string) error {
	cfg, err := config.Load()
	if err != nil {
		return errs.New(errs.Internal, "failed to load config: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(purgeLog()), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(purgeLog(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	s := cfg.Sections()
	if err := purgeAll(trashDirs(s.Task, s.Worktree), f); err != nil {
		return errs.Quiet(errs.Internal)
	}
	return nil
}
