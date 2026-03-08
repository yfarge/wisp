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

func RunAdd(args []string) {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: wt add <branch-name> [base-ref]")
		os.Exit(1)
	}

	branchName := args[0]
	baseRef := ""
	if len(args) >= 2 {
		baseRef = args[1]
	}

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

	// Resolve base ref: CLI arg > config default > HEAD (empty string)
	if baseRef == "" {
		baseRef = cfg.DefaultBaseRef
	}

	log.Debug("creating worktree session", "branch", branchName, "base", baseRef, "repo", repoName, "dir", cfg.WorktreeDir)

	// Create branch (idempotent)
	if err := branch.Create(branchName, baseRef); err != nil {
		fatal("failed to create branch: %v", err)
	}

	log.Debug("branch ready", "name", branchName)

	// Hook: after-branch-create
	if err := mgr.RunHook(&plugin.HookContext{
		HookName:   "after-branch-create",
		BranchName: branchName,
		BaseRef:    baseRef,
	}); err != nil {
		fatal("%v", err)
	}

	// Create worktree (idempotent) — nested under repo name
	dirName := sanitizeName(branchName)
	repoDir := filepath.Join(cfg.WorktreeDir, repoName)
	if err := os.MkdirAll(repoDir, 0755); err != nil {
		fatal("failed to create repo directory: %v", err)
	}
	wtPath := filepath.Join(repoDir, dirName)
	wtExisted := worktree.Exists(wtPath)
	if err := worktree.Create(wtPath, branchName); err != nil {
		fatal("failed to create worktree: %v", err)
	}

	log.Debug("worktree ready", "path", wtPath, "new", !wtExisted)

	// Run setup commands only if we just created the worktree
	if !wtExisted {
		remoteURL := config.DetectRemoteURL()
		log.Debug("detected remote", "url", remoteURL)
		setupCmds := cfg.SetupCommandsForRepo(remoteURL)
		for _, setupCmd := range setupCmds {
			fmt.Printf("wt: running setup: %s\n", setupCmd)
			cmd := exec.Command("sh", "-c", setupCmd)
			cmd.Dir = wtPath
			cmd.Stdout = os.Stdout
			cmd.Stderr = os.Stderr
			if err := cmd.Run(); err != nil {
				fatal("setup command failed (%s): %v", setupCmd, err)
			}
		}
	}

	// Hook: after-worktree-create
	if err := mgr.RunHook(&plugin.HookContext{
		HookName:     "after-worktree-create",
		BranchName:   branchName,
		BaseRef:      baseRef,
		WorktreePath: wtPath,
	}); err != nil {
		fatal("%v", err)
	}

	// Create tmux session (idempotent)
	sessionName := repoName + "/" + sanitizeName(branchName)
	setupTmuxSession(sessionName, wtPath, cfg.Windows)

	// Hook: after-session-create
	if err := mgr.RunHook(&plugin.HookContext{
		HookName:     "after-session-create",
		BranchName:   branchName,
		BaseRef:      baseRef,
		WorktreePath: wtPath,
		SessionName:  sessionName,
	}); err != nil {
		fatal("%v", err)
	}

	// Attach or switch
	if err := tmux.AttachOrSwitch(sessionName); err != nil {
		fatal("failed to attach to tmux session: %v", err)
	}
}

func sanitizeName(name string) string {
	// Strip prefix up to and including first /
	if i := strings.Index(name, "/"); i != -1 {
		name = name[i+1:]
	}
	// Replace remaining / with -
	name = strings.ReplaceAll(name, "/", "-")
	// Replace . with _
	name = strings.ReplaceAll(name, ".", "_")
	return name
}

func fatal(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "wt: "+format+"\n", args...)
	os.Exit(1)
}
