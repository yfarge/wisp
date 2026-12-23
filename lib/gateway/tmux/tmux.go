// gateway/tmux/tmux.go
package tmux

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/common/qid"
)

// command runs tmux. WISP_TMUX_SOCKET points it at a private server
// (tmux -L), which is how the tests avoid touching your real sessions.
// An agent's variables (actor.AgentVars) are left out of its environment:
// a server it starts keeps the environment it started with and hands it to
// every window.
//
// -u: without a UTF-8 locale (launchd, env -i, a run-shell hook), tmux
// prints a format's tabs and non-ASCII characters as _, and every -F read
// in wisp splits on tabs. attachArgv doesn't pass it: there tmux draws on
// your terminal, which may not take UTF-8.
func command(args ...string) *exec.Cmd {
	cmd := exec.Command("tmux", tmuxArgs(args)...)
	cmd.Env = withoutAgent(os.Environ())
	return cmd
}

// killWait is how long a tmux that commandContext killed may keep its
// output open before Wait gives up on it.
const killWait = time.Second

// commandContext is command, killed (SIGKILL) once ctx ends, so a hung
// tmux neither holds its caller nor outlives wispd.
func commandContext(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "tmux", tmuxArgs(args)...)
	cmd.Env = withoutAgent(os.Environ())
	cmd.WaitDelay = killWait
	return cmd
}

// tmuxArgs are args after -u and the socket's flags.
func tmuxArgs(args []string) []string {
	return append(append([]string{"-u"}, socketArgs()...), args...)
}

// socketVars are the variables that say which tmux server a tmux command
// reaches, and which pane ran it: a command always takes these from this
// process, never from a run's environment (commandIn).
var socketVars = []string{"WISP_TMUX_SOCKET", "TMUX_TMPDIR", "TMUX", "TMUX_PANE"}

// commandIn is command, run with env, less an agent's variables, in place
// of this process's environment: a session it starts, and a server it
// starts, take env. The server it reaches is this process's: env's
// socket variables (socketVars) are replaced with this process's own, so
// wispd, which runs in no pane, drops the caller's TMUX and TMUX_PANE and
// keeps its own WISP_TMUX_SOCKET and TMUX_TMPDIR.
func commandIn(env []string, args ...string) *exec.Cmd {
	cmd := command(args...)
	if env == nil {
		return cmd
	}
	out := make([]string, 0, len(env)+len(socketVars))
	for _, kv := range withoutAgent(env) {
		name, _, _ := strings.Cut(kv, "=")
		if !slices.Contains(socketVars, name) {
			out = append(out, kv)
		}
	}
	for _, name := range socketVars {
		if v, ok := os.LookupEnv(name); ok {
			out = append(out, name+"="+v)
		}
	}
	cmd.Env = out
	return cmd
}

// withoutAgent is env less an agent's variables (actor.AgentVars). A
// window wisp opens isn't the agent's, even when an agent ran wisp.
func withoutAgent(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if !slices.Contains(actor.AgentVars(), name) {
			out = append(out, kv)
		}
	}
	return out
}

// KeepAgentOut stops a session handing an agent's variables
// (actor.AgentVars) to the windows opened in it from now on, as it would
// from a server started under an agent. It reports whether the session's
// windows so far got any of them.
func KeepAgentOut(session string) (bool, error) {
	had := false
	for _, name := range actor.AgentVars() {
		if out, err := command("show-environment", "-t", SessionTarget(session), name).Output(); err == nil {
			had = had || strings.HasPrefix(string(out), name+"=")
		} else if out, err := command("show-environment", "-g", name).Output(); err == nil {
			had = had || strings.HasPrefix(string(out), name+"=")
		}
		if err := run("set-environment", "-t", SessionTarget(session), "-r", name); err != nil {
			return had, err
		}
	}
	return had, nil
}

// RestartPane starts a pane's shell again, in dir, with its session's
// environment as it is now.
func RestartPane(pane, dir string) error {
	return run("respawn-pane", "-k", "-t", pane, "-c", dir)
}

func socketArgs() []string {
	if s := os.Getenv("WISP_TMUX_SOCKET"); s != "" {
		return []string{"-L", s}
	}
	return nil
}

