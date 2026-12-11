package command

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"wisp/config"
	"wisp/lib/common/errs"
	eventlog "wisp/lib/domain-platform-events/log"
	policycheck "wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-session/pane"
	setupruns "wisp/lib/domain-setup/runs"
	"wisp/lib/domain-status/status"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/process"
	"wisp/lib/gateway/scripts"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

const setupWindow = "setup"

// RunSetup handles `wisp setup [<task>[/<repo>]]`, which reruns the setup of
// one repo's worktree, or of every worktree in the task, and the two forms
// wisp uses inside the session:
//
//	wisp setup --run <id> <task>/<repo>   the setup window's process
//	wisp setup --wait <task>/<repo>       holds a wait_for_setup window until setup succeeds
func RunSetup(args []string) {
	usage := func() {
		fmt.Fprintln(os.Stderr, "usage: wisp setup [<task>[/<repo>]]")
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
		st := orExit(openStore())
		w := orExit(lookupWorktree(st, orExit(loadConfig()), args[1]))
		err := setupruns.Wait(st, w.ID, time.Second, os.Stdout)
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

// rerun is `wisp setup [<task>[/<repo>]]`: each worktree's in its setup
// window when the session is running, otherwise right here, one after
// another. It goes on past one that can't start, and fails if any did.
// An agent reruns only its own task's and its sub tasks'.
func rerun(name string) {
	st := orExit(openStore())
	defer st.Close()
	cfg := orExit(loadConfig())
	t := orExit(lookupChange(st, cfg, name))
	exitOn(refuseAgent(currentActor(st), "task", "setup", policycheck.Facts{Task: string(t.Task.ID)}))
	failed := false
	for _, w := range t.Worktrees() {
		if err := rerunOne(st, cfg, w); err != nil {
			fmt.Fprintf(os.Stderr, "wisp: %v\n", err)
			failed = true
		}
	}
	if failed {
		os.Exit(1)
	}
}

func rerunOne(st *sqlite.Store, cfg *config.Config, w *task.Worktree) error {
	cmds := cfg.SetupFor(w.Repo)
	if len(cmds) == 0 {
		fmt.Printf("wisp: no setup configured for %s (add setup = [...] to config.toml)\n", w.Address())
		return nil
	}

	session := w.SessionName()
	if tmux.SessionExists(session) {
		if tmux.WindowExists(session, setupWindowName(w)) {
			return fmt.Errorf("the setup window is already open in %s:%s (press r there to retry)", session, setupWindowName(w))
		}
		if state, _ := setupStateOf(st, w); state == setupruns.Running {
			return fmt.Errorf("setup is already running for %s (wisp setup in a terminal)", w.Address())
		}
		id, err := beginSetupRun(st, w)
		if err != nil {
			return err
		}
		if err := openSetupWindow(w, id); err != nil {
			return err
		}
		fmt.Printf("wisp: setup started in %s:%s\n", session, setupWindowName(w))
		return nil
	}

	// No session: it runs right here, holding the lock so that a second
	// wisp setup can't run beside it and the picker shows it running.
	release, err := setupruns.Lock(st, w.ID)
	if errors.Is(err, setupruns.ErrRunning) {
		return fmt.Errorf("setup is already running for %s", w.Address())
	}
	if err != nil {
		return err
	}
	defer release()
	id, err := beginSetupRun(st, w)
	if err != nil {
		return err
	}
	started := time.Now()
	r, err := setupruns.Execute(st, id, cmds, setupEnv(cfg, w), os.Stdout)
	if err != nil {
		return err
	}
	recordSetup(st, w, r, time.Since(started))
	if !r.Succeeded() {
		return fmt.Errorf("setup failed for %s (exit %d); log: %s", w.Address(), *r.ExitCode, r.LogPath)
	}
	return nil
}

// setupStateOf is where a worktree's latest setup stands, counting its
// setup window: the picker, wisp info and wisp setup all ask this.
func setupStateOf(st *sqlite.Store, w *task.Worktree) (setupruns.State, *setupruns.Run) {
	return setupruns.StateOf(st, w.ID, func() bool {
		return tmux.WindowExists(w.SessionName(), setupWindowName(w))
	})
}

// setupFailed reports whether setup needs you: a command failed, or the
// run ended without finishing.
func setupFailed(s setupruns.State) bool { return s == setupruns.Failed || s == setupruns.Died }

// runInWindow is the setup window's process. On success it exits and the
// window closes; on failure it waits for r (retry) or q (close). The run
// must be name's. wisp opens the window without CLAUDECODE; an agent that
// runs this itself is checked against the run's task, as wisp setup is.
func runInWindow(id int64, name string) {
	st := orExit(openStore())
	defer st.Close()
	cfg := orExit(loadConfig())
	w := orExit(lookupWorktree(st, cfg, name))
	run, err := setupruns.Get(st, id)
	if err != nil {
		fatal("%v", err)
	}
	if run.WorktreeID != w.ID {
		fatal("setup run %d isn't %s's", id, w.Address())
	}
	exitOn(refuseAgent(currentActor(st), "task", "setup", policycheck.Facts{Task: string(w.TaskID)}))
	cmds := cfg.SetupFor(w.Repo)
	env := setupEnv(cfg, w)

	fmt.Printf("\033[1mws: setting up %s\033[0m\n", w.Address())
	tmuxPane := os.Getenv("TMUX_PANE")
	// Each run the window starts records the window's pane: the window
	// shows the status of the newest run recorded in it. A pane that
	// couldn't be registered is tried again at the next run.
	var paneID pane.ID
	resolvePane := func() {
		if tmuxPane != "" && paneID == "" {
			p, err := registerPane(st, tmuxPane)
			logErr("registering the setup window's pane", err)
			paneID = pane.ID(p.WsPane)
		}
	}
	// The status is the run's: a setup window has no agent. A retry is a
	// new run, so it reads id as it is at each report.
	setStatus := func(s status.Status, reason string) {
		if tmuxPane != "" {
			_, err := report(st, tmuxPane, status.Change{Status: s, Reason: reason, Agent: "setup", Source: status.SourceSetup, SetupRunID: id}, s == status.NeedsYou)
			logErr("reporting setup status", err)
		}
	}
	for {
		resolvePane()
		if paneID != "" {
			logErr("recording the setup window's pane", setupruns.SetPane(st, id, paneID))
		}
		setStatus(status.Working, "")
		started := time.Now()
		r, err := setupruns.Execute(st, id, cmds, env, os.Stdout)
		if err != nil {
			fmt.Fprintf(os.Stderr, "wisp: %v\n", err)
			waitKey("q close")
			os.Exit(1)
		}
		recordSetup(st, w, r, time.Since(started))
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
		if id, err = beginSetupRun(st, w); err != nil {
			fatal("%v", err)
		}
	}
}

// recordSetup logs a finished setup run: its exit code and how long its
// commands took.
func recordSetup(st *sqlite.Store, w *task.Worktree, r *setupruns.Run, took time.Duration) {
	if r == nil || r.ExitCode == nil {
		return
	}
	recordEvent(st, currentActor(st), eventlog.Event{Kind: eventlog.SetupFinished, Task: w.TaskName, TaskID: w.TaskID.Qid(), Repo: w.RepoName,
		Detail: map[string]any{"exit": *r.ExitCode, "seconds": took.Round(time.Millisecond).Seconds()}})
}

// waitKey shows the keys and reads one keypress, without needing Enter.
func waitKey(keys string) byte {
	fmt.Printf("\033[7m %s \033[0m ", keys)
	stty := process.Stty
	if saved, err := stty("-g"); err == nil {
		if _, err := stty("-icanon", "-echo", "min", "1"); err == nil {
			defer func() { _, _ = stty(saved) }() // best-effort terminal restore; nowhere to report it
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

// beginSetup records a run before the session is built, for wisp add and wisp
// resume (0 when no setup is configured). It comes before the session's
// windows so wait_for_setup windows find the run and wait for it.
func beginSetup(st *sqlite.Store, cfg *config.Config, w *task.Worktree) (int64, error) {
	if len(cfg.SetupFor(w.Repo)) == 0 {
		return 0, nil
	}
	return beginSetupRun(st, w)
}

// setupTarget is the worktree as the setup runs see it.
func setupTarget(w *task.Worktree) *setupruns.Target {
	return &setupruns.Target{ID: w.ID, TaskID: w.TaskID.Qid(), Label: w.Qualified(), Path: w.Path, Number: w.Number}
}

// beginSetupRun records a setup run for w. It copies the number the run
// assigned back to w, which setupEnv reads for WISP_NUMBER. The new run
// starts with no status, so the earlier runs' statuses go: a failed run's
// needs you would otherwise stay behind it.
func beginSetupRun(st *sqlite.Store, w *task.Worktree) (int64, error) {
	t := setupTarget(w)
	id, err := setupruns.Begin(st, t)
	if err != nil {
		return 0, err
	}
	w.Number = t.Number
	logErr("clearing the statuses of earlier setup runs", status.ClearEarlierRuns(st, id))
	return id, nil
}

func openSetupWindow(w *task.Worktree, id int64) error {
	cmd := strings.Join([]string{shellQuote(process.Self()), "setup", "--run", strconv.FormatInt(id, 10), shellQuote(w.Address())}, " ")
	return tmux.RunInWindow(w.SessionName(), setupWindowName(w), w.Path, cmd, passThroughEnv())
}

func setupEnv(cfg *config.Config, w *task.Worktree) scripts.Env {
	return scripts.Env{
		Name:          w.Name,
		Repo:          w.Repo,
		WorktreePath:  w.Path,
		SessionName:   w.SessionName(),
		Exec:          cfg.Exec,
		Number:        w.Number,
		TaskQID:       string(w.TaskID),
		TaskDisplayID: w.TaskID.DisplayID(),
	}
}

// sessionEnv is what a session carries in its environment. A task's
// worktrees share its number.
func sessionEnv(members []*task.Worktree) map[string]string {
	for _, w := range members {
		if w.Number > 0 {
			return map[string]string{"WISP_NUMBER": strconv.Itoa(w.Number)}
		}
	}
	return nil
}

// passThroughEnv carries the variables that point wisp at its state into a
// new tmux window, which otherwise gets the tmux server's environment.
func passThroughEnv() map[string]string {
	env := map[string]string{}
	for _, k := range []string{"XDG_STATE_HOME", "WISP_STATE_DIR", "WISP_TMUX_SOCKET"} {
		if v, ok := os.LookupEnv(k); ok {
			env[k] = v
		}
	}
	return env
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func loadConfig() (*config.Config, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, errs.New(errs.Internal, "failed to load config: %w", err)
	}
	return cfg, nil
}
