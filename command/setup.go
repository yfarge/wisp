package command

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"wisp/config"
	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/domain-orchestration/resume"
	eventlog "wisp/lib/domain-platform-events/log"
	policycheck "wisp/lib/domain-platform-policy/check"
	repoconfig "wisp/lib/domain-repo/config"
	"wisp/lib/domain-session/pane"
	setupconfig "wisp/lib/domain-setup/config"
	setupruns "wisp/lib/domain-setup/runs"
	"wisp/lib/domain-status/status"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/process"
	"wisp/lib/gateway/scripts"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

const setupUsage = "usage: wisp setup [<task>[/<repo>]]"

// RunSetup handles `wisp setup [<task>[/<repo>]]`, which reruns the setup of
// one repo's worktree, or of every worktree in the task, and the two forms
// wisp uses inside the session:
//
//	wisp setup --run <run> <task>/<repo>   the setup window's process
//	wisp setup --wait <task>/<repo>        holds a wait_for_setup window until setup succeeds
//
// The run is a setup run's qid, as its window types it, or its display id.
func RunSetup(args []string) error {
	switch {
	case len(args) == 3 && args[0] == "--run":
		if !isSetupRunRef(args[1]) {
			return errs.UsageText(setupUsage)
		}
		return runInWindow(args[1], args[2])
	case len(args) == 2 && args[0] == "--wait":
		st, err := openStore()
		if err != nil {
			return err
		}
		defer st.Close()
		cfg, err := loadConfig()
		if err != nil {
			return err
		}
		w, err := lookupWorktree(st, cfg.Task, args[1])
		if err != nil {
			return err
		}
		return setupruns.Wait(st, w.ID, time.Second, os.Stdout)
	case len(args) <= 1 && (len(args) == 0 || !strings.HasPrefix(args[0], "-")):
		name := ""
		if len(args) == 1 {
			name = args[0]
		}
		return rerun(name)
	default:
		return errs.UsageText(setupUsage)
	}
}

// rerun is `wisp setup [<task>[/<repo>]]`: each worktree's in its setup
// window when the session is running, otherwise right here, one after
// another. It goes on past one that can't start, and fails if any did,
// having said why for each.
// An agent reruns only its own task's and its sub tasks'.
func rerun(name string) error {
	st, err := openStore()
	if err != nil {
		return err
	}
	defer st.Close()
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	t, err := lookupChange(st, cfg.Task, name)
	if err != nil {
		return err
	}
	if err := refuseAgent(currentActor(st), "task", "setup", policycheck.Facts{Task: string(t.Task.ID)}); err != nil {
		return err
	}
	failed := false
	for _, w := range t.Worktrees() {
		if err := rerunOne(st, cfg.Repo, cfg.Setup, w); err != nil {
			fmt.Fprintf(os.Stderr, "wisp: %v\n", err)
			failed = true
		}
	}
	if failed {
		return errs.Quiet(errs.Internal)
	}
	return nil
}

func rerunOne(st *sqlite.Store, repos repoconfig.Section, setup setupconfig.Section, w *task.Worktree) error {
	cmds := repos.SetupFor(w.Repo)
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
			return fmt.Errorf("%w for %s (wisp setup in a terminal)", setupruns.ErrRunning, w.Address())
		}
		id, _, err := beginSetupRun(st, w)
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
		return fmt.Errorf("%w for %s", setupruns.ErrRunning, w.Address())
	}
	if err != nil {
		return err
	}
	defer release()
	id, number, err := beginSetupRun(st, w)
	if err != nil {
		return err
	}
	started := time.Now()
	r, err := setupruns.Execute(context.Background(), st, id, cmds, setupEnv(setup, w, number), os.Stdout)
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
// setup window: wisp setup asks this before it reruns one.
func setupStateOf(st *sqlite.Store, w *task.Worktree) (setupruns.State, *setupruns.Run) {
	return setupruns.StateOf(st, w.ID, func() bool {
		return tmux.WindowExists(w.SessionName(), setupWindowName(w))
	})
}

// displayIDPattern is a display id: 8 characters of lowercase base32.
var displayIDPattern = regexp.MustCompile(`^[a-z2-7]{8}$`)

// isSetupRunRef reports whether s names a setup run: its qid, or a display
// id.
func isSetupRunRef(s string) bool {
	_, err := qid.ParseOf[qid.SetupRun](s)
	return err == nil || displayIDPattern.MatchString(s)
}

// setupRunOf is the setup run ref names: its qid, or the run with that
// display id. A display id no run has fails as Get fails for a run that
// isn't there.
func setupRunOf(st *sqlite.Store, ref string) (setupruns.ID, error) {
	if id, err := qid.ParseOf[qid.SetupRun](ref); err == nil {
		return id, nil
	}
	id, err := setupruns.ByDisplayID(st.DB, ref)
	if err == nil && id == "" {
		err = fmt.Errorf("setup run %s: %w", ref, sql.ErrNoRows)
	}
	return id, err
}