// SessionTarget is a -t target naming exactly this session. The = stops
// tmux taking cache-tab for cache-table, and the closing colon stops it reading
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
// you gave it in tmux since. A session tagged before migration 16 holds the
// id's display id, which matches too. A tmux error reads as none; use
// FindSessionWithID where that matters.
func SessionWithID(id string) string {
	name, _ := FindSessionWithID(id)
	return name
}

// FindSessionWithID is SessionWithID, with tmux's error: no server running
// is no session and no error, but any other failure is an error, never
// "", so a caller can't take tmux failing for the session having stopped.
func FindSessionWithID(id string) (string, error) {
	if id == "" {
		return "", nil
	}
	out, err := command("list-sessions", "-F", "#{@ws_session}\t#{session_name}").Output()
	if noServer(err) {
		return "", nil
	}
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && len(exit.Stderr) > 0 {
			return "", fmt.Errorf("tmux list-sessions: %v: %s", err, strings.TrimSpace(string(exit.Stderr)))
		}
		return "", fmt.Errorf("tmux list-sessions: %w", err)
	}
	display := qid.Qid(id).DisplayID()
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if tag, name, ok := strings.Cut(line, "\t"); ok && (tag == id || display != "" && tag == display) {
			return name, nil
		}
	}
	return "", nil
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

// KillServer ends the server and every session on it. Its error wraps
// ErrNoServer when no server runs. Tests call it on their own -L server;
// without WISP_TMUX_SOCKET it refuses, so it never ends the user's server.
func KillServer() error {
	if os.Getenv("WISP_TMUX_SOCKET") == "" {
		return errors.New("tmux kill-server: refusing without WISP_TMUX_SOCKET, which names the test's own server")
	}
	_, err := output("kill-server")
	if noServer(err) {
		return fmt.Errorf("tmux kill-server: %w", ErrNoServer)
	}
	if err != nil {
		return fmt.Errorf("tmux kill-server: %w", err)
	}
	return nil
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
	return syscall.Exec(tmuxPath, attachArgv(name), os.Environ())
}

// attachArgv is the argv that attaches this terminal to a session, on
// wisp's server.
func attachArgv(name string) []string {
	return append(append([]string{"tmux"}, socketArgs()...), "attach-session", "-t", SessionTarget(name))
}

// SwitchToLast switches a client, or the current one when client is "", to
// its last session, else the next session.
func SwitchToLast(client string) error {
	for _, flag := range []string{"-l", "-n"} {
		args := []string{"switch-client", flag}
		if client != "" {
			args = []string{"switch-client", "-c", client, flag}
		}
		if command(args...).Run() == nil {
			return nil
		}
	}
	return fmt.Errorf("no other tmux session to switch to")
}

// TypeText types text into a pane as it is, without pressing Enter. It's
// sent literally (-l), so words like Enter aren't read as keys; after --,
// so a leading "-" isn't read as flags; and a trailing ";", which tmux
// takes as the end of its command, is escaped as "\;".
func TypeText(pane, text string) error {
	if strings.HasSuffix(text, ";") {
		text = strings.TrimSuffix(text, ";") + `\;`
	}
	return run("send-keys", "-t", pane, "-l", "--", text)
}

// SendLine types a command into a pane and presses Enter.
func SendLine(pane, text string) error {
	if err := TypeText(pane, text); err != nil {
		return err
	}
	return run("send-keys", "-t", pane, "Enter")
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
	Socket    string // the server's socket, as $TMUX names it: pane ids repeat across servers
}

const paneFormat = "#{pane_id}\t#{pane_pid}\t#{window_id}\t#{session_name}\t#{@ws_pane}\t#{@ws_session}\t#{&&:#{pane_active},#{window_active}}\t#{socket_path}"

func parsePane(line string) (Pane, bool) {
	f := strings.Split(line, "\t")
	if len(f) != 8 {
		return Pane{}, false
	}
	pid, _ := strconv.Atoi(f[1])
	return Pane{ID: f[0], PID: pid, Window: f[2], Session: f[3], WsPane: f[4], WsSession: f[5], Active: f[6] == "1", Socket: f[7]}, true
}

// ErrNoServer is ListPanes, ListAllWindows or KillServer failing because
// no tmux server is running.
var ErrNoServer = errors.New("no tmux server running")

// noServer reports whether a tmux command failed because no server runs:
// tmux finds no socket, or nothing listening on it, or the server exited
// while the command ran ("server exited unexpectedly"), as it does once
// its last session is killed: a command that lands while it shuts down
// gets that, not "no server running".
func noServer(err error) bool {
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return false
	}
	msg := string(exit.Stderr)
	return strings.Contains(msg, "no server running") || strings.Contains(msg, "error connecting to") ||
		strings.Contains(msg, "server exited unexpectedly")
}

