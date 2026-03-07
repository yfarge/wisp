package command

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"wt/internal/branch"
	"wt/internal/config"
	"wt/internal/log"
	"wt/plugin"
	"wt/internal/tmux"
	"wt/internal/worktree"
)

func RunDelete(args []string) {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: wt delete <branch-name>")
		os.Exit(1)
	}

	branchName := args[0]

	// Load config
	cfg, err := config.Load()
	if err != nil {
		fatal("failed to load config: %v", err)
	}

	// Initialize plugin manager
	mgr, err := plugin.NewManager()
	if err != nil {
		fatal("failed to initialize plugins: %v", err)
	}

	sessionName := sanitizeName(branchName)
	dirName := sanitizeName(branchName)
	wtPath := filepath.Join(cfg.WorktreeDir, dirName)

	log.Debug("deleting worktree session", "branch", branchName, "session", sessionName, "path", wtPath)

	// Move to main repo root so CWD survives worktree removal
	gitCommonDir, err := exec.Command("git", "rev-parse", "--path-format=absolute", "--git-common-dir").Output()
	if err != nil {
		fatal("not inside a git repository")
	}
	repoRoot := filepath.Dir(strings.TrimSpace(string(gitCommonDir)))
	if err := os.Chdir(repoRoot); err != nil {
		fatal("failed to chdir to repo root: %v", err)
	}
	log.Debug("switched to repo root", "path", repoRoot)

	// 1. Check if branch has been merged (git-spice style ancestry check against origin/HEAD)
	isMerged := branch.IsMerged(branchName)
	deleteBranch := false

	if isMerged {
		fmt.Printf("wt: branch %s has been merged\n", branchName)
		deleteBranch = true
	} else {
		fmt.Printf("Branch %s has unmerged changes. Delete anyway? [y/N] ", branchName)
		var answer string
		fmt.Scanln(&answer)
		answer = strings.ToLower(strings.TrimSpace(answer))
		if answer == "y" || answer == "yes" {
			deleteBranch = true
		}
	}

	// 2. Remove worktree (--force: session processes may have dirty files)
	if err := worktree.Remove(wtPath); err != nil {
		fatal("failed to remove worktree: %v", err)
	}
	log.Debug("removed worktree", "path", wtPath)

	// Hook: after-worktree-remove
	if err := mgr.RunHook(&plugin.HookContext{
		HookName:     "after-worktree-remove",
		BranchName:   branchName,
		WorktreePath: wtPath,
		SessionName:  sessionName,
	}); err != nil {
		fatal("%v", err)
	}

	// 3. Delete branch if confirmed
	if deleteBranch {
		// Hook: before-branch-delete — lets plugins clean up (e.g. gs branch untrack)
		if err := mgr.RunHook(&plugin.HookContext{
			HookName:   "before-branch-delete",
			BranchName: branchName,
		}); err != nil {
			fatal("%v", err)
		}

		if err := branch.Delete(branchName); err != nil {
			fatal("failed to delete branch: %v", err)
		}
		fmt.Printf("wt: deleted session, worktree, and branch for %s\n", branchName)
	} else {
		fmt.Printf("wt: deleted session and worktree for %s (kept branch)\n", branchName)
	}

	// 4. Kill tmux session last — terminal stays alive for all output above
	if tmux.CurrentSession() == sessionName {
		if err := tmux.SwitchToLastOrDetach(); err != nil {
			fatal("failed to switch away from session: %v", err)
		}
	}

	if err := tmux.KillSession(sessionName); err != nil {
		fatal("failed to kill tmux session: %v", err)
	}
	log.Debug("killed tmux session", "name", sessionName)
}
