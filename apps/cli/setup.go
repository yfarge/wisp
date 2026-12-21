package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"syscall"
	"time"

	"wisp/lib/client"
	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/gateway/launchd"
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
//	wisp setup --wait <task>/<repo>                   waits until setup succeeds or fails
//	wisp setup --wait --until-success <task>/<repo>   holds the window until setup succeeds
//
// It asks wispd, which writes every setup run; it never opens the store.
func RunSetup(args []string) error {
	switch {
	case len(args) == 2 && args[0] == "--wait":
		return waitForSetup(args[1], false)
	case len(args) == 3 && args[0] == "--wait" && args[1] == "--until-success":
		return waitForSetup(args[2], true)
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
	if err := c.Do(ctx, client.ReadBudget, http.MethodPost, wire.PathSetupTask, wire.SetupTask{TaskRef: wire.TaskRef{Ref: name}}, &steps); err != nil {
		sayLines(err, nil)
		return client.FromWire(err)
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
	release, err := scripts.HoldLock(h.Lock)
	if errors.Is(err, scripts.ErrRunning) {
		return fmt.Errorf("%w for %s", scripts.ErrRunning, h.Address)
	}
	if err != nil {
		return err
	}
	defer release()
	var run wire.SetupRun
	if err := c.Do(ctx, client.ReadBudget, http.MethodPost, wire.PathSetupTask,
		wire.SetupTask{TaskRef: wire.TaskRef{Ref: h.Address}, Here: true}, &run); err != nil {
		sayLines(err, nil)
		return client.FromWire(err)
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
// must be address's. With wispd not answering, or refusing the start, it
// says why and, in its window, waits for q. wisp opens the window without an agent's variables
// (actor.AgentVars); an agent that runs this itself is checked against
// the run's task, as wisp setup is.
func setupInWindow(ref, address string) error {
	ctx := context.Background()
	c, err := daemon(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "wisp: %v\n", err)
		waitKey(closeOnly)
		return errs.Quiet(errs.Internal)
	}
	var run wire.SetupRun
	if err := c.Do(ctx, client.ReadBudget, http.MethodPost, wire.SetupAction(ref, wire.SetupStartedAction),
		wire.SetupStarted{TaskRef: wire.TaskRef{Ref: address}, Pane: os.Getenv("TMUX_PANE")}, &run); err != nil {
		sayLines(err, nil)
		err = client.FromWire(err)
		if !onTerminal(os.Stdin) {
			return err
		}
		// In its window: say why, and keep it open until q.
		fmt.Fprintf(os.Stderr, "wisp: %v\n", err)
		waitKey(closeOnly)
		return errs.Quiet(errs.CodeOf(err))
	}
	fmt.Printf("\033[1mws: setting up %s\033[0m\n", address)
	for {
		code, err := runSetupScript(ctx, run.SetupScript)
		if err != nil {
			fmt.Fprintf(os.Stderr, "wisp: %v\n", err)
			waitKey(closeOnly)
			return errs.Quiet(errs.Internal)
		}
		finishSetup(ctx, c, run.ID, code)
		if code == 0 {
			return nil
		}
		fmt.Printf("\nlog: %s\n", run.Log)
		if waitKey(retryOrClose) != 'r' {
			if err := c.Do(ctx, client.ReadBudget, http.MethodPost, wire.SetupAction(run.ID, wire.SetupClosedAction), struct{}{}, &wire.Said{}); err != nil {
				logErr("clearing the setup window's status", client.FromWire(err))
			}
			return errs.Quiet(errs.Internal)
		}
		var next wire.SetupRun
		if err := c.Do(ctx, client.ReadBudget, http.MethodPost, wire.SetupAction(run.ID, wire.SetupRetryAction), struct{}{}, &next); err != nil {
			sayLines(err, nil)
			fmt.Fprintf(os.Stderr, "wisp: %v\n", client.FromWire(err))
			waitKey(closeOnly)
			return errs.Quiet(errs.Internal)
		}
		run = next
	}
}

// onTerminal reports whether f is a terminal, as a setup window's stdin
// is.
func onTerminal(f *os.File) bool {
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// runSetupScript runs a setup run's commands as wispd gave them, here,
// writing to the terminal and the run's log (scripts.RunLogged).
func runSetupScript(ctx context.Context, s wire.SetupScript) (int, error) {
	return scripts.RunLogged(ctx, s.Script, scripts.EnvFrom(s.Env, s.Exec), s.Log, os.Stdout)
}

// finishSetup posts run id's end, with exit code code (POST
// /v1/setup/{id}/finished). While wispd misses it, it tries again for
// setupFinishRetry, then spools the end (wire.EventSetupFinished), as a
// hook's event is spooled, which wispd records as it drains the spool:
// as it starts, and every 2 s while it runs. A refusal, as for a run
// that's gone, is said, and not tried again.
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
			fmt.Fprintf(os.Stderr, "wisp: recording the setup run's end: %v\n", client.FromWire(err))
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
	p, err := client.DefaultPaths()
	if err == nil {
		var env wire.HookEnvelope
		if env, err = wire.NewEnvelope(wire.HarnessWisp, wire.EventSetupFinished, payload, time.Now()); err == nil {
			client.SpoolHook(p, env, client.KickDetached, time.Now())
		}
	}
	logErr("spooling the setup run's end", err)
}

// waitForSetup is `wisp setup --wait [--until-success] <task>/<repo>`: it
// reads the worktree's setup from wispd (GET /v1/setup?ref=) every second
// until it succeeds, saying what it waits for. With no runs it returns at
// once. A failed run fails it, naming the run's log, and so does one that
// ended without finishing (died) and stayed so for setupDiedAfter: a new
// run is that for a moment before its window opens. With untilSuccess it
// waits on for a rerun instead. A wait window runs it with untilSuccess
// before its command (wisp setup --wait --until-success <repo> &&
// <command>), so its command starts once a rerun succeeds. It outlasts
// wispd restarting: while wispd misses, it says so once and tries again
// every second; only a refusal, as for a worktree that's gone, ends it.
// A wisp whose executable was replaced since it started runs the new one
// in its place (execSelf), to wait on as this did.
func waitForSetup(ref string, untilSuccess bool) error {
	ctx := context.Background()
	var c *client.Client
	said, down := "", false
	var diedSince time.Time
	missed := func(err error) {
		if !down {
			fmt.Fprintf(os.Stderr, "wisp: %v\nwisp: trying again until wispd answers\n", err)
			down = true
		}
		c = nil
		time.Sleep(waitEvery)
	}
	for {
		if c == nil {
			next, err := reconnect(ctx)
			var stale *client.StaleError
			switch {
			case errors.As(err, &stale) && stale.Replaced:
				return execSelf()
			case errors.Is(err, launchd.ErrNotInstalled), errors.Is(err, launchd.ErrNoLaunchctl):
				return err
			case err != nil:
				missed(err)
				continue
			}
			c = next
		}
		s, err := c.SetupState(ctx, client.ReadBudget, ref)
		if err != nil {
			if client.Refused(err) {
				return client.FromWire(err)
			}
			missed(err)
			continue
		}
		down = false
		if s.State != wire.SetupDied {
			diedSince = time.Time{}
		} else if diedSince.IsZero() {
			diedSince = time.Now()
		}
		msg := "wisp: waiting for setup to finish…"
		switch s.State {
		case wire.SetupNotRun, wire.SetupSucceeded:
			return nil
		case wire.SetupFailed:
			if !untilSuccess {
				return setupEnded(s, "failed")
			}
			msg = "wisp: setup failed; waiting for it to be rerun (see the setup window)…"
		case wire.SetupDied:
			if !untilSuccess && time.Since(diedSince) >= setupDiedAfter() {
				return setupEnded(s, "ended without finishing")
			}
		}
		if msg != said {
			fmt.Println(msg)
			said = msg
		}
		time.Sleep(waitEvery)
	}
}

// waitEvery is how often wisp setup --wait reads the setup again.
const waitEvery = time.Second

// setupEnded is wisp setup --wait's error for a setup that ended as how
// says, naming its log when it has one.
func setupEnded(s wire.SetupState, how string) error {
	if s.Log == "" {
		return errs.New(errs.Internal, "setup of %s %s", s.Address, how)
	}
	return errs.New(errs.Internal, "setup of %s %s; see %s", s.Address, how, s.Log)
}

// execSelf runs this command again in this process, with the executable
// now at this wisp's path: the new build, once an upgrade replaced it.
// Tests replace it.
var execSelf = func() error {
	return syscall.Exec(process.Self(), os.Args, os.Environ())
}

// isSetupRunRef reports whether s names a setup run: its qid, or a display
// id.
func isSetupRunRef(s string) bool {
	_, err := qid.ParseOf[qid.SetupRun](s)
	return err == nil || qid.IsDisplayID(s)
}

// prompt is what a setup window asks for: the keys it shows, and the
// keys it takes.
type prompt struct {
	shows string
	takes string
}

// A setup window's prompts: r or q after a failed run, which wisp setup
// presses r in to rerun it, and only q otherwise.
var (
	retryOrClose = prompt{shows: "r retry · q close", takes: "rq"}
	closeOnly    = prompt{shows: "q close", takes: "q"}
)

// waitKey shows p's keys and reads one keypress that p takes, without
// needing Enter (readKey). Then it drops what else was typed meanwhile,
// so a key pressed twice isn't read again by the next prompt.
func waitKey(p prompt) byte {
	fmt.Printf("\033[7m %s \033[0m ", p.shows)
	stty := process.Stty
	raw := false
	if saved, err := stty("-g"); err == nil {
		if _, err := stty("-icanon", "-echo", "min", "1"); err == nil {
			raw = true
			defer func() { _, _ = stty(saved) }() // best-effort terminal restore; nowhere to report it
		}
	}
	key := readKey(os.Stdin, p)
	fmt.Println()
	if raw {
		dropTyped(stty)
	}
	return key
}

// readKey reads keypresses from in until one p takes, and gives it in
// lower case. ctrl-c, ctrl-d and the end of in are q, which every prompt
// takes.
func readKey(in io.Reader, p prompt) byte {
	b := make([]byte, 1)
	for {
		if _, err := in.Read(b); err != nil {
			return 'q'
		}
		key := b[0]
		switch {
		case key == 3 || key == 4: // ctrl-c, ctrl-d
			return 'q'
		case key >= 'A' && key <= 'Z':
			key += 'a' - 'A'
		}
		if strings.IndexByte(p.takes, key) >= 0 {
			return key
		}
	}
}

// dropTyped reads and drops what's waiting on the terminal, without
// waiting for more (min 0, time 0).
func dropTyped(stty func(args ...string) (string, error)) {
	if _, err := stty("min", "0", "time", "0"); err != nil {
		return
	}
	b := make([]byte, 64)
	for {
		if n, err := os.Stdin.Read(b); n == 0 || err != nil {
			return
		}
	}
}