// runInWindow is the setup window's process. On success it returns and the
// window closes; on failure it waits for r (retry) or q (close), and then
// fails quietly: the window already shows why. The run, ref, must be
// name's. wisp opens the window without an agent's variables
// (actor.AgentVars); an agent that runs this itself is checked against
// the run's task, as wisp setup is.
func runInWindow(ref, name string) error {
	st, err := openStore()
	if err != nil {
		return err
	}
	defer st.Close()
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	w, err := lookupWorktree(st, cfg.Task, name)
	if err != nil {
		return err
	}
	id, err := setupRunOf(st, ref)
	if err != nil {
		return err
	}
	run, err := setupruns.Get(st, id)
	if err != nil {
		return err
	}
	if run.WorktreeID != w.ID {
		return errs.New(errs.Usage, "setup run %s isn't %s's", id.DisplayID(), w.Address())
	}
	if err := refuseAgent(currentActor(st), "task", "setup", policycheck.Facts{Task: string(w.TaskID)}); err != nil {
		return err
	}
	// The run's number is the task's, which Begin gave it before the window
	// opened; this process reads it from ports.
	number, err := resume.Number(st, w.TaskID, w.SessionName())
	if err != nil {
		return err
	}
	cmds := cfg.Repo.SetupFor(w.Repo)
	env := setupEnv(cfg.Setup, w, number)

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
			_, err := report(st, tmuxPane, status.Change{Status: s, Reason: reason, Agent: "setup", Source: status.SourceSetup, SetupRunID: id.Qid(),
				Notify: s == status.NeedsYou})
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
		r, err := setupruns.Execute(context.Background(), st, id, cmds, env, os.Stdout)
		if err != nil {
			fmt.Fprintf(os.Stderr, "wisp: %v\n", err)
			waitKey("q close")
			return errs.Quiet(errs.Internal)
		}
		recordSetup(st, w, r, time.Since(started))
		if r.Succeeded() {
			setStatus(status.None, "")
			return nil
		}
		setStatus(status.NeedsYou, status.ReasonSetupFailed)
		fmt.Printf("\nlog: %s\n", r.LogPath)
		if waitKey("r retry · q close") != 'r' {
			setStatus(status.None, "")
			return errs.Quiet(errs.Internal)
		}
		if id, _, err = beginSetupRun(st, w); err != nil {
			return err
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
// resume ("" when no setup is configured). It comes before the session's
// windows so wait_for_setup windows find the run and wait for it.
func beginSetup(st *sqlite.Store, repos repoconfig.Section, w *task.Worktree) (setupruns.ID, error) {
	if len(repos.SetupFor(w.Repo)) == 0 {
		return "", nil
	}
	id, _, err := beginSetupRun(st, w)
	return id, err
}

// setupTarget is the worktree as the setup runs see it. Begin fills in
// its number.
func setupTarget(w *task.Worktree) *setupruns.Target {
	return &setupruns.Target{ID: w.ID, TaskID: w.TaskID.Qid(), Label: w.Qualified(), Path: w.Path}
}

// beginSetupRun records a setup run for w, and returns it with the number
// Begin gave w's task, which setupEnv passes on as WISP_NUMBER. The new
// run starts with no status, so the earlier runs' statuses go: a failed
// run's needs you would otherwise stay behind it.
func beginSetupRun(st *sqlite.Store, w *task.Worktree) (id setupruns.ID, number int, err error) {
	t := setupTarget(w)
	id, err = setupruns.Begin(st, t)
	if err != nil {
		return "", 0, err
	}
	logErr("clearing the statuses of earlier setup runs", status.ClearEarlierRuns(st, id.Qid()))
	return id, t.Number, nil
}

func openSetupWindow(w *task.Worktree, id setupruns.ID) error {
	return setupruns.OpenWindow(w.SessionName(), setupWindowName(w), w.Path, process.Self(), id, w.Address())
}

// setupEnv is what setup, teardown and hook scripts run in: number is the
// task's, from ports.
func setupEnv(setup setupconfig.Section, w *task.Worktree, number int) scripts.Env {
	return scripts.Env{
		Name:          w.Name,
		Repo:          w.Repo,
		WorktreePath:  w.Path,
		SessionName:   w.SessionName(),
		Exec:          setup.Exec,
		Number:        number,
		TaskQID:       string(w.TaskID),
		TaskDisplayID: w.TaskID.DisplayID(),
	}
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func loadConfig() (config.Sections, error) {
	cfg, err := config.Load()
	if err != nil {
		return config.Sections{}, errs.New(errs.Internal, "failed to load config: %w", err)
	}
	return cfg.Sections(), nil
}
