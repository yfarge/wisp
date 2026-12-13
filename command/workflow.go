package command

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"wisp/config"
	"wisp/lib/client"
	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/domain-orchestration/migrate"
	policycheck "wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-platform-workflow/activity"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/wire"
)

const workflowUsage = "usage: wisp workflow list [--all] | show <id> | resume <id> | cancel <id> [--abandon]"

// showEvery is how often show draws a run again when it changed.
const showEvery = 250 * time.Millisecond

// RunWorkflow is `wisp workflow list [--all] | show <id> | resume <id> | cancel <id> [--abandon]`.
// <id> is a run's display id or qid. Each reads the run through wispd. A
// run of a workflow wispd runs (inWispd) is resumed, cancelled and
// abandoned there; a run of any other, here, until its command moves to
// wispd. Each checks the policy as the caller, with the run's caller as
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

	ctx := context.Background()
	c, err := daemon(ctx)
	if err != nil {
		return err
	}
	switch sub {
	case "list":
		got, err := c.Runs(ctx, readBudget, all)
		if err != nil {
			return fromWire(err)
		}
		printRuns(os.Stdout, got.Runs, time.Now())
		return nil
	case "show":
		sigs := make(chan os.Signal, 1)
		signal.Notify(sigs, os.Interrupt)
		defer signal.Stop(sigs)
		_, _, err := watchStates(ctx, c, rest[0], sigs, os.Stdout)
		return err
	}
	r, err := c.Run(ctx, readBudget, rest[0])
	if err != nil {
		return fromWire(err)
	}
	if inWispd[r.Workflow] {
		return actInWispd(ctx, c, sub, r, abandon)
	}

	// The CLI runs the rest until their commands move to wispd.
	st, err := openStore()
	if err != nil {
		return err
	}
	defer st.Close()
	x, err := run.Find(st.DB, r.ID)
	if err != nil {
		return err
	}
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	ctx = actor.With(ctx, currentActor(st))
	if sub == "resume" {
		return resumeRun(ctx, c, st, cfg, x)
	}
	return cancelRun(ctx, c, st, cfg, x, r, abandon)
}

// actInWispd resumes, cancels or abandons r, a run wispd runs, through
// wispd, which checks the policy as the caller. resume watches the run
// (runThroughWispd) and shows it. cancel of a run wispd executes asks it
// to cancel, and shows it until it ends; of a parked or interrupted one,
// watches wispd undo it, as resume watches, and shows it. abandon shows
// the run as it ends.
func actInWispd(ctx context.Context, c *client.Client, sub string, r wire.Run, abandon bool) error {
	switch {
	case abandon:
		var got wire.Run
		if err := c.Do(ctx, client.CommandBudget, http.MethodPost, wire.RunAction(r.ID, wire.RunAbandon), runCommand(), &got); err != nil {
			return fromWire(err)
		}
		printRun(os.Stdout, got, time.Now())
		return nil
	case sub == "resume":
		if err := runThroughWispd(ctx, c, wire.RunAction(r.ID, wire.RunResume), runCommand()); err != nil {
			return err
		}
		return showAgain(ctx, c, r.ID)
	}
	sigs := make(chan os.Signal, 4)
	stop := notifySignals(sigs)
	defer stop()
	var was wire.Run
	if err := c.Do(ctx, client.CommandBudget, http.MethodPost, wire.RunAction(r.ID, wire.RunCancel), runCommand(), &was); err != nil {
		return fromWire(err)
	}
	if ownerRuns(was) {
		return followCancel(ctx, c, was, sigs)
	}
	// wispd undoes it. A watch that comes once the undo has ended gets
	// the cancelled run's end, its cancel: the run then shows cancelled,
	// as asked.
	err := watchCommand(ctx, c, wire.Started{ID: r.ID, DisplayID: r.DisplayID}, sigs, os.Stdout, os.Stderr)
	got, rerr := c.Run(ctx, readBudget, r.ID)
	switch {
	case rerr == nil && got.State == string(run.Cancelled):
	case err != nil:
		return err
	case rerr != nil:
		return fromWire(rerr)
	}
	printRun(os.Stdout, got, time.Now())
	return nil
}

// followCancel says that r, which a live process runs, was asked to
// cancel, and shows it until it ends (watchStates): nil once it is
// cancelled, else what became of it (cancelOutcome). A signal stops
// watching.
func followCancel(ctx context.Context, c *client.Client, r wire.Run, sigs <-chan os.Signal) error {
	fmt.Fprintf(os.Stderr, "wisp: asked run %s to cancel; pid %d undoes it after its current activity\n", r.DisplayID, r.OwnerPID)
	last, stopped, err := watchStates(ctx, c, r.ID, sigs, os.Stdout)
	if err != nil || stopped {
		return err
	}
	return cancelOutcome(last)
}

// resumeRun finishes r, a parked or interrupted run of a workflow the CLI
// runs, in a foreground `wisp _run`, then shows it. An ended run, or one
// a live process runs, is a conflict.
func resumeRun(ctx context.Context, c *client.Client, st *sqlite.Store, cfg *config.Config, r run.Run) error {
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
	return showAgain(ctx, c, string(r.ID))
}

// cancelRun cancels r, a run of a workflow the CLI runs, checked as the
// caller (workflow/cancel); w is r as wispd reads it. A run a live
// process runs is asked to cancel (RequestCancel), and shown until it
// ends; a parked or interrupted one is undone here (CancelParked), a
// migrate run once the migrate lock is free (waitForMigrateLock). With
// abandon, which the engine checks as workflow/abandon, the user's alone,
// a run parked in its undo, or a parked or interrupted run past its
// pivot, ends failed, undoing nothing (Abandon). Each then shows it.
func cancelRun(ctx context.Context, c *client.Client, st *sqlite.Store, cfg *config.Config, r run.Run, w wire.Run, abandon bool) error {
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
	case ownerRuns(w):
		if err := e.RequestCancel(ctx, r.ID); err != nil {
			return err
		}
		sigs := make(chan os.Signal, 1)
		signal.Notify(sigs, os.Interrupt)
		defer signal.Stop(sigs)
		return followCancel(ctx, c, w, sigs)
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
	return showAgain(ctx, c, string(r.ID))
}

