// command/remove.go
package command

import (
	"fmt"
	"os"

	"ws/config"
	"ws/hook"
	"ws/log"
	"ws/tmux"
	"ws/workspace"
	"ws/worktree"
)

func RunRemove(args []string) {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: ws remove <name>")
		os.Exit(1)
	}

	name := args[0]

	// Load workspace record
	ws, err := workspace.Load(name)
	if err != nil {
		fatal("%v", err)
	}

	// Load config for hooks
	cfg, err := config.Load()
	if err != nil {
		fatal("failed to load config: %v", err)
	}

	sessionName := ws.SessionName()

	log.Debug("removing workspace", "name", name, "session", sessionName, "worktree", ws.WorktreePath)

	// Build hook env
	hookEnv := hook.Env{
		Name:         ws.Name,
		Repo:         ws.Repo,
		WorktreePath: ws.WorktreePath,
		SessionName:  sessionName,
	}

	// Resolve per-repo hooks
	var repoHooks map[string][]string
	if ws.Repo != "" {
		if rc, ok := cfg.Repos[ws.Repo]; ok {
			repoHooks = rc.Hooks
		}
	}

	// Determine hook working directory (worktree if exists, else cwd)
	hookDir := ws.WorktreePath
	if !worktree.Exists(ws.WorktreePath) {
		hookDir, _ = os.Getwd()
	}

	// Fire before-workspace-remove
	globalCmds, repoCmds := hook.Resolve("before-workspace-remove", cfg.Hooks, repoHooks)
	if err := hook.Run(globalCmds, repoCmds, hookDir, hookEnv); err != nil {
		fatal("%v", err)
	}

	// Tmux session teardown
	if tmux.SessionExists(sessionName) {
		// Fire before-session-remove
		globalCmds, repoCmds = hook.Resolve("before-session-remove", cfg.Hooks, repoHooks)
		if err := hook.Run(globalCmds, repoCmds, hookDir, hookEnv); err != nil {
			fatal("%v", err)
		}

		// Handle session switching
		if tmux.CurrentSession() == sessionName {
			if err := tmux.SwitchToLastOrDetach(); err != nil {
				fatal("failed to switch away from session: %v", err)
			}
		}

		if err := tmux.KillSession(sessionName); err != nil {
			fatal("failed to kill tmux session: %v", err)
		}
		log.Debug("killed tmux session", "name", sessionName)

		// Fire after-session-remove
		globalCmds, repoCmds = hook.Resolve("after-session-remove", cfg.Hooks, repoHooks)
		if err := hook.Run(globalCmds, repoCmds, hookDir, hookEnv); err != nil {
			fatal("%v", err)
		}
	} else {
		log.Debug("tmux session not found, skipping", "name", sessionName)
	}

	// Remove worktree
	if worktree.Exists(ws.WorktreePath) {
		if err := worktree.Remove(ws.WorktreePath); err != nil {
			fatal("failed to remove worktree: %v", err)
		}
		log.Debug("removed worktree", "path", ws.WorktreePath)
	} else {
		log.Debug("worktree not found, skipping", "path", ws.WorktreePath)
	}

	// Delete workspace record
	if err := workspace.Delete(name); err != nil {
		fatal("failed to delete workspace record: %v", err)
	}

	// Fire after-workspace-remove
	cwd, _ := os.Getwd()
	globalCmds, repoCmds = hook.Resolve("after-workspace-remove", cfg.Hooks, repoHooks)
	if err := hook.Run(globalCmds, repoCmds, cwd, hookEnv); err != nil {
		fatal("%v", err)
	}

	fmt.Printf("ws: removed workspace '%s'\n", name)
}
