package command

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"ws/config"
	"ws/hook"
	"ws/setup"
	"ws/status"
	"ws/store"
	"ws/tmux"
	"ws/workspace"
)

const setupWindow = "setup"

// RunSetup handles `ws setup [name]`, which reruns a workspace's setup, and
// the two forms ws uses inside the session:
//
//	ws setup --run <id> <name>   the setup window's process
//	ws setup --wait <name>       holds a wait_for_setup window until setup succeeds
func RunSetup(args []string) {
	usage := func() {
		fmt.Fprintln(os.Stderr, "usage: ws setup [name]")
		os.Exit(1)
	}
	switch {
	case len(args) == 3 && args[0] == "--run":
		id, err := strconv.ParseInt(args[1], 10, 64)
		if err != nil {
			usage()
		}
		runInWindow(id, args[2])
	case len(args) == 2 && args[0] == "--wait":
		st := openStore()
		w := resolve(st, args[1])
		err := setup.Wait(st, w.ID, time.Second, os.Stdout)
		st.Close()
		if err != nil {
			fatal("%v", err)
		}
	case len(args) <= 1 && (len(args) == 0 || !strings.HasPrefix(args[0], "-")):
		name := ""
		if len(args) == 1 {
			name = args[0]
		}
		rerun(name)
	default:
		usage()
	}
}

// rerun is `ws setup [name]`: in the session's setup window when the
// session is running, otherwise right here.
func rerun(name string) {
	st := openStore()
	defer st.Close()
	var w *workspace.Workspace
	if name == "" {
		w = currentWorkspace(st)
	} else {
		w = resolve(st, name)
	}
	cfg := loadConfig()
	cmds := cfg.SetupFor(w.Repo)
	if len(cmds) == 0 {
		fmt.Printf("ws: no setup configured for %s (add setup = [...] to config.toml)\n", w.Qualified())
		return
	}

	session := w.SessionName()
	if tmux.SessionExists(session) {
		if tmux.WindowExists(session, setupWindow) {
			fatal("the setup window is already open in %s:%s (press r there to retry)", session, setupWindow)
		}
		id, err := setup.Begin(st, w)
		if err != nil {
			fatal("%v", err)
		}
		if err := openSetupWindow(w, id); err != nil {
			fatal("%v", err)
		}
		fmt.Printf("ws: setup started in %s:%s\n", session, setupWindow)
		return
	}

	id, err := setup.Begin(st, w)
	if err != nil {
		fatal("%v", err)
	}
	r, err := setup.Execute(st, id, cmds, setupEnv(cfg, w), os.Stdout)
	if err != nil {
		fatal("%v", err)
	}
	if !r.Succeeded() {
		fmt.Fprintf(os.Stderr, "ws: setup failed; log: %s\n", r.LogPath)
		os.Exit(*r.ExitCode)
	}
}

// runInWindow is the setup window's process. On success it exits and the
// window closes; on failure it waits for r (retry) or q (close).
func runInWindow(id int64, name string) {
	st := openStore()
	defer st.Close()
	w := resolve(st, name)
	cfg := loadConfig()
	cmds := cfg.SetupFor(w.Repo)
	env := setupEnv(cfg, w)

	fmt.Printf("\033[1mws: setting up %s\033[0m\n", w.Qualified())
	pane := os.Getenv("TMUX_PANE")
	setStatus := func(s status.Status, reason string) {
		if pane != "" {
			report(st, pane, status.Change{Status: s, Reason: reason, Agent: "setup", Source: status.SourceSetup}, s == status.NeedsYou)
		}
	}
	for {
		setStatus(status.Working, "")
		r, err := setup.Execute(st, id, cmds, env, os.Stdout)
		if err != nil {
			fmt.Fprintf(os.Stderr, "ws: %v\n", err)
			waitKey("q close")
			os.Exit(1)
		}
		if r.Succeeded() {
			setStatus(status.None, "")
			return
		}
		setStatus(status.NeedsYou, status.ReasonSetupFailed)
		fmt.Printf("\nlog: %s\n", r.LogPath)
		if waitKey("r retry · q close") != 'r' {
			setStatus(status.None, "")
			os.Exit(1)
		}
		if id, err = setup.Begin(st, w); err != nil {
			fatal("%v", err)
		}
	}
}

