// command/resume.go
package command

import (
	"fmt"
	"os"

	"ws/config"
	"ws/log"
	"ws/session"
	"ws/setup"
	"ws/tmux"
	"ws/workspace"
	"ws/worktree"
)

func RunResume(args []string) {
	args, noAttach := takeFlag(args, "--no-attach")
	args, all := takeFlag(args, "--all")
	if all && len(args) == 0 {
		resumeAll(noAttach)
		return
	}
	if len(args) != 1 || all {
		fmt.Fprintln(os.Stderr, "usage: ws resume <name> [--no-attach]\n       ws resume --all [--no-attach]")
		os.Exit(1)
	}

	name := args[0]

	st := openStore()
	defer st.Close()
	ws := resolve(st, name)

	if !worktree.Exists(ws.WorktreePath) {
		fatal("worktree path for workspace '%s' no longer exists at %s", name, ws.WorktreePath)
	}
	cfg, err := config.Load()
	if err != nil {
		fatal("failed to load config: %v", err)
	}
	sessionName := ws.SessionName()
	if ws.Archived {
		if err := workspace.SetArchived(st, ws.SessionID, false); err != nil {
			fatal("%v", err)
		}
	}
	log.Debug("resuming workspace", "name", name, "session", sessionName, "worktree", ws.WorktreePath)

	// A session that isn't running is rebuilt from its snapshot, or from
	// [[windows]] when it has none.
	built := false
	if !tmux.SessionExists(sessionName) {
		row, _ := session.Get(st, ws.SessionID)
		recs := loadRecords(st, []string{ws.SessionID})
		starts, err := buildSession(st, cfg, ws, row.Snapshot, recs)
		if err != nil {
			fatal("%v", err)
		}
		var sum summary
		startAgents(st, starts, &sum)
		built = true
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
	if !built && setup.NeedsRerun(st, ws.ID) && !tmux.WindowExists(sessionName, setupWindow) {
		if id := beginSetup(st, cfg, ws); id != 0 {
			if err := openSetupWindow(ws, id); err != nil {
				fatal("%v", err)
			}
		}
	}

	if noAttach {
		return
	}
	if err := tmux.AttachOrSwitch(sessionName); err != nil {
		fatal("failed to attach to tmux session: %v", err)
	}
}