// Unavailable reports whether err, from ListPanes, means tmux has nothing
// running: no server runs, or there is no tmux binary.
func Unavailable(err error) bool {
	return errors.Is(err, ErrNoServer) || errors.Is(err, exec.ErrNotFound)
}

// ListPanes lists every pane on the server. Its error wraps ErrNoServer
// when no server runs, and exec.ErrNotFound when there's no tmux binary.
func ListPanes() ([]Pane, error) { return ListPanesContext(context.Background()) }

// ListPanesContext is ListPanes, killing tmux once ctx ends.
func ListPanesContext(ctx context.Context) ([]Pane, error) {
	out, err := ListAllPanesContext(ctx, paneFormat)
	if err != nil {
		if noServer(err) {
			return nil, fmt.Errorf("tmux list-panes: %w", ErrNoServer)
		}
		return nil, fmt.Errorf("tmux list-panes: %w", err)
	}
	var panes []Pane
	for _, line := range strings.Split(out, "\n") {
		if p, ok := parsePane(line); ok {
			panes = append(panes, p)
		}
	}
	return panes, nil
}

// PaneInfo reads one pane, with whether you're looking at it.
func PaneInfo(target string) (Pane, error) {
	p, err := ReadPane(target)
	if err != nil {
		return p, err
	}
	p.Looking = p.Active && FocusedSessions()[p.Session]
	return p, nil
}

// ReadPane reads one pane in one call to tmux: its process, tags and
// server, without whether you're looking at it (Looking is false).
func ReadPane(target string) (Pane, error) {
	out, err := command("display-message", "-p", "-t", target, paneFormat).Output()
	if err != nil {
		return Pane{}, fmt.Errorf("tmux pane %s: %v", target, err)
	}
	p, ok := parsePane(strings.TrimRight(string(out), "\n"))
	if !ok {
		return Pane{}, fmt.Errorf("tmux pane %s: unexpected %q", target, out)
	}
	return p, nil
}

// FocusedSessions are the sessions a client shows while its terminal has
// focus (tmux knows with focus-events on).
func FocusedSessions() map[string]bool { return FocusedSessionsContext(context.Background()) }

// FocusedSessionsContext is FocusedSessions, killing tmux once ctx ends.
func FocusedSessionsContext(ctx context.Context) map[string]bool {
	out, err := commandContext(ctx, "list-clients", "-F", "#{client_session}\t#{client_flags}").Output()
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
	return SetPaneOptionContext(context.Background(), pane, key, value)
}

