package command

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"text/tabwriter"
	"time"

	"wisp/config"
	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/domain-orchestration/migrate"
	policycheck "wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/gateway/process"
	"wisp/lib/gateway/sqlite"
)

const workflowUsage = "usage: wisp workflow list [--all] | show <id> | resume <id> | cancel <id> [--abandon]"

// showEvery is how often show reads a run another process runs.
const showEvery = 250 * time.Millisecond

// RunWorkflow is `wisp workflow list [--all] | show <id> | resume <id> | cancel <id> [--abandon]`.
// <id> is a run's display id or qid. list and show read. resume, cancel
// and abandon check the policy as the caller, with the run's caller as
// RunTask: an agent may resume or cancel only a run an agent of its own
// task started, and may never abandon one.
func RunWorkflow(args []string) error {
	if len(args) == 0 {
		return errs.UsageText(workflowUsage)
	}
	sub, rest := args[0], args[1:]
	all, abandon := false, false
	switch sub {
	case "list":
		rest, all = takeFlag(rest, "--all")
		if len(rest) != 0 {
			return errs.UsageText(workflowUsage)
		}
	case "show", "resume", "cancel":
		if sub == "cancel" {
			rest, abandon = takeFlag(rest, "--abandon")
		}
		if len(rest) != 1 {
			return errs.UsageText(workflowUsage)
		}
	default:
		return errs.UsageText(workflowUsage)
	}
	// Abandon refuses every agent, whatever the run.
	if abandon {
		if err := policycheck.Check(actor.With(context.Background(), caller()), "workflow", "abandon", policycheck.Facts{}); err != nil {
			return err
		}
	}

	st, err := openStore()
	if err != nil {
		return err
	}
	defer st.Close()
	if sub == "list" {
		runs, err := run.List(st.DB, all)
		if err != nil {
			return err
		}
		printRuns(os.Stdout, runs, time.Now(), liveOwner)
		return nil
	}
	r, err := run.Find(st.DB, rest[0])
	if err != nil {
		return err
	}
	if sub == "show" {
		_, _, err := watchRun(st, r, os.Stdout)
		return err
	}
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	ctx := actor.With(context.Background(), currentActor(st))
	if sub == "resume" {
		return resumeRun(ctx, st, cfg, r)
	}
	return cancelRun(ctx, st, cfg, r, abandon)
}

// resumeRun finishes a parked or interrupted run in a foreground `wisp
// _run`, then shows it. An ended run, or one a live process runs, is a
// conflict.
func resumeRun(ctx context.Context, st *sqlite.Store, cfg *config.Config, r run.Run) error {
	if err := policycheck.Check(ctx, "workflow", "resume", policycheck.Facts{RunTask: run.RunTask(r)}); err != nil {
		return err
	}
	e, err := newEngine(st, cfg, os.Stderr)
	if err != nil {
		return err
	}
	if err := e.Claimable(r); err != nil {
		return err
	}
	if err := resumeInChild(r); err != nil {
		return err
	}
	return showAgain(st, r.ID)
}

// cancelRun cancels a run, checked as the caller (workflow/cancel). A run
// a live process runs is asked to cancel (RequestCancel), and shown until
// it ends; a parked or interrupted one is undone here (CancelParked), a
// migrate run once the migrate lock is free (waitForMigrateLock). With
// abandon, which the engine checks as workflow/abandon, the user's alone,
// a run parked in its undo, or a parked or interrupted run past its
// pivot, ends failed, undoing nothing (Abandon). Each then shows it.
func cancelRun(ctx context.Context, st *sqlite.Store, cfg *config.Config, r run.Run, abandon bool) error {
	if !abandon {
		if err := policycheck.Check(ctx, "workflow", "cancel", policycheck.Facts{RunTask: run.RunTask(r)}); err != nil {
			return err
		}
	}
	e, err := newEngine(st, cfg, os.Stderr)
	if err != nil {
		return err
	}
	switch {
	case abandon:
		if _, err := e.Abandon(ctx, r.ID); err != nil {
			return err
		}
	case beingRun(r):
		if err := e.RequestCancel(ctx, r.ID); err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "wisp: asked run %s to cancel; pid %d undoes it after its current activity\n", r.DisplayID, r.Owner.PID)
		got, stopped, err := watchRun(st, r, os.Stdout)
		if err != nil || stopped {
			return err
		}
		return cancelOutcome(got)
	default:
		if r.Workflow == migrate.Name {
			// Its undo moves the task's folder back, here: one migrate
			// at a time, as RunRunner takes it.
			lock, err := waitForMigrateLock()
			if err != nil {
				return err
			}
			defer lock.Close()
		}
		if _, err := e.CancelParked(ctx, r.ID); err != nil {
			return err
		}
	}
	return showAgain(st, r.ID)
}

