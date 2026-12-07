// command/resume.go
package command

import (
	"fmt"
	"os"

	"ws/config"
	"ws/hook"
	"ws/log"
	"ws/setup"
	"ws/tmux"
	"ws/worktree"
)

func RunResume(args []string) {
	args, noAttach := takeFlag(args, "--no-attach")
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: ws resume <name> [--no-attach]")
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
	var runID int64
	if !tmux.SessionExists(sessionName) {
		hookEnv := hook.Env{
			Name:         ws.Name,
			Repo:         ws.Repo,
			WorktreePath: ws.WorktreePath,
			SessionName:  sessionName,
			Exec:         cfg.Exec,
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

		// Rerun setup when the last run failed or never finished.
		if setup.NeedsRerun(st, ws.ID) {
			runID = beginSetup(st, cfg, ws)
		}

		// Create session with full window layout
		windows := sessionWindows(cfg, ws, exe(), len(cfg.SetupFor(ws.Repo)) > 0)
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
	tagPanes(st, sessionName)

	// A running session whose last setup failed gets a fresh setup window,
	// unless the failed one is still open with its retry key.
	if runID == 0 && setup.NeedsRerun(st, ws.ID) && !tmux.WindowExists(sessionName, setupWindow) {
		runID = beginSetup(st, cfg, ws)
	}
	if runID != 0 {
		if err := openSetupWindow(ws, runID); err != nil {
			fatal("%v", err)
		}
	}

	// Attach/switch
	if noAttach {
		return
	}
	if err := tmux.AttachOrSwitch(sessionName); err != nil {
		fatal("failed to attach to tmux session: %v", err)
	}
}
