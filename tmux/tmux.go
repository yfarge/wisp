// tmux/tmux.go
package tmux

import (
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"syscall"
)

// command runs tmux. WISP_TMUX_SOCKET points it at a private server
// (tmux -L), which is how the tests avoid touching your real sessions.
func command(args ...string) *exec.Cmd {
	return exec.Command("tmux", append(socketArgs(), args...)...)
}

func socketArgs() []string {
	if s := os.Getenv("WISP_TMUX_SOCKET"); s != "" {
		return []string{"-L", s}
	}
	return nil
}

// SessionTarget is a -t target naming exactly this session. The = stops
// tmux taking ENG-1 for ENG-12, and the closing colon stops it reading
// a dot in the name (a repo folder like next.js) as the window.pane
// separator. Append a window name or index to target a window.
func SessionTarget(name string) string {
	return "=" + name + ":"
}

func SessionExists(name string) bool {
	cmd := command("has-session", "-t", SessionTarget(name))
	return cmd.Run() == nil
}

// SessionWithID is the name of the running session tagged with this
// @ws_session, "" when none is: the session wisp made, under whatever name
// you gave it in tmux since.
func SessionWithID(id string) string {
	out, err := command("list-sessions", "-F", "#{@ws_session}\t#{session_name}").Output()
	if err != nil || id == "" {
		return ""
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if tag, name, ok := strings.Cut(line, "\t"); ok && tag == id {
			return name
		}
	}
	return ""
}

func CreateSession(name string, workdir string) error {
	return createSession(name, workdir, nil, "")
}

// TagArgs, after a new-session's arguments, set the new session's
// @ws_session in the same tmux command, so no hook ever sees the session
// without it.
func TagArgs(session, id string) []string {
	if id == "" {
		return nil
	}
	return []string{";", "set-option", "-t", SessionTarget(session), "@ws_session", id}
}