// SetPaneOptionContext is SetPaneOption, killing tmux once ctx ends.
func SetPaneOptionContext(ctx context.Context, pane, key, value string) error {
	out, err := commandContext(ctx, "set-option", "-p", "-t", pane, key, value).CombinedOutput()
	if err != nil {
		return fmt.Errorf("tmux set-option %s on %s: %v: %s", key, pane, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// ClaimPaneOption sets a pane option unless it's already set, and returns
// the value it holds. tmux runs one command at a time, so when two callers
// race, both get the first one's value.
func ClaimPaneOption(pane, key, value string) (string, error) {
	return ClaimPaneOptionContext(context.Background(), pane, key, value)
}

// ClaimPaneOptionContext is ClaimPaneOption, killing tmux once ctx ends.
func ClaimPaneOptionContext(ctx context.Context, pane, key, value string) (string, error) {
	out, err := commandContext(ctx, "set-option", "-p", "-o", "-t", pane, key, value).CombinedOutput()
	if err != nil && !strings.Contains(string(out), "already set") {
		return "", fmt.Errorf("tmux set-option %s on %s: %v: %s", key, pane, err, strings.TrimSpace(string(out)))
	}
	got, err := outputContext(ctx, "display-message", "-p", "-t", pane, "#{"+key+"}")
	if err == nil && got == "" {
		err = fmt.Errorf("tmux: %s on %s is empty after setting it", key, pane)
	}
	return got, err
}

// SetWindowOption sets a user option on a window; "" unsets it.
func SetWindowOption(window, key, value string) error {
	return SetWindowOptionContext(context.Background(), window, key, value)
}

// SetWindowOptionContext is SetWindowOption, killing tmux once ctx ends.
func SetWindowOptionContext(ctx context.Context, window, key, value string) error {
	args := []string{"set-option", "-w", "-t", window, key, value}
	if value == "" {
		args = []string{"set-option", "-w", "-u", "-t", window, key}
	}
	out, err := commandContext(ctx, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("tmux set-option %s on %s: %v: %s", key, window, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// run runs a tmux command on wisp's server.
func run(args ...string) error {
	out, err := command(args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("tmux %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// output runs a tmux command and returns what it printed.
func output(args ...string) (string, error) {
	out, err := command(args...).Output()
	return strings.TrimRight(string(out), "\n"), err
}

// outputContext is output, killing tmux once ctx ends.
func outputContext(ctx context.Context, args ...string) (string, error) {
	out, err := commandContext(ctx, args...).Output()
	return strings.TrimRight(string(out), "\n"), err
}

// SwitchToPane switches the client to a pane's session, window and pane.
func SwitchToPane(pane string) error {
	if err := run("switch-client", "-t", pane); err != nil {
		return err
	}
	_ = run("select-window", "-t", pane) // best-effort: the select-pane below is what's reported
	return run("select-pane", "-t", pane)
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

// DisplayMessage prints format for a target ("" for the current client's),
// as display-message -p does.
func DisplayMessage(target, format string) (string, error) {
	return DisplayMessageContext(context.Background(), target, format)
}

// DisplayMessageContext is DisplayMessage, killing tmux once ctx ends.
func DisplayMessageContext(ctx context.Context, target, format string) (string, error) {
	args := []string{"display-message", "-p"}
	if target != "" {
		args = append(args, "-t", target)
	}
	return outputContext(ctx, append(args, format)...)
}

// ShowMessage shows text in the status line for a moment, as display-message
// does.
func ShowMessage(text string) error {
	return run("display-message", text)
}

// ListSessions prints format for every session.
func ListSessions(format string) (string, error) {
	return output("list-sessions", "-F", format)
}

// ListWindows prints format for each window of a session.
func ListWindows(session, format string) (string, error) {
	return output("list-windows", "-t", SessionTarget(session), "-F", format)
}

// ListAllWindows prints format for each window on the server. Its error
// wraps ErrNoServer when no server runs.
func ListAllWindows(format string) (string, error) {
	return ListAllWindowsContext(context.Background(), format)
}

// ListAllWindowsContext is ListAllWindows, killing tmux once ctx ends.
func ListAllWindowsContext(ctx context.Context, format string) (string, error) {
	out, err := outputContext(ctx, "list-windows", "-a", "-F", format)
	if noServer(err) {
		return "", fmt.Errorf("tmux list-windows: %w", ErrNoServer)
	}
	if err != nil {
		return "", fmt.Errorf("tmux list-windows: %w", err)
	}
	return out, nil
}

// ListAllPanes prints format for each pane on the server.
func ListAllPanes(format string) (string, error) {
	return ListAllPanesContext(context.Background(), format)
}

// ListAllPanesContext is ListAllPanes, killing tmux once ctx ends.
func ListAllPanesContext(ctx context.Context, format string) (string, error) {
	return outputContext(ctx, "list-panes", "-a", "-F", format)
}

// WindowPane is one pane of a window, as WindowPanes reads it.
type WindowPane struct {
	ID           string // %N
	InMode       bool   // in a mode, such as copy mode, that takes the keys typed
	StartCommand string // the command the pane started with, as tmux keeps it
}

// WindowPanes are the panes of the session's window with that name, in
// order; none when it has no such window.
func WindowPanes(session, name string) ([]WindowPane, error) {
	out, err := ListSessionPanes(session, "#{window_name}\t#{pane_id}\t#{pane_in_mode}\t#{pane_start_command}")
	if err != nil {
		return nil, err
	}
	var panes []WindowPane
	for _, line := range strings.Split(out, "\n") {
		f := strings.SplitN(line, "\t", 4)
		if len(f) == 4 && f[0] == name {
			panes = append(panes, WindowPane{ID: f[1], InMode: f[2] == "1", StartCommand: f[3]})
		}
	}
	return panes, nil
}

// LeaveMode takes a pane out of the mode it's in (copy, clock or tree
// mode), so the keys typed next reach its process. copy-mode -q leaves
// any mode; send-keys -X cancel leaves only copy mode.
func LeaveMode(pane string) error {
	return run("copy-mode", "-q", "-t", pane)
}

// ListSessionPanes prints format for each pane of a session, in all its windows.
func ListSessionPanes(session, format string) (string, error) {
	return output("list-panes", "-s", "-t", SessionTarget(session), "-F", format)
}

// ListClients prints format for each client, or each client of a session
// when session isn't "".
func ListClients(session, format string) (string, error) {
	args := []string{"list-clients"}
	if session != "" {
		args = append(args, "-t", SessionTarget(session))
	}
	return output(append(args, "-F", format)...)
}

// ShowGlobalOption reads a global option's value.
func ShowGlobalOption(name string) (string, error) {
	return output("show-options", "-gv", name)
}

// SetGlobalOption sets a global option.
func SetGlobalOption(name, value string) error {
	return run("set-option", "-g", name, value)
}

// SetGlobalHook sets a global hook to run a tmux command.
func SetGlobalHook(hook, command string) error {
	return run("set-hook", "-g", hook, command)
}

// BindRunShell binds a prefix key to run a shell command in the background.
func BindRunShell(key, shellCmd string) error {
	return run("bind-key", key, "run-shell", "-b", shellCmd)
}

// KillWindow closes a window, by id.
func KillWindow(window string) error {
	return run("kill-window", "-t", window)
}

// KillSessionTarget kills the session a -t target names, and reports an
// error when there is none. KillSession is for a session by name.
func KillSessionTarget(target string) error {
	return run("kill-session", "-t", target)
}

// SelectWindow makes a window, or a pane's window, the current one.
func SelectWindow(target string) error {
	return run("select-window", "-t", target)
}

// SelectPane makes a pane the active one in its window.
func SelectPane(pane string) error {
	return run("select-pane", "-t", pane)
}

// SelectLayout arranges a window's panes in a layout.
func SelectLayout(window, layout string) error {
	return run("select-layout", "-t", window, layout)
}

// SwitchClient switches a client ("" for the current one) to each target in
// turn, in one tmux command, so it ends on the last.
func SwitchClient(client string, targets ...string) error {
	var args []string
	for i, t := range targets {
		if i > 0 {
			args = append(args, ";")
		}
		args = append(args, "switch-client")
		if client != "" {
			args = append(args, "-c", client)
		}
		args = append(args, "-t", t)
	}
	return run(args...)
}

// DetachClient detaches the current client: from a pane, the one viewing
// its session, most recently used first.
func DetachClient() error { return run("detach-client") }

// SendKey presses a key, by tmux's name for it, in a pane.
func SendKey(target, key string) error { return run("send-keys", "-t", target, key) }

// NewSessionOptions describes a new session's first window.
type NewSessionOptions struct {
	Name, Window, Dir string
	Format            string            // what to print about the new window
	Env               map[string]string // the session's environment
	Width, Height     int               // 0 for tmux's default size
	Command           string            // the shell command its window runs, "" for a shell
	ID                string            // the session's @ws_session, "" for none
	// Environ is the environment the session starts with, and the tmux
	// server when none runs: the run's that opens it (commandIn). nil is
	// this process's.
	Environ []string
}

// NewSession starts a detached session and prints Format for its first window.
func NewSession(o NewSessionOptions) (string, error) {
	args := []string{"new-session", "-d", "-P", "-F", o.Format, "-s", o.Name, "-n", o.Window, "-c", o.Dir}
	args = append(args, EnvArgs(o.Env)...)
	if o.Width > 0 && o.Height > 0 {
		args = append(args, "-x", strconv.Itoa(o.Width), "-y", strconv.Itoa(o.Height))
	}
	if o.Command != "" {
		args = append(args, o.Command)
	}
	out, err := commandIn(o.Environ, append(args, TagArgs(o.Name, o.ID)...)...).Output()
	return strings.TrimRight(string(out), "\n"), err
}

// NewWindow opens a window in the background in a session and prints format
// for it.
func NewWindow(session, name, dir, format string) (string, error) {
	return output("new-window", "-d", "-P", "-F", format, "-t", SessionTarget(session), "-n", name, "-c", dir)
}

// SplitWindow splits a window in the background and prints the new pane's id.
func SplitWindow(window, dir string) (string, error) {
	return output("split-window", "-d", "-P", "-F", "#{pane_id}", "-t", window, "-c", dir)
}
