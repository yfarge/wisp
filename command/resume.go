// command/resume.go
package command

import (
	"fmt"
	"os"

	"wisp/config"
	"wisp/log"
	"wisp/session"
	"wisp/setup"
	"wisp/tmux"
	"wisp/workspace"
)

func RunResume(args []string) {
	args, noAttach := takeFlag(args, "--no-attach")
	args, all := takeFlag(args, "--all")
	if all && len(args) == 0 {
		resumeAll(noAttach)
		return
	}
	if len(args) != 1 || all {
		fmt.Fprintln(os.Stderr, "usage: wisp resume <name> [--no-attach]\n       wisp resume --all [--no-attach]")
		os.Exit(1)
	}

	name := args[0]

	st := openStore()
	defer st.Close()
	members, err := workspace.ResolveSession(st, name, currentRepoName())
	if err != nil {
		fatal("%v", err)
	}
	ws := members[0]
	if gone := goneWorktrees(members); gone != "" {
		fatal("the worktree of %s no longer exists", gone)
	}
	cfg, err := config.Load()
	if err != nil {
		fatal("failed to load config: %v", err)
	}
	sessionName := ws.SessionName()
	if renamed := tmux.SessionWithID(ws.SessionID); renamed != "" {
		sessionName = renamed // you renamed it in tmux: it's still this one
	}
	if ws.Archived {
		if err := workspace.SetArchived(st, ws.SessionID, false); err != nil {
			fatal("%v", err)
		}
	}
	log.Debug("resuming", "name", name, "session", sessionName)

	// A session that isn't running is rebuilt from its snapshot, or from
	// [[windows]] when it has none.
	built := false
	if !tmux.SessionExists(sessionName) {
		row, _ := session.Get(st, ws.SessionID)
		recs := loadRecords(st, []string{ws.SessionID})
		starts, err := buildSession(st, cfg, members, row.Snapshot, recs)
		// Started even when building failed partway: their records are
		// marked tried, so the next resume would start them fresh.
		var sum summary
		startAgents(st, starts, &sum)
		if err != nil {
			fatal("%v", err)
		}
		built = true
	}

	// Tag sessions made before wisp.db, so they carry their id too.
	if tmux.SessionOption(sessionName, "@ws_session") != ws.SessionID {
		if err := tmux.SetSessionOption(sessionName, "@ws_session", ws.SessionID); err != nil {
			fatal("%v", err)
		}
	}
	tagPanes(st, sessionName)

	// A running session whose last setup failed gets a fresh setup window,
	// unless the failed one is still open with its retry key.
	for _, m := range members {
		if !built && setup.NeedsRerun(st, m.ID) && !tmux.WindowExists(sessionName, setupWindowName(m)) {
			if id := beginSetup(st, cfg, m); id != 0 {
				if err := openSetupWindow(m, id); err != nil {
					fatal("%v", err)
				}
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