// createSession starts a session whose environment carries env, which every
// window opened in it later inherits.
func createSession(name, workdir string, env map[string]string, id string) error {
	if SessionExists(name) {
		return nil
	}
	args := []string{"new-session", "-d", "-s", name, "-c", workdir}
	args = append(args, EnvArgs(env)...)
	args = append(args, TagArgs(name, id)...)
	cmd := command(args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// SetSessionOption sets a user option (@name) on a session.
func SetSessionOption(session, key, value string) error {
	out, err := command("set-option", "-t", SessionTarget(session), key, value).CombinedOutput()
	if err != nil {
		return fmt.Errorf("tmux set-option %s on %s: %v: %s", key, session, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// SessionOption reads a session's user option, or "" when it's unset.
func SessionOption(session, key string) string {
	out, err := command("show-options", "-v", "-t", SessionTarget(session), key).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func KillSession(name string) error {
	if !SessionExists(name) {
		return nil
	}
	cmd := command("kill-session", "-t", SessionTarget(name))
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

// CurrentWindowName is the name of the window wisp runs in, "" outside
// tmux. It asks about wisp's own pane, which the client may not be showing.
func CurrentWindowName() string {
	pane := os.Getenv("TMUX_PANE")
	if os.Getenv("TMUX") == "" || pane == "" {
		return ""
	}
	out, err := command("display-message", "-p", "-t", pane, "#{window_name}").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func AttachOrSwitch(name string) error {
	if os.Getenv("TMUX") != "" {
		cmd := command("switch-client", "-t", SessionTarget(name))
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		return cmd.Run()
	}
	tmuxPath, err := exec.LookPath("tmux")
	if err != nil {
		return err
	}
	return syscall.Exec(tmuxPath, append(append([]string{"tmux"}, socketArgs()...), "attach-session", "-t", SessionTarget(name)), os.Environ())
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

// SetupSession creates a tmux session with the given windows, tagged with
// the session id. Idempotent — if the session already exists, does nothing.
//
// Windows and panes are addressed by the ids tmux prints as it makes them,
// never by index (with base-index 1 there is no window 0) or by name.
func SetupSession(sessionName, workdir string, windows []WindowConfig, env map[string]string, id string) error {
	if SessionExists(sessionName) {
		return nil
	}
	if len(windows) == 0 {
		return createSession(sessionName, workdir, env, id)
	}

	first := windows[0]
	args := []string{"new-session", "-d", "-P", "-F", "#{window_id}\t#{pane_id}", "-s", sessionName, "-n", first.Name, "-c", workdir}
	args = append(args, EnvArgs(env)...)
	args = append(args, TagArgs(sessionName, id)...)
	out, err := outputOrError(args...)
	if err != nil {
		return err
	}
	firstWindow, firstPane, _ := strings.Cut(out, "\t")
	if first.Command != "" {
		if err := SendLine(firstPane, first.Command); err != nil {
			return err
		}
	}

	for _, w := range windows[1:] {
		pane, err := outputOrError("new-window", "-P", "-F", "#{pane_id}", "-t", sessionName+":", "-n", w.Name, "-c", workdir)
		if err != nil {
			return err
		}
		if w.Command != "" {
			if err := SendLine(pane, w.Command); err != nil {
				return err
			}
		}
	}

	return Run("select-window", "-t", firstWindow)
}

// TypeText types text into a pane as it is, without pressing Enter. It's
// sent literally (-l), so words like Enter aren't read as keys; after --,
// so a leading "-" isn't read as flags; and a trailing ";", which tmux
// takes as the end of its command, is escaped as "\;".
func TypeText(pane, text string) error {
	if strings.HasSuffix(text, ";") {
		text = strings.TrimSuffix(text, ";") + `\;`
	}
	return Run("send-keys", "-t", pane, "-l", "--", text)
}

// SendLine types a command into a pane and presses Enter.
func SendLine(pane, text string) error {
	if err := TypeText(pane, text); err != nil {
		return err
	}
	return Run("send-keys", "-t", pane, "Enter")
}

// outputOrError is Output with tmux's complaint in the error.
func outputOrError(args ...string) (string, error) {
	out, err := command(args...).Output()
	if err != nil {
		msg := ""
		if ee, ok := err.(*exec.ExitError); ok {
			msg = strings.TrimSpace(string(ee.Stderr))
		}
		return "", fmt.Errorf("tmux %s: %v: %s", args[0], err, msg)
	}
	return strings.TrimRight(string(out), "\n"), nil
}

// RunInWindow opens a window in the background whose process is shellCmd,
// so the window closes when the command exits. env is set in the window
// (a new window takes the tmux server's environment, not the caller's).
func RunInWindow(session, name, workdir, shellCmd string, env map[string]string) error {
	args := []string{"new-window", "-d", "-t", SessionTarget(session), "-n", name, "-c", workdir}
	args = append(args, EnvArgs(env)...)
	args = append(args, shellCmd)
	out, err := command(args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("tmux new-window %s in %s: %v: %s", name, session, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// WindowExists reports whether the session has a window with that name.
func WindowExists(session, name string) bool {
	out, err := command("list-windows", "-t", SessionTarget(session), "-F", "#{window_name}").Output()
	if err != nil {
		return false
	}
	for _, n := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if n == name {
			return true
		}
	}
	return false
}

// Pane is a live tmux pane and the wisp ids it carries.
type Pane struct {
	ID        string // %N
	PID       int    // the pane's process, usually a shell
	Window    string // @N
	Session   string
	WsPane    string // @ws_pane, "" until wisp tags it
	WsSession string // the session's @ws_session, "" outside wisp sessions
	Active    bool   // the active pane of the session's current window
	Looking   bool   // Active, and a focused client shows the session
}

const paneFormat = "#{pane_id}\t#{pane_pid}\t#{window_id}\t#{session_name}\t#{@ws_pane}\t#{@ws_session}\t#{&&:#{pane_active},#{window_active}}"

func parsePane(line string) (Pane, bool) {
	f := strings.Split(line, "\t")
	if len(f) != 7 {
		return Pane{}, false
	}
	pid, _ := strconv.Atoi(f[1])
	return Pane{ID: f[0], PID: pid, Window: f[2], Session: f[3], WsPane: f[4], WsSession: f[5], Active: f[6] == "1"}, true
}

// ListPanes lists every pane on the server.
func ListPanes() ([]Pane, error) {
	out, err := command("list-panes", "-a", "-F", paneFormat).Output()
	if err != nil {
		return nil, fmt.Errorf("tmux list-panes: %v", err)
	}
	var panes []Pane
	for _, line := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
		if p, ok := parsePane(line); ok {
			panes = append(panes, p)
		}
	}
	return panes, nil
}

// PaneInfo reads one pane, with whether you're looking at it.
func PaneInfo(target string) (Pane, error) {
	out, err := command("display-message", "-p", "-t", target, paneFormat).Output()
	if err != nil {
		return Pane{}, fmt.Errorf("tmux pane %s: %v", target, err)
	}
	p, ok := parsePane(strings.TrimRight(string(out), "\n"))
	if !ok {
		return Pane{}, fmt.Errorf("tmux pane %s: unexpected %q", target, out)
	}
	p.Looking = p.Active && FocusedSessions()[p.Session]
	return p, nil
}

// FocusedSessions are the sessions a client shows while its terminal has
// focus (tmux knows with focus-events on).
func FocusedSessions() map[string]bool {
	out, err := command("list-clients", "-F", "#{client_session}\t#{client_flags}").Output()
	m := map[string]bool{}
	if err != nil {
		return m
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		s, flags, ok := strings.Cut(line, "\t")
		if ok && strings.Contains(","+flags+",", ",focused,") {
			m[s] = true
		}
	}
	return m
}

// SetPaneOption sets a user option on a pane.
func SetPaneOption(pane, key, value string) error {
	out, err := command("set-option", "-p", "-t", pane, key, value).CombinedOutput()
	if err != nil {
		return fmt.Errorf("tmux set-option %s on %s: %v: %s", key, pane, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// ClaimPaneOption sets a pane option unless it's already set, and returns
// the value it holds. tmux runs one command at a time, so when two callers
// race, both get the first one's value.
func ClaimPaneOption(pane, key, value string) (string, error) {
	out, err := command("set-option", "-p", "-o", "-t", pane, key, value).CombinedOutput()
	if err != nil && !strings.Contains(string(out), "already set") {
		return "", fmt.Errorf("tmux set-option %s on %s: %v: %s", key, pane, err, strings.TrimSpace(string(out)))
	}
	got, err := Output("display-message", "-p", "-t", pane, "#{"+key+"}")
	if err == nil && got == "" {
		err = fmt.Errorf("tmux: %s on %s is empty after setting it", key, pane)
	}
	return got, err
}

// SetWindowOption sets a user option on a window; "" unsets it.
func SetWindowOption(window, key, value string) error {
	args := []string{"set-option", "-w", "-t", window, key, value}
	if value == "" {
		args = []string{"set-option", "-w", "-u", "-t", window, key}
	}
	out, err := command(args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("tmux set-option %s on %s: %v: %s", key, window, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// Run runs a tmux command on wisp's server.
func Run(args ...string) error {
	out, err := command(args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("tmux %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// Output runs a tmux command and returns what it printed.
func Output(args ...string) (string, error) {
	out, err := command(args...).Output()
	return strings.TrimRight(string(out), "\n"), err
}

// SwitchToPane switches the client to a pane's session, window and pane.
func SwitchToPane(pane string) error {
	if err := Run("switch-client", "-t", pane); err != nil {
		return err
	}
	Run("select-window", "-t", pane)
	return Run("select-pane", "-t", pane)
}

// Source runs tmux configuration text, as source-file does.
func Source(conf string) error {
	cmd := command("source-file", "-")
	cmd.Stdin = strings.NewReader(conf)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("tmux source-file: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// EnvArgs turns env into -e flags, in a fixed order.
func EnvArgs(env map[string]string) []string {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var args []string
	for _, k := range keys {
		args = append(args, "-e", k+"="+env[k])
	}
	return args
}
