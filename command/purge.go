package command

import (
	"io"
	"os"
	"path/filepath"

	"wisp/config"
	"wisp/lib/common/errs"
	"wisp/lib/common/paths"
	"wisp/lib/domain-worktree/trash"
	"wisp/lib/gateway/process"
	"wisp/lib/gateway/sqlite"
)

// trashDir is where remove moves worktrees, for _purge to delete. It's
// inside the tasks folder, so the move is a rename on the same disk.
func trashDir(cfg *config.Config) string { return trashDirs(cfg)[0] }

// trashDirs are the trashes _purge empties: the tasks folder's, and the
// old root's when there is one, where a worktree not yet migrated is
// trashed.
func trashDirs(cfg *config.Config) []string {
	dirs := []string{filepath.Join(cfg.TasksDir, ".trash")}
	if cfg.OldRoot != "" {
		dirs = append(dirs, filepath.Join(cfg.OldRoot, ".trash"))
	}
	return dirs
}

// trashDirFor is the trash a path is moved into: the one in its own root.
func trashDirFor(cfg *config.Config, path string) string {
	if paths.Inside(path, cfg.OldRoot) && !paths.Inside(path, cfg.TasksDir) {
		return filepath.Join(cfg.OldRoot, ".trash")
	}
	return trashDir(cfg)
}

// purgeAll purges each trash in turn, returning the first failure. Tests
// replace it.
var purgeAll = func(cfg *config.Config, log io.Writer) error {
	var first error
	for _, d := range trashDirs(cfg) {
		if _, err := trash.Purge(d, log); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// purgeLog is the purge's log, in logs/ beside wisp.db.
func purgeLog() string { return stateLog("purge.log") }

// stateLog is a log file in wisp's state folder.
func stateLog(name string) string {
	return filepath.Join(filepath.Dir(sqlite.DefaultPath()), "logs", name)
}

// purgeCommand runs _purge at background priority (taskpolicy -b, on
// macOS) so the deletion doesn't slow down what you're doing.
func purgeCommand(exe string, lookPath func(string) (string, error)) []string {
	if tp, err := lookPath("taskpolicy"); err == nil {
		return []string{tp, "-b", exe, "_purge"}
	}
	return []string{exe, "_purge"}
}

// startPurge starts _purge, detached so it outlives this command and the
// terminal, when the trash holds anything.
func startPurge(cfg *config.Config) {
	pending := false
	for _, d := range trashDirs(cfg) {
		es, _ := os.ReadDir(d)
		for _, e := range es {
			if e.Name() != ".lock" {
				pending = true
			}
		}
	}
	if !pending {
		return
	}
	_ = process.SpawnDetached(purgeCommand(process.Self(), process.LookPath)) // best effort; the next remove tries again
}

// RunPurge is the internal _purge: it empties the trash, logging to
// purgeLog. If another purge is running, that one finishes the job.
// Agents may run it: it only deletes what a checked add or remove put in
// the trash, and add and remove start it, an agent's with CLAUDECODE.
// A purge that fails says why in its log, and fails quietly.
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
	if err := purgeAll(cfg, f); err != nil {
		return errs.Quiet(errs.Internal)
	}
	return nil
}
