package command

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"wisp/config"
	"wisp/lib/client"
	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	setupruns "wisp/lib/domain-setup/runs"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/process"
	"wisp/lib/gateway/scripts"
	"wisp/lib/wire"
)

const (
	setupUsage         = "usage: wisp setup [<task>[/<repo>]]"
	internalSetupUsage = "usage: wisp _setup <setup run> <task>/<repo>"
)

// RunSetup handles `wisp setup [<task>[/<repo>]]`, which reruns the setup of
// one repo's worktree, or of every worktree in the task, and the form wisp
// types into the session's wait_for_setup window:
//
//	wisp setup --wait <task>/<repo>   holds the window until setup succeeds
//
// It asks wispd, which writes every setup run; it never opens the store.
func RunSetup(args []string) error {
	switch {
	case len(args) == 2 && args[0] == "--wait":
		return waitForSetup(args[1])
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

// RunInternalSetup handles `wisp _setup <setup run> <task>/<repo>`, the
// setup window's process (setupInWindow). The run is its qid, as its
// window types it, or its display id.
func RunInternalSetup(args []string) error {
	if len(args) != 2 || !isSetupRunRef(args[0]) {
		return errs.UsageText(internalSetupUsage)
	}
	return setupInWindow(args[0], args[1])
}

// rerun is `wisp setup [<task>[/<repo>]]` (POST /v1/tasks/setup): each
// worktree's setup reruns in its setup window when the session is
// running, which wispd opens; otherwise right here, one after another
// (setupHere). It goes on past one that can't start, and fails if any
// did, having said why for each. An agent reruns only its own task's and
// its sub tasks'.
func rerun(name string) error {
	ctx := context.Background()
	c, err := daemon(ctx)
	if err != nil {
		return err
	}
	var steps wire.SetupSteps
	if err := c.Do(ctx, readBudget, http.MethodPost, wire.PathSetupTask, wire.SetupTask{TaskRef: wire.TaskRef{Ref: name}}, &steps); err != nil {
		sayLines(err, nil)
		return fromWire(err)
	}
	failed := false
	for _, s := range steps.Steps {
		sayLines(nil, s.Lines)
		failed = failed || s.Failed
		if s.Here != nil {
			if err := setupHere(ctx, c, *s.Here); err != nil {
				fmt.Fprintf(os.Stderr, "wisp: %v\n", err)
				failed = true
			}
		}
	}
	if failed {
		return errs.Quiet(errs.Internal)
	}
	return nil
}

// setupHere runs the setup of a worktree with no session right here,
// holding its setup lock, so a second wisp setup can't run beside it and
// the picker shows it running. wispd begins the run once the lock is
// held, and records its end.
func setupHere(ctx context.Context, c *client.Client, h wire.SetupHere) error {
	release, err := setupruns.Hold(h.Lock)
	if errors.Is(err, setupruns.ErrRunning) {
		return fmt.Errorf("%w for %s", setupruns.ErrRunning, h.Address)
	}
	if err != nil {
		return err
	}
	defer release()
	var run wire.SetupRun
	if err := c.Do(ctx, readBudget, http.MethodPost, wire.PathSetupTask,
		wire.SetupTask{TaskRef: wire.TaskRef{Ref: h.Address}, Here: true}, &run); err != nil {
		sayLines(err, nil)
		return fromWire(err)
	}
	code, err := runSetupScript(ctx, run.SetupScript)
	if err != nil {
		return err
	}
	finishSetup(ctx, c, run.ID, code)
	if code != 0 {
		return fmt.Errorf("setup failed for %s (exit %d); log: %s", h.Address, code, run.Log)
	}
	return nil
}

// setupInWindow is the setup window's process: it posts each moment of
// its run to wispd (POST /v1/setup/{id}/started, then finished), which
// records them, and runs the commands wispd answers. On success it
// returns and the window closes; on failure it waits for r (retry: wispd
// begins the next run) or q (close: wispd clears the window's status),
// and then fails quietly: the window already shows why. The run, ref,
// must be address's. With wispd not answering it says why and waits for
// q. wisp opens the window without an agent's variables
// (actor.AgentVars); an agent that runs this itself is checked against
// the run's task, as wisp setup is.
func setupInWindow(ref, address string) error {
	ctx := context.Background()
	c, err := daemon(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "wisp: %v\n", err)
		waitKey("q close")
		return errs.Quiet(errs.Internal)
	}
	var run wire.SetupRun
	if err := c.Do(ctx, readBudget, http.MethodPost, wire.SetupAction(ref, wire.SetupStartedAction),
		wire.SetupStarted{TaskRef: wire.TaskRef{Ref: address}, Pane: os.Getenv("TMUX_PANE")}, &run); err != nil {
		sayLines(err, nil)
		return fromWire(err)
	}
	fmt.Printf("\033[1mws: setting up %s\033[0m\n", address)
	for {
		code, err := runSetupScript(ctx, run.SetupScript)
		if err != nil {
			fmt.Fprintf(os.Stderr, "wisp: %v\n", err)
			waitKey("q close")
			return errs.Quiet(errs.Internal)
		}
		finishSetup(ctx, c, run.ID, code)
		if code == 0 {
			return nil
		}
		fmt.Printf("\nlog: %s\n", run.Log)
		if waitKey("r retry · q close") != 'r' {
			if err := c.Do(ctx, readBudget, http.MethodPost, wire.SetupAction(run.ID, wire.SetupClosedAction), struct{}{}, &wire.Said{}); err != nil {
				logErr("clearing the setup window's status", fromWire(err))
			}
			return errs.Quiet(errs.Internal)
		}
		var next wire.SetupRun
		if err := c.Do(ctx, readBudget, http.MethodPost, wire.SetupAction(run.ID, wire.SetupRetryAction), struct{}{}, &next); err != nil {
			sayLines(err, nil)
			fmt.Fprintf(os.Stderr, "wisp: %v\n", fromWire(err))
			waitKey("q close")
			return errs.Quiet(errs.Internal)
		}
		run = next
	}
}

// runSetupScript runs a setup run's commands as wispd gave them, here,
// writing to the terminal and the run's log (setupruns.RunScript).
func runSetupScript(ctx context.Context, s wire.SetupScript) (int, error) {
	return setupruns.RunScript(ctx, s.Script, scripts.EnvFrom(s.Env, s.Exec), s.Log, os.Stdout)
}

// finishSetup posts run id's end, with exit code code (POST
// /v1/setup/{id}/finished). While wispd misses it, it tries again for
// setupFinishRetry, then spools the end for wispd to record when it
// starts (wire.EventSetupFinished), as a hook's event is spooled. A
// refusal is said.
func finishSetup(ctx context.Context, c *client.Client, id string, code int) {
	in := wire.SetupFinished{Exit: code}
	deadline := time.Now().Add(setupFinishRetry())
	for {
		budget := max(time.Until(deadline), client.ProbeBudget)
		err := c.SetupFinished(ctx, budget, id, in)
		if err == nil {
			return
		}
		if !errors.Is(err, client.ErrMissed) {
			fmt.Fprintf(os.Stderr, "wisp: recording the setup run's end: %v\n", fromWire(err))
			return
		}
		if !time.Now().Before(deadline) {
			break
		}
		time.Sleep(min(time.Second, time.Until(deadline)))
	}
	payload, err := json.Marshal(wire.SetupFinishedEvent{Run: id, SetupFinished: in})
	if err != nil {
		logErr("spooling the setup run's end", err)
		return
	}
	r, err := defaultHookReach()
	if err == nil {
		var env wire.HookEnvelope
		if env, err = wire.NewEnvelope(wire.HarnessWisp, wire.EventSetupFinished, payload, time.Now()); err == nil {
			r.spool(env)
		}
	}
	logErr("spooling the setup run's end", err)
}

// waitForSetup is `wisp setup --wait <task>/<repo>`: it reads the
// worktree's setup from wispd (GET /v1/tasks/{ref}) every second until it
// succeeds, saying what it waits for. With no runs it returns at once. A
// failed run keeps it waiting for the retry.
func waitForSetup(ref string) error {
	ctx := context.Background()
	c, err := daemon(ctx)
	if err != nil {
		return err
	}
	said := ""
	for {
		info, err := c.Task(ctx, readBudget, ref)
		if err != nil {
			return fromWire(err)
		}
		repo, err := oneRepo(info)
		if err != nil || repo == nil {
			return err
		}
		if s := repo.Setup; s.State == setupruns.NotRun.String() || s.State == setupruns.Succeeded.String() {
			return nil
		}
		msg := "wisp: waiting for setup to finish…"
		if !repo.Setup.FinishedAt.IsZero() {
			msg = "wisp: setup failed; waiting for it to be rerun (see the setup window)…"
		}
		if msg != said {
			fmt.Println(msg)
			said = msg
		}
		time.Sleep(time.Second)
	}
}

// oneRepo is the one worktree info names (task.Target.One): the one its
// argument named, or a task's only one; nil for a task with none.
func oneRepo(info wire.TaskInfo) (*wire.TaskRepo, error) {
	repos := info.Task.Repos
	for i := range repos {
		if info.Worktree != "" && repos[i].ID == info.Worktree {
			return &repos[i], nil
		}
	}
	switch {
	case info.Worktree != "":
		return nil, errs.New(errs.NotFound, "%s has no worktree %s", info.Task.Name, info.Worktree)
	case len(repos) == 0:
		return nil, nil
	case len(repos) == 1:
		return &repos[0], nil
	}
	return nil, task.MoreThanOne(info.Task.Name, repos[0].Address)
}

// displayIDPattern is a display id: 8 characters of lowercase base32.
var displayIDPattern = regexp.MustCompile(`^[a-z2-7]{8}$`)

// isSetupRunRef reports whether s names a setup run: its qid, or a display
// id.
func isSetupRunRef(s string) bool {
	_, err := qid.ParseOf[qid.SetupRun](s)
	return err == nil || displayIDPattern.MatchString(s)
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
