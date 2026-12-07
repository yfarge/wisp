// tmux/tmux.go
package tmux

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
)

// command runs tmux. WS_TMUX_SOCKET points it at a private server
// (tmux -L), which is how the tests avoid touching your real sessions.
func command(args ...string) *exec.Cmd {
	return exec.Command("tmux", append(socketArgs(), args...)...)
}

func socketArgs() []string {
	if s := os.Getenv("WS_TMUX_SOCKET"); s != "" {
		return []string{"-L", s}
	}
	return nil
}

func SessionExists(name string) bool {
	cmd := command("has-session", "-t", name)
	return cmd.Run() == nil
}

func CreateSession(name string, workdir string) error {
	if SessionExists(name) {
		return nil
	}
	cmd := command("new-session", "-d", "-s", name, "-c", workdir)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func RenameWindow(session string, name string) error {
	cmd := command("rename-window", "-t", session+":0", name)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func CreateWindow(session string, name string, workdir string) error {
	cmd := command("new-window", "-t", session, "-n", name, "-c", workdir)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func SendCommand(session string, window string, keys string) error {
	target := session + ":" + window
	cmd := command("send-keys", "-t", target, keys, "Enter")
	return cmd.Run()
}

func SelectWindow(session string, index int) error {
	target := session + ":0"
	cmd := command("select-window", "-t", target)
	return cmd.Run()
}

// SetSessionOption sets a user option (@name) on a session.
func SetSessionOption(session, key, value string) error {
	out, err := command("set-option", "-t", session, key, value).CombinedOutput()
	if err != nil {
		return fmt.Errorf("tmux set-option %s on %s: %v: %s", key, session, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// SessionOption reads a session's user option, or "" when it's unset.
func SessionOption(session, key string) string {
	out, err := command("show-options", "-v", "-t", session, key).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func KillSession(name string) error {
	if !SessionExists(name) {
		return nil
	}
	cmd := command("kill-session", "-t", name)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func CurrentSession() string {
	if os.Getenv("TMUX") == "" {
		return ""
	}
	out, err := command("display-message", "-p", "#S").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func AttachOrSwitch(name string) error {
	if os.Getenv("TMUX") != "" {
		cmd := command("switch-client", "-t", name)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		return cmd.Run()
	}
	tmuxPath, err := exec.LookPath("tmux")
	if err != nil {
		return err
	}
	return syscall.Exec(tmuxPath, append(append([]string{"tmux"}, socketArgs()...), "attach-session", "-t", name), os.Environ())
}

func SwitchToLast() error {
	// Try last-used session, then next session.
	for _, flag := range []string{"-l", "-n"} {
		cmd := command("switch-client", flag)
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
