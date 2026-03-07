package command

import (
	"fmt"
	"os"
	"path/filepath"

	"wt/internal/branch"
	"wt/internal/config"
	"wt/internal/log"
	"wt/internal/tmux"
	"wt/internal/worktree"
)

func RunResume(args []string) {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: wt resume <branch-name>")
		os.Exit(1)
	}

	branchName := args[0]

	cfg, err := config.Load()
	if err != nil {
		fatal("failed to load config: %v", err)
	}

	sessionName := sanitizeName(branchName)
	dirName := sanitizeName(branchName)
	wtPath := filepath.Join(cfg.WorktreeDir, dirName)

	log.Debug("resuming session", "branch", branchName, "session", sessionName, "path", wtPath)

	if !branch.Exists(branchName) {
		fatal("branch %s does not exist", branchName)
	}

	if !worktree.Exists(wtPath) {
		fatal("worktree %s does not exist", wtPath)
	}

	setupTmuxSession(sessionName, wtPath, cfg.Windows)

	if err := tmux.AttachOrSwitch(sessionName); err != nil {
		fatal("failed to attach to tmux session: %v", err)
	}
}
