// command/resume.go
package command

import (
	"fmt"
	"os"

	"ws/config"
	"ws/hook"
	"ws/log"
	"ws/tmux"
	"ws/worktree"
)

func RunResume(args []string) {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: ws resume <name>")
		os.Exit(1)
	}

	name := args[0]

	st := openStore()
	defer st.Close()
	ws := resolve(st, name)

	// Verify worktree exists
	if !worktree.Exists(ws.WorktreePath) {
		fatal("worktree path for workspace '%s' no longer exists at %s", name, ws.WorktreePath)
	}

	// Load config
	cfg, err := config.Load()
	if err != nil {
		fatal("failed to load config: %v", err)
	}

	sessionName := ws.SessionName()

	log.Debug("resuming workspace", "name", name, "session", sessionName, "worktree", ws.WorktreePath)

	// Create tmux session if it doesn't exist
	if !tmux.SessionExists(sessionName) {
		hookEnv := hook.Env{
			Name:         ws.Name,
			Repo:         ws.Repo,
			WorktreePath: ws.WorktreePath,
			SessionName:  sessionName,
		}

		var repoHooks map[string][]string
		if ws.Repo != "" {
			if rc, ok := cfg.Repos[ws.Repo]; ok {
				repoHooks = rc.Hooks
			}
		}

		// Fire before-session-create
		globalCmds, repoCmds := hook.Resolve("before-session-create", cfg.Hooks, repoHooks)
		if err := hook.Run(globalCmds, repoCmds, ws.WorktreePath, hookEnv); err != nil {
			fatal("%v", err)
		}

		// Create session with full window layout
		windows := toTmuxWindows(cfg.Windows)
		if err := tmux.SetupSession(sessionName, ws.WorktreePath, windows); err != nil {
			fatal("failed to create tmux session: %v", err)
		}
		if err := tmux.SetSessionOption(sessionName, "@ws_session", ws.SessionID); err != nil {
			fatal("%v", err)
		}

		// Fire after-session-create
		globalCmds, repoCmds = hook.Resolve("after-session-create", cfg.Hooks, repoHooks)
		if err := hook.Run(globalCmds, repoCmds, ws.WorktreePath, hookEnv); err != nil {
			fatal("%v", err)
		}
	}

	// Tag sessions made before ws.db, so they carry their id too.
	if tmux.SessionOption(sessionName, "@ws_session") != ws.SessionID {
		if err := tmux.SetSessionOption(sessionName, "@ws_session", ws.SessionID); err != nil {
			fatal("%v", err)
		}
	}

	// Attach/switch
	if err := tmux.AttachOrSwitch(sessionName); err != nil {
		fatal("failed to attach to tmux session: %v", err)
	}
}
