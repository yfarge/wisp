// Package notify posts desktop notifications for panes that need you or
// finished. Only macOS is built: terminal-notifier (click jumps to the
// pane), with osascript as the fallback.
package notify

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// Note is one notification. Pane is the tmux pane (%N) a click jumps to.
type Note struct {
	Title   string
	Message string
	Pane    string
}

// Notifier posts notes.
type Notifier interface {
	Notify(Note) error
}

// FromEnv picks the backend. WS_NOTIFIER=off turns notifications off and
// WS_NOTIFIER=log:<path> appends them to a file (for tests); otherwise
// macOS gets the real thing and other systems nothing.
func FromEnv() Notifier {
	v := os.Getenv("WS_NOTIFIER")
	switch {
	case v == "off":
		return off{}
	case strings.HasPrefix(v, "log:"):
		return logFile(strings.TrimPrefix(v, "log:"))
	case runtime.GOOS == "darwin":
		return macOS{}
	}
	return off{}
}

type off struct{}

func (off) Notify(Note) error { return nil }

type logFile string

func (l logFile) Notify(n Note) error {
	f, err := os.OpenFile(string(l), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = fmt.Fprintf(f, "%s\t%s\t%s\t%s\n", time.Now().Format(time.RFC3339), n.Title, n.Message, n.Pane)
	return err
}

type macOS struct{}

func (macOS) Notify(n Note) error {
	if tn, err := exec.LookPath("terminal-notifier"); err == nil {
		tmuxPath, err := exec.LookPath("tmux")
		if err != nil {
			tmuxPath = "tmux"
		}
		var sock []string
		if s := os.Getenv("WS_TMUX_SOCKET"); s != "" {
			sock = []string{"-L", s}
		}
		return exec.Command(tn, terminalNotifierArgs(n, tmuxPath, sock, os.Getenv("__CFBundleIdentifier"))...).Run()
	}
	return exec.Command("osascript", "-e", appleScript(n)).Run()
}

// terminalNotifierArgs groups notes per pane (a new one replaces the old),
// and a click switches tmux to the pane and brings the terminal forward.
func terminalNotifierArgs(n Note, tmuxPath string, sock []string, terminalApp string) []string {
	jump := []string{quote(tmuxPath)}
	for i, s := range sock {
		if i%2 == 1 {
			s = quote(s)
		}
		jump = append(jump, s)
	}
	jump = append(jump, "switch-client", "-t", quote(n.Pane))
	args := []string{
		"-title", n.Title, "-message", n.Message, "-group", "ws-" + n.Pane,
		"-execute", strings.Join(jump, " "),
	}
	if terminalApp != "" {
		args = append(args, "-activate", terminalApp)
	}
	return args
}

func appleScript(n Note) string {
	esc := func(s string) string {
		return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
	}
	return "display notification " + esc(n.Message) + " with title " + esc(n.Title)
}

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
