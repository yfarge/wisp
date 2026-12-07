package command

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"wisp/config"
	"wisp/store"
	"wisp/worktree"
)

// trashDir is where remove moves worktrees, for _purge to delete. It's
// inside worktree_dir, so the move is a rename on the same disk.
func trashDir(cfg *config.Config) string { return filepath.Join(cfg.WorktreeDir, ".trash") }

// purgeLog is the purge's log, in logs/ beside wisp.db.
func purgeLog() string { return stateLog("purge.log") }

// stateLog is a log file in wisp's state folder.
func stateLog(name string) string {
	return filepath.Join(filepath.Dir(store.DefaultPath()), "logs", name)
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
	es, err := os.ReadDir(trashDir(cfg))
	if err != nil {
		return
	}
	pending := false
	for _, e := range es {
		if e.Name() != ".lock" {
			pending = true
		}
	}
	if !pending {
		return
	}
	argv := purgeCommand(exe(), exec.LookPath)
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err == nil {
		cmd.Process.Release()
	}
}

// RunPurge is the internal _purge: it empties the trash, logging to
// purgeLog. If another purge is running, that one finishes the job.
func RunPurge(args []string) {
	cfg, err := config.Load()
	if err != nil {
		fatal("failed to load config: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(purgeLog()), 0o700); err != nil {
		fatal("%v", err)
	}
	f, err := os.OpenFile(purgeLog(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		fatal("%v", err)
	}
	defer f.Close()
	if _, err := worktree.Purge(trashDir(cfg), f); err != nil {
		os.Exit(1)
	}
}
