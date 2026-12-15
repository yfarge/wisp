// command/resume.go
package command

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync/atomic"

	"wisp/lib/client"
	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/wire"
)

const resumeUsage = "usage: wisp resume <task> [--no-attach]\n       wisp resume --all [--no-attach]"

// RunResume is `wisp resume <task> [--no-attach]` and `wisp resume --all
// [--no-attach]`. wispd checks, plans and runs each task's resume (POST
// /v1/tasks/resume); this follows the run, Ctrl-C included, and attaches
// to the session it resumed, unless --no-attach or an agent ran it. Its
// first activity is its point of no return, so a Ctrl-C finishes it.
//
// --all restores the sessions running when tmux died (GET /v1/restore),
// most recently active first, each in a run of its own, as wisp migrate
// moves its tasks. A Ctrl-C, hang-up or shutdown finishes the task in
// hand and stops there: the tasks left wait for the next wisp resume
// --all.
func RunResume(args []string) error {
	args, noAttach := takeFlag(args, "--no-attach")
	args, all := takeFlag(args, "--all")
	if caller().Kind == actor.Agent {
		noAttach = true // an agent's resume never takes over your screen
	}
	if (all && len(args) != 0) || (!all && len(args) != 1) {
		return errs.UsageText(resumeUsage)
	}
	ctx := context.Background()
	c, err := daemon(ctx)
	if err != nil {
		return err
	}
	sigs := make(chan os.Signal, 4)
	stop := notifySignals(sigs)
	defer stop()
	if all {
		return resumeAll(ctx, c, sigs, noAttach)
	}
	got, stopped, err := resumeTask(ctx, c, wire.ResumeTask{RunCommand: runCommand(), TaskRef: wire.TaskRef{Ref: args[0]}}, sigs)
	switch {
	case err != nil || stopped:
		return err
	case got.Error != "":
		return errs.New(errs.Code(got.Code), "%s", got.Error)
	case noAttach || got.Session == "":
		return nil
	}
	if err := attachTo(got.Session); err != nil {
		return errs.New(errs.Internal, "failed to attach to tmux session: %w", err)
	}
	return nil
}

// resumeTask resumes one task in a resume run in wispd, and watches it to
// its end (watchCommand), with sigs as its signals, giving the run's
// result. A run cut short that held the task is finished first: wispd
// answers it to follow (Again), and once it has ended the task is asked
// for again (goOnAfter). A task to restore with nothing to run (NoRun)
// gives nothing. stopped is set when a signal stopped it watching.
func resumeTask(ctx context.Context, c *client.Client, in wire.ResumeTask, sigs <-chan os.Signal) (got wire.Resumed, stopped bool, err error) {
	met := map[string]bool{}
	for {
		var started wire.Started
		err := c.Do(ctx, client.StartBudget, http.MethodPost, wire.PathResumeTask, in, &started)
		sayLines(err, started.Lines)
		if err != nil {
			return got, false, client.FromWire(err)
		}
		if started.NoRun {
			return got, false, nil
		}
		stopped, werr := watchCommand(ctx, c, started, sigs, os.Stdout, os.Stderr)
		if stopped {
			return got, true, werr
		}
		if started.Again {
			if met[started.ID] {
				return got, false, errs.New(errs.Internal, "run %s still holds %s", started.DisplayID, in.Ref)
			}
			met[started.ID] = true
			if err := goOnAfter(ctx, c, started, werr); err != nil {
				return got, false, err
			}
			continue
		}
		if werr != nil {
			return got, false, werr
		}
		x, err := c.Run(ctx, client.ReadBudget, started.ID)
		if err != nil {
			return got, false, client.FromWire(err)
		}
		if len(x.Result) > 0 {
			if err := json.Unmarshal(x.Result, &got); err != nil {
				return got, false, errs.New(errs.Internal, "the result of run %s: %w", started.DisplayID, err)
			}
		}
		if got.Session == "" {
			got.Session = started.Attach
		}
		return got, false, nil
	}
}

// goOnAfter is whether a resume goes on once the holder it followed,
// started, has ended, as werr: completed, or once its undo (Undoing) has
// ended it, cancelled or failed, saying so. A holder that parks again,
// or ends any other way, is the resume's error, with its own reason.
func goOnAfter(ctx context.Context, c *client.Client, started wire.Started, werr error) error {
	x, err := c.Run(ctx, client.ReadBudget, started.ID)
	switch {
	case err != nil:
		return client.FromWire(err)
	case x.State == wire.RunCompleted:
		return nil
	case started.Undoing && (x.State == wire.RunCancelled || x.State == wire.RunFailed):
		fmt.Fprintf(os.Stderr, "wisp: the %s of %s is undone; going on\n", x.Workflow, x.Task)
		return nil
	case werr != nil:
		return werr
	}
	return errs.New(errs.Internal, "the %s of %s (run %s) didn't finish: it is %s; wisp workflow show %s", x.Workflow, x.Task, x.DisplayID, x.State, x.DisplayID)
}

