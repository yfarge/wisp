package command

import (
	"os/exec"

	"wt/internal/config"
	"wt/internal/log"
	"wt/internal/tmux"
)

// setupTmuxSession creates a tmux session with configured windows.
// Idempotent — if the session already exists, it does nothing.
func setupTmuxSession(sessionName, workdir string, windows []config.Window) {
	sessionExisted := tmux.SessionExists(sessionName)
	if err := tmux.CreateSession(sessionName, workdir); err != nil {
		fatal("failed to create tmux session: %v", err)
	}

	log.Debug("tmux session ready", "name", sessionName, "new", !sessionExisted)

	if !sessionExisted && len(windows) > 0 {
		first := windows[0]
		if err := tmux.RenameWindow(sessionName, first.Name); err != nil {
			fatal("failed to rename window: %v", err)
		}
		if first.Command != "" {
			if err := tmux.SendCommand(sessionName, first.Name, first.Command); err != nil {
				fatal("failed to send command to window %s: %v", first.Name, err)
			}
		}

		for _, w := range windows[1:] {
			if err := tmux.CreateWindow(sessionName, w.Name, workdir); err != nil {
				fatal("failed to create window %s: %v", w.Name, err)
			}
			if w.Command != "" {
				if err := tmux.SendCommand(sessionName, w.Name, w.Command); err != nil {
					fatal("failed to send command to window %s: %v", w.Name, err)
				}
			}
		}

		exec.Command("tmux", "select-window", "-t", sessionName+":0").Run()
	}
}
