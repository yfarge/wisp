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

func RunRemove(args []string) {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: wt remove <branch-name>")
		os.Exit(1)
	}

	branchName := args[0]

	// Load config
	cfg, err := config.Load()
	if err != nil {
		fatal("failed to load config: %v", err)
	}

	// Detect repo name
	repoName, err := config.DetectRepoName()
	if err != nil {
		fatal("%v", err)
	}

	// Initialize plugin manager
	mgr, err := plugin.NewManager()
	if err != nil {
		fatal("failed to initialize plugins: %v", err)
	}

	sessionName := repoName + "/" + sanitizeName(branchName)
	dirName := sanitizeName(branchName)
	wtPath := filepath.Join(cfg.WorktreeDir, repoName, dirName)

	log.Debug("deleting worktree session", "branch", branchName, "session", sessionName, "repo", repoName, "path", wtPath)

	// Check which resources actually exist
	branchExists := branch.Exists(branchName)
	wtExists := worktree.Exists(wtPath)
	sessionExists := tmux.SessionExists(sessionName)

	log.Debug("resource state", "branch", branchExists, "worktree", wtExists, "session", sessionExists)

	if !branchExists && !wtExists && !sessionExists {
		fmt.Printf("wt: nothing to remove for %s\n", branchName)
		return
	}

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

	// 1. Check if branch has been merged
	deleteBranch := false
	if !branchExists {
		fmt.Printf("wt: branch %s not found, skipping\n", branchName)
	} else {
		isMerged := branch.IsMerged(branchName)
		if isMerged {
			fmt.Printf("wt: branch %s has been merged\n", branchName)
			deleteBranch = true
		} else {
			fmt.Printf("Branch %s has unmerged changes. Remove anyway? [y/N] ", branchName)
			var answer string
			fmt.Scanln(&answer)
			answer = strings.ToLower(strings.TrimSpace(answer))
			if answer == "y" || answer == "yes" {
				deleteBranch = true
			} else {
				fmt.Println("wt: aborted")
				return
			}
		}
	}

	// 2. Remove worktree
	if !wtExists {
		fmt.Printf("wt: worktree %s not found, skipping\n", wtPath)
	} else {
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
	}

	// 3. Delete branch if confirmed
	if deleteBranch {
		if err := mgr.RunHook(&plugin.HookContext{
			HookName:   "before-branch-delete",
			BranchName: branchName,
		}); err != nil {
			fatal("%v", err)
		}

		if err := branch.Delete(branchName); err != nil {
			fatal("failed to delete branch: %v", err)
		}
	}

	// 4. Kill tmux session (re-check to avoid TOCTOU after interactive prompt)
	sessionStillExists := tmux.SessionExists(sessionName)
	if !sessionStillExists {
		if sessionExists {
			log.Debug("session disappeared before kill", "name", sessionName)
		}
		fmt.Printf("wt: session %s not found, skipping\n", sessionName)
	} else {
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

	// 5. Dynamic summary
	var removed []string
	if sessionStillExists {
		removed = append(removed, "session")
	}
	if wtExists {
		removed = append(removed, "worktree")
	}
	if deleteBranch {
		removed = append(removed, "branch")
	}
	if len(removed) > 0 {
		fmt.Printf("wt: deleted %s for %s\n", strings.Join(removed, ", "), branchName)
	}
}