// cancelOutcome is nil when a run asked to cancel was cancelled; else the
// error that says what became of it. One cut short while it was undone
// (an activity of it is undone) finishes that undo when cancelled or
// resumed.
func cancelOutcome(r wire.Run) error {
	id := r.DisplayID
	switch r.State {
	case string(run.Cancelled):
		return nil
	case string(run.Parked):
		return errs.New(errs.Parked, "%s: %s parked at %s: %s; wisp workflow show %s", r.Task, r.Workflow, r.At, r.Reason, id)
	case "interrupted":
		if slices.ContainsFunc(r.Activities, func(a wire.Activity) bool { return a.State == string(activity.Undone) }) {
			return errs.New(errs.Conflict, "run %[1]s was cut short while it was undone: wisp workflow cancel %[1]s finishes the undo", id)
		}
		return errs.New(errs.Conflict, "run %[1]s was cut short before it was cancelled: wisp workflow cancel %[1]s cancels it", id)
	}
	return errs.New(errs.Conflict, "run %s wasn't cancelled: it ended %s", id, r.State)
}

// showAgain reads the run id names through wispd and shows it.
func showAgain(ctx context.Context, c *client.Client, id string) error {
	r, err := c.Run(ctx, readBudget, id)
	if err != nil {
		return fromWire(err)
	}
	printRun(os.Stdout, r, time.Now())
	return nil
}

// ownerRuns reports whether a live process runs r, as its state says: an
// interrupted run's owner has gone.
func ownerRuns(r wire.Run) bool {
	return r.State == string(run.Running) || r.State == string(run.Undoing)
}

// watchStates shows the run ref names, its display id or qid, as its
// watch gives its state (follow, which reads it again across a wispd
// restart): at once, then again every 250 ms when it changed, until it
// isn't running or undoing (it ended, parked, or its owner has gone) or
// its watch ends. A signal on sigs stops watching (stopped). It returns
// the run as last shown.
func watchStates(ctx context.Context, c *client.Client, ref string, sigs <-chan os.Signal, out io.Writer) (last wire.Run, stopped bool, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var mu sync.Mutex
	var latest *wire.Run
	changed := make(chan struct{}, 1)
	done := make(chan error, 1)
	go func() {
		_, err := follow(ctx, c, ref, func(u wire.RunUpdate) {
			if u.State == nil {
				return
			}
			mu.Lock()
			s := *u.State
			latest = &s
			mu.Unlock()
			select {
			case changed <- struct{}{}:
			default:
			}
		}, os.Stderr)
		done <- err
	}()
	text := ""
	// draw shows the latest state when it changed, and reports whether
	// there is one, and whether it is one watching stops at.
	draw := func() (shown, ends bool) {
		mu.Lock()
		r := latest
		mu.Unlock()
		if r == nil {
			return false, false
		}
		last = *r
		next := runText(*r, time.Now())
		switch {
		case text == "":
			fmt.Fprint(out, next)
		case next != text:
			redraw(out, text, next)
		}
		text = next
		return true, !ownerRuns(*r)
	}
	tick := time.NewTicker(showEvery)
	defer tick.Stop()
	for {
		select {
		case <-sigs:
			return last, true, nil
		case err := <-done:
			draw()
			return last, false, err
		case <-changed:
			if text != "" {
				continue // drawn again at the next tick
			}
		case <-tick.C:
		}
		if shown, ends := draw(); shown && ends {
			return last, false, nil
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
func printRuns(out io.Writer, runs []wire.Run, now time.Time) {
	if len(runs) == 0 {
		fmt.Fprintln(out, "No unfinished runs.")
		return
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "RUN\tWORKFLOW\tTASK\tSTATE\tAT\tSTARTED\tBY")
	for _, r := range runs {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			r.DisplayID, r.Workflow, r.Task, r.State, atText(r), ago(r.StartedAt, now), byText(r.Caller))
	}
	w.Flush()
}

// printRun is show's text: the run's header, a blank line, then a line
// per activity: `<seq>. <name>  <state>`, its tries past the first, and
// its error.
func printRun(out io.Writer, r wire.Run, now time.Time) {
	fmt.Fprint(out, runText(r, now))
}

func runText(r wire.Run, now time.Time) string {
	var b strings.Builder
	w := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	row := func(name, value string) { fmt.Fprintf(w, "%s\t%s\n", name, value) }
	row("run", r.DisplayID)
	row("workflow", fmt.Sprintf("%s v%d", r.Workflow, r.Version))
	row("task", r.Task)
	state := r.State
	if ownerRuns(r) {
		state += fmt.Sprintf(" (pid %d)", r.OwnerPID)
	}
	row("state", state)
	if r.Reason != "" {
		row("reason", r.Reason)
	}
	if r.Error != "" {
		row("error", r.Error)
	}
	if r.At != "" {
		row("at", r.At)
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

// atText is the activity a run is at, "-" for an ended run.
func atText(r wire.Run) string {
	if r.At != "" {
		return r.At
	}
	return "-"
}

// byText is who started a run: you, or an agent and its task.
func byText(c wire.Caller) string {
	switch {
	case c.Kind == actor.User:
		return "you"
	case c.Task != "":
		return fmt.Sprintf("agent (%s)", c.Task)
	}
	return c.Kind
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
