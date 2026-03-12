// tmux/tmux.go
package tmux

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
)

func SessionExists(name string) bool {
	cmd := exec.Command("tmux", "has-session", "-t", name)
	return cmd.Run() == nil
}

func CreateSession(name string, workdir string) error {
	if SessionExists(name) {
		return nil
	}
	cmd := exec.Command("tmux", "new-session", "-d", "-s", name, "-c", workdir)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func RenameWindow(session string, name string) error {
	cmd := exec.Command("tmux", "rename-window", "-t", session+":0", name)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func CreateWindow(session string, name string, workdir string) error {
	cmd := exec.Command("tmux", "new-window", "-t", session, "-n", name, "-c", workdir)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func SendCommand(session string, window string, command string) error {
	target := session + ":" + window
	cmd := exec.Command("tmux", "send-keys", "-t", target, command, "Enter")
	return cmd.Run()
}

func SelectWindow(session string, index int) error {
	target := session + ":0"
	cmd := exec.Command("tmux", "select-window", "-t", target)
	return cmd.Run()
}

func KillSession(name string) error {
	if !SessionExists(name) {
		return nil
	}
	cmd := exec.Command("tmux", "kill-session", "-t", name)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func CurrentSession() string {
	if os.Getenv("TMUX") == "" {
		return ""
	}
	out, err := exec.Command("tmux", "display-message", "-p", "#S").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func AttachOrSwitch(name string) error {
	if os.Getenv("TMUX") != "" {
		cmd := exec.Command("tmux", "switch-client", "-t", name)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		return cmd.Run()
	}
	tmuxPath, err := exec.LookPath("tmux")
	if err != nil {
		return err
	}
	return syscall.Exec(tmuxPath, []string{"tmux", "attach-session", "-t", name}, os.Environ())
}

func SwitchToLast() error {
	// Try last-used session, then next session.
	for _, flag := range []string{"-l", "-n"} {
		cmd := exec.Command("tmux", "switch-client", flag)
		if cmd.Run() == nil {
			return nil
		}
	}
	return fmt.Errorf("no other tmux session to switch to")
}

// WindowConfig describes a tmux window to create.
type WindowConfig struct {
	Name    string
	Command string
}

// SetupSession creates a tmux session with the given windows.
// Idempotent — if the session already exists, does nothing.
func SetupSession(sessionName, workdir string, windows []WindowConfig) error {
	existed := SessionExists(sessionName)
	if err := CreateSession(sessionName, workdir); err != nil {
		return err
	}

	if existed || len(windows) == 0 {
		return nil
	}

	first := windows[0]
	if err := RenameWindow(sessionName, first.Name); err != nil {
		return err
	}
	if first.Command != "" {
		if err := SendCommand(sessionName, first.Name, first.Command); err != nil {
			return err
		}
	}

	for _, w := range windows[1:] {
		if err := CreateWindow(sessionName, w.Name, workdir); err != nil {
			return err
		}
		if w.Command != "" {
			if err := SendCommand(sessionName, w.Name, w.Command); err != nil {
				return err
			}
		}
	}

	SelectWindow(sessionName, 0)
	return nil
}