// cancelOutcome is nil when a run asked to cancel was cancelled; else the
// error that says what became of it. One cut short while it was undone
// finishes that undo when cancelled or resumed.
func cancelOutcome(r run.Run) error {
	id := r.DisplayID
	switch r.State {
	case run.Cancelled:
		return nil
	case run.Parked:
		return &run.ParkedError{Run: r}
	case run.Running:
		return errs.New(errs.Conflict, "run %[1]s was cut short before it was cancelled: wisp workflow cancel %[1]s cancels it", id)
	case run.Undoing:
		return errs.New(errs.Conflict, "run %[1]s was cut short while it was undone: wisp workflow cancel %[1]s finishes the undo", id)
	}
	return errs.New(errs.Conflict, "run %s wasn't cancelled: it ended %s", id, r.State)
}

// showAgain reads the run and shows it.
func showAgain(st *sqlite.Store, id run.ID) error {
	r, err := run.Get(st.DB, id)
	if err != nil {
		return err
	}
	printRun(os.Stdout, r, time.Now(), liveOwner)
	return nil
}

// liveOwner reports whether a run's owner still runs. One ps can't check
// counts as running, as the engine counts it.
func liveOwner(o run.Owner) bool {
	live, err := process.Alive(o.PID, o.Started)
	return err != nil || live
}

// beingRun reports whether a live process runs r.
func beingRun(r run.Run) bool {
	return (r.State == run.Running || r.State == run.Undoing) && !interrupted(r, liveOwner)
}

// interrupted reports whether r is running or undoing with no live owner
// (Decision 12).
func interrupted(r run.Run, alive func(run.Owner) bool) bool {
	return run.Interrupted(r, func(o run.Owner) (bool, error) { return alive(o), nil })
}

// watchRun shows r. While another live process runs it, it reads it every
// 250 ms and shows it again when it changes, until it ends, parks or is
// cut short; Ctrl-C stops watching (stopped). It returns the run as last
// read.
func watchRun(st *sqlite.Store, r run.Run, out io.Writer) (got run.Run, stopped bool, err error) {
	// Ctrl-C is caught before the run is shown, so one pressed once it
	// shows only stops watching.
	interrupt := make(chan os.Signal, 1)
	signal.Notify(interrupt, os.Interrupt)
	defer signal.Stop(interrupt)
	text := runText(r, time.Now(), liveOwner)
	fmt.Fprint(out, text)
	if !beingRun(r) {
		return r, false, nil
	}
	tick := time.NewTicker(showEvery)
	defer tick.Stop()
	for {
		select {
		case <-interrupt:
			return r, true, nil
		case <-tick.C:
		}
		if r, err = run.Get(st.DB, r.ID); err != nil {
			return r, false, err
		}
		if next := runText(r, time.Now(), liveOwner); next != text {
			redraw(out, text, next)
			text = next
		}
		if !beingRun(r) {
			return r, false, nil
		}
	}
}