// waitKey shows the keys and reads one keypress, without needing Enter.
func waitKey(keys string) byte {
	fmt.Printf("\033[7m %s \033[0m ", keys)
	stty := func(args ...string) (string, error) {
		cmd := exec.Command("stty", args...)
		cmd.Stdin = os.Stdin
		out, err := cmd.Output()
		return strings.TrimSpace(string(out)), err
	}
	if saved, err := stty("-g"); err == nil {
		if _, err := stty("-icanon", "-echo", "min", "1"); err == nil {
			defer stty(saved)
		}
	}
	b := make([]byte, 1)
	for {
		if _, err := os.Stdin.Read(b); err != nil {
			return 'q'
		}
		switch b[0] {
		case 'r', 'R':
			fmt.Println()
			return 'r'
		case 'q', 'Q', 3, 4: // also ctrl-c, ctrl-d
			fmt.Println()
			return 'q'
		}
	}
}

// beginSetup records a run before the session is built, for ws add and ws
// resume (0 when no setup is configured). It comes before the session's
// windows so wait_for_setup windows find the run and wait for it.
func beginSetup(st *store.Store, cfg *config.Config, w *workspace.Workspace) int64 {
	if len(cfg.SetupFor(w.Repo)) == 0 {
		return 0
	}
	id, err := setup.Begin(st, w)
	if err != nil {
		fatal("%v", err)
	}
	return id
}

func openSetupWindow(w *workspace.Workspace, id int64) error {
	cmd := strings.Join([]string{shellQuote(exe()), "setup", "--run", strconv.FormatInt(id, 10), shellQuote(w.Qualified())}, " ")
	return tmux.RunInWindow(w.SessionName(), setupWindow, w.WorktreePath, cmd, passThroughEnv())
}

// sessionWindows is the session's windows from config, with each
// wait_for_setup window held until setup succeeds.
func sessionWindows(cfg *config.Config, w *workspace.Workspace, exePath string, hasSetup bool) []tmux.WindowConfig {
	out := make([]tmux.WindowConfig, len(cfg.Windows))
	for i, win := range cfg.Windows {
		cmd := win.Command
		if hasSetup && win.WaitForSetup && cmd != "" {
			cmd = shellQuote(exePath) + " setup --wait " + shellQuote(w.Qualified()) + " && " + cmd
		}
		out[i] = tmux.WindowConfig{Name: win.Name, Command: cmd}
	}
	return out
}

func setupEnv(cfg *config.Config, w *workspace.Workspace) hook.Env {
	return hook.Env{
		Name:         w.Name,
		Repo:         w.Repo,
		WorktreePath: w.WorktreePath,
		SessionName:  w.SessionName(),
		Exec:         cfg.Exec,
		Number:       w.Number,
	}
}

// sessionEnv is what a workspace's tmux session carries in its environment.
func sessionEnv(w *workspace.Workspace) map[string]string {
	if w.Number == 0 {
		return nil
	}
	return map[string]string{"WS_NUMBER": strconv.Itoa(w.Number)}
}

// passThroughEnv carries the variables that point ws at its state into a
// new tmux window, which otherwise gets the tmux server's environment.
func passThroughEnv() map[string]string {
	env := map[string]string{}
	for _, k := range []string{"XDG_STATE_HOME", "WS_STATE_DIR", "WS_TMUX_SOCKET"} {
		if v, ok := os.LookupEnv(k); ok {
			env[k] = v
		}
	}
	return env
}

// exe is this ws binary, so windows run the same build.
func exe() string {
	p, err := os.Executable()
	if err != nil {
		return "ws"
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func loadConfig() *config.Config {
	cfg, err := config.Load()
	if err != nil {
		fatal("failed to load config: %v", err)
	}
	return cfg
}
