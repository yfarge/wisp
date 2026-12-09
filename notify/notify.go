// Package notify posts desktop notifications for panes that need you or
// finished. Only macOS is built: terminal-notifier (click jumps to the
// pane), with osascript as the fallback.
package notify

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Note is one notification. Pane is the tmux pane (%N) a click jumps to.
type Note struct {
	Title    string
	Subtitle string // a line between the title and the message; empty shows none
	Message  string
	Pane     string
	Mood     string // which Wisp the notification shows: MoodNeedsYou, MoodDone or MoodFailed
}

// Moods of a note, each a picture of Wisp, the wisp mascot.
const (
	MoodNeedsYou = "needs-you"
	MoodDone     = "done"
	MoodFailed   = "failed"
)

// Notifier posts notes.
type Notifier interface {
	Notify(Note) error
}

// FromEnv picks the backend. WISP_NOTIFIER=off turns notifications off and
// WISP_NOTIFIER=log:<path> appends them to a file (for tests); otherwise
// macOS gets the real thing and other systems nothing.
func FromEnv() Notifier {
	v := os.Getenv("WISP_NOTIFIER")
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

func (l logFile) Notify(n Note) (err error) {
	f, err := os.OpenFile(string(l), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := f.Close(); cerr != nil && err == nil {
			err = cerr
		}
	}()
	_, err = fmt.Fprintf(f, "%s\t%s\t%s\t%s\t%s\n", time.Now().Format(time.RFC3339), n.Title, n.Message, n.Pane, n.Subtitle)
	return err
}

type macOS struct{}

// Notify sends through wisp's own notifier app when it's installed (Wisp as
// the icon, and a click jumps to the pane), else terminal-notifier, else
// AppleScript, which can do neither.
func (macOS) Notify(n Note) error {
	tmuxPath, err := exec.LookPath("tmux")
	if err != nil {
		tmuxPath = "tmux"
	}
	var sock []string
	if s := os.Getenv("WISP_TMUX_SOCKET"); s != "" {
		sock = []string{"-L", s}
	}
	terminal := os.Getenv("__CFBundleIdentifier")
	if app := notifierApp(); app != "" {
		if exec.Command(app, notifierAppArgs(n, tmuxPath, sock, terminal)...).Run() == nil {
			return nil
		}
	}
	if tn, err := exec.LookPath("terminal-notifier"); err == nil {
		return exec.Command(tn, terminalNotifierArgs(n, tmuxPath, sock, terminal)...).Run()
	}
	return exec.Command("osascript", "-e", appleScript(n)).Run()
}

// notifierApp is the installed wisp notifier's executable (notifier/ in the
// wisp repo builds it), or "". WISP_NOTIFIER_APP points elsewhere.
func notifierApp() string {
	p := os.Getenv("WISP_NOTIFIER_APP")
	if p == "" {
		home, _ := os.UserHomeDir()
		p = filepath.Join(home, "Applications", "Wisp.app", "Contents", "MacOS", "wisp-notifier")
	}
	if fi, err := os.Stat(p); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
		return p
	}
	return ""
}

// notifierAppArgs: one notification per pane (a new one replaces the old);
// a click runs tmux switch-client to the pane and brings the terminal
// forward.
func notifierAppArgs(n Note, tmuxPath string, sock []string, terminalApp string) []string {
	args := []string{"--title", n.Title, "--message", n.Message}
	if n.Subtitle != "" {
		args = append(args, "--subtitle", n.Subtitle)
	}
	if n.Mood != "" {
		args = append(args, "--mood", n.Mood)
	}
	args = append(args, "--group", "wisp-"+n.Pane)
	if terminalApp != "" {
		args = append(args, "--activate", terminalApp)
	}
	args = append(args, "--run", tmuxPath)
	args = append(args, sock...)
	return append(args, "switch-client", "-t", n.Pane)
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
		"-title", n.Title, "-message", n.Message, "-group", "wisp-" + n.Pane,
		"-execute", strings.Join(jump, " "),
	}
	if n.Subtitle != "" {
		args = append(args, "-subtitle", n.Subtitle)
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
	s := "display notification " + esc(n.Message) + " with title " + esc(n.Title)
	if n.Subtitle != "" {
		s += " subtitle " + esc(n.Subtitle)
	}
	return s
}

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