// redraw replaces old, the last text shown, with next: in place on a
// terminal, else after a blank line.
func redraw(out io.Writer, old, next string) {
	if f, ok := out.(*os.File); ok {
		if fi, err := f.Stat(); err == nil && fi.Mode()&os.ModeCharDevice != 0 {
			fmt.Fprintf(out, "\x1b[%dA\x1b[J%s", strings.Count(old, "\n"), next) // up, clear to the end
			return
		}
	}
	fmt.Fprint(out, "\n"+next)
}

// printRuns is list's table: a row per run, or "No unfinished runs.".
// alive reports whether a running or undoing run's owner still runs: one
// that doesn't is interrupted.
func printRuns(out io.Writer, runs []run.Run, now time.Time, alive func(run.Owner) bool) {
	if len(runs) == 0 {
		fmt.Fprintln(out, "No unfinished runs.")
		return
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "RUN\tWORKFLOW\tTASK\tSTATE\tAT\tSTARTED\tBY")
	for _, r := range runs {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			r.DisplayID, r.Workflow, r.Task, stateText(r, alive), atText(r), ago(r.StartedAt, now), byText(r.Caller))
	}
	w.Flush()
}

// printRun is show's text: the run's header, a blank line, then a line
// per activity: `<seq>. <name>  <state>`, its tries past the first, and
// its error.
func printRun(out io.Writer, r run.Run, now time.Time, alive func(run.Owner) bool) {
	fmt.Fprint(out, runText(r, now, alive))
}

func runText(r run.Run, now time.Time, alive func(run.Owner) bool) string {
	var b strings.Builder
	w := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	row := func(name, value string) { fmt.Fprintf(w, "%s\t%s\n", name, value) }
	row("run", r.DisplayID)
	row("workflow", fmt.Sprintf("%s v%d", r.Workflow, r.Version))
	row("task", r.Task)
	state := stateText(r, alive)
	if state == string(run.Running) || state == string(run.Undoing) {
		state += fmt.Sprintf(" (pid %d)", r.Owner.PID)
	}
	row("state", state)
	if r.Reason != "" {
		row("reason", r.Reason)
	}
	if r.Error != "" {
		row("error", r.Error)
	}
	if at := r.At(); at != "" {
		row("at", at)
	}
	row("started", when(r.StartedAt, now))
	if !r.EndedAt.IsZero() {
		row("ended", when(r.EndedAt, now))
	}
	row("by", byText(r.Caller))
	w.Flush()

	b.WriteString("\n")
	w = tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	for _, a := range r.Activities {
		var more []string
		if a.Attempts > 1 {
			more = append(more, fmt.Sprintf("%d tries", a.Attempts))
		}
		if a.Error != "" {
			more = append(more, a.Error)
		}
		// The state is a column only on lines with more after it, so no
		// line ends in spaces.
		line := fmt.Sprintf("%d. %s\t%s", a.Seq, a.Name, a.State)
		if len(more) > 0 {
			line += "\t" + strings.Join(more, "  ")
		}
		fmt.Fprintln(w, line)
	}
	w.Flush()
	return b.String()
}

// stateText is a run's state as list and show say it: a running or
// undoing run whose owner has stopped is interrupted.
func stateText(r run.Run, alive func(run.Owner) bool) string {
	if interrupted(r, alive) {
		return "interrupted"
	}
	return string(r.State)
}

// atText is the activity a run is at, "-" for an ended run.
func atText(r run.Run) string {
	if at := r.At(); at != "" {
		return at
	}
	return "-"
}

// byText is who started a run: you, or an agent and its task.
func byText(a actor.Actor) string {
	switch {
	case a.Kind == actor.User:
		return "you"
	case a.Task != "":
		return fmt.Sprintf("agent (%s)", a.Task)
	}
	return a.Kind
}

// when is a time as show gives it: its date and time, and how long ago.
func when(t, now time.Time) string {
	return fmt.Sprintf("%s (%s)", t.Local().Format("Jan 2 15:04"), ago(t, now))
}

// ago is how long before now t was: just now, 5m ago, 3h ago, 2d ago.
func ago(t, now time.Time) string {
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
	return fmt.Sprintf("%dd ago", int(d.Hours()/24))
}