// resumeAll is `wisp resume --all`: wispd's plan, then each task in it
// restored in a run of its own (resumeTask), then a summary of them all,
// and the most recently active session it restored attached to, unless
// noAttach (summary.add). Any signal ends it as stopped, during the last
// task too: a Ctrl-C finishes the task in hand, a second one or a hang-up
// stops watching it; then it says what it restored, that it stopped, and
// attaches to nothing.
func resumeAll(ctx context.Context, c *client.Client, sigs <-chan os.Signal, noAttach bool) error {
	// One relay for the whole restore: a signal goes to the run in hand
	// (watchCommand), and ends the restore once that run is done with.
	toRun := make(chan os.Signal, 4)
	var signalled atomic.Bool
	go func() {
		for sig := range sigs {
			signalled.Store(true)
			select {
			case toRun <- sig:
			default:
			}
		}
	}()

	var plan wire.RestorePlan
	err := c.Do(ctx, client.ReadBudget, http.MethodGet, wire.PathRestore, nil, &plan)
	sayLines(err, plan.Lines)
	if err != nil {
		return client.FromWire(err)
	}
	sum := summary{skipped: plan.Skipped}
	if len(plan.Tasks) == 0 {
		fmt.Println("wisp: no sessions to restore")
		if len(sum.skipped) > 0 {
			fmt.Println(sum)
		}
		return nil
	}
	first := ""
	for _, t := range plan.Tasks {
		if signalled.Load() {
			return resumeStopped(sum)
		}
		got, stopped, err := resumeTask(ctx, c, wire.ResumeTask{RunCommand: runCommand(), TaskRef: wire.TaskRef{Ref: t.Task}, Restore: true}, toRun)
		if stopped {
			// It stopped watching the task in hand, whose run goes on in
			// wispd: not a task skipped. Say where, unless it's said.
			if e, ok := errors.AsType[*errs.Error](err); ok && !e.Quiet {
				fmt.Fprintln(os.Stderr, "wisp:", err)
			}
			return resumeStopped(sum)
		}
		sum.add(t.Task, got, err)
		if first == "" && err == nil && got.Built && got.Running {
			first = got.Session
		}
		if signalled.Load() {
			return resumeStopped(sum)
		}
	}
	fmt.Println("wisp:", sum)
	if noAttach || first == "" {
		return nil
	}
	if err := attachTo(first); err != nil {
		return errs.New(errs.Internal, "failed to attach to tmux session: %w", err)
	}
	return nil
}

// add counts what restoring task did: got, or err. A task that fails is
// skipped, with why, unless the error was said already (quiet); one
// whose session was built but went wrong along the way is a problem.
func (s *summary) add(task string, got wire.Resumed, err error) {
	switch {
	case err != nil:
		if e, ok := errors.AsType[*errs.Error](err); !ok || !e.Quiet {
			s.skipped = append(s.skipped, errs.Line(task, err))
		}
		return
	case got.Error != "" && !got.Running:
		s.skipped = append(s.skipped, task+": "+got.Error)
	case got.Error != "":
		s.sessions++
		s.problems = append(s.problems, task+": "+got.Error)
	case got.Built:
		s.sessions++
	}
	s.resumed += got.Resumed
	s.fresh = append(s.fresh, got.Fresh...)
	s.problems = append(s.problems, got.Problems...)
}

// resumeStopped says what wisp resume --all restored (sum), and that it
// stopped, on a Ctrl-C, hang-up or shutdown; it is its error, a quiet
// exit 1: the tasks left wait for the next run.
func resumeStopped(sum summary) error {
	fmt.Println("wisp:", sum)
	fmt.Fprintln(os.Stderr, "wisp: stopped; run wisp resume --all again to restore the rest")
	return errs.Quiet(errs.Internal)
}

// summary counts what a restore did.
type summary struct {
	sessions, resumed int
	fresh             []string
	skipped           []string // not built
	problems          []string // built, but something failed along the way
}

func (s summary) String() string {
	out := fmt.Sprintf("%d %s, %d %s resumed", s.sessions, plural(s.sessions, "session", "sessions"), s.resumed, plural(s.resumed, "agent", "agents"))
	if n := len(s.fresh); n > 0 {
		out += fmt.Sprintf(", %d started fresh (%s)", n, strings.Join(s.fresh, "; "))
	}
	if len(s.skipped) > 0 {
		out += "\nskipped: " + strings.Join(s.skipped, "; ")
	}
	if len(s.problems) > 0 {
		out += "\nproblems: " + strings.Join(s.problems, "; ")
	}
	return out
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
