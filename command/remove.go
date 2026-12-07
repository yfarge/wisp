// command/remove.go
package command

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"

	"ws/config"
	"ws/hook"
	"ws/log"
	"ws/setup"
	"ws/tmux"
	"ws/workspace"
	"ws/worktree"
)

func RunRemove(args []string) {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: ws remove <name>")
		os.Exit(1)
	}

	st := openStore()
	ws := resolve(st, args[0])
	st.Close()
	name := ws.Qualified()

	sessionName := ws.SessionName()

	// If we are inside the session being removed, switch away and run
	// cleanup in the background so the user doesn't have to wait.
	if tmux.SessionExists(sessionName) && tmux.CurrentSession() == sessionName {
		if err := tmux.SwitchToLast(); err != nil {
			fatal("failed to switch away from session: %v", err)
		}
		fmt.Printf("ws: removing workspace '%s'\n", name)
		spawnCleanup(name)
		return
	}

	cleanup(name)
}

// RunCleanup is the entry point for the internal _cleanup command.
func RunCleanup(args []string) {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: ws _cleanup <name>")
		os.Exit(1)
	}
	cleanup(args[0])
}

func spawnCleanup(name string) {
	exe, err := os.Executable()
	if err != nil {
		fatal("failed to resolve executable path: %v", err)
	}
	cmd := exec.Command(exe, "_cleanup", name)
	// Start a new session so the process survives the tmux session kill.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		fatal("failed to spawn cleanup: %v", err)
	}
}

func cleanup(name string) {
	st := openStore()
	defer st.Close()
	ws := resolve(st, name)

	cfg, err := config.Load()
	if err != nil {
		fatal("failed to load config: %v", err)
	}

	sessionName := ws.SessionName()

	log.Debug("cleaning up workspace", "name", name, "session", sessionName, "worktree", ws.WorktreePath)

	// Build hook env
	hookEnv := hook.Env{
		Name:         ws.Name,
		Repo:         ws.Repo,
		WorktreePath: ws.WorktreePath,
		SessionName:  sessionName,
		Exec:         cfg.Exec,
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

	hasSession := tmux.SessionExists(sessionName)

	if hasSession {
		// Fire before-session-remove
		globalCmds, repoCmds = hook.Resolve("before-session-remove", cfg.Hooks, repoHooks)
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
	if err := setup.RemoveLogs(st, ws.ID); err != nil {
		fmt.Fprintf(os.Stderr, "ws: warning: removing setup logs: %v\n", err)
	}
	if err := workspace.Delete(st, ws); err != nil {
		fatal("failed to delete workspace record: %v", err)
	}

	// Kill tmux session by name
	if hasSession {
		if err := tmux.KillSession(sessionName); err != nil {
			fatal("failed to kill tmux session: %v", err)
		}
		log.Debug("killed tmux session", "name", sessionName)

		// Fire after-session-remove
		cwd, _ := os.Getwd()
		globalCmds, repoCmds = hook.Resolve("after-session-remove", cfg.Hooks, repoHooks)
		if err := hook.Run(globalCmds, repoCmds, cwd, hookEnv); err != nil {
			fatal("%v", err)
		}
	}

	// Fire after-workspace-remove
	cwd, _ := os.Getwd()
	globalCmds, repoCmds = hook.Resolve("after-workspace-remove", cfg.Hooks, repoHooks)
	if err := hook.Run(globalCmds, repoCmds, cwd, hookEnv); err != nil {
		fatal("%v", err)
	}

	fmt.Printf("ws: removed workspace '%s'\n", name)
}
