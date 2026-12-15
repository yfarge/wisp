package command

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"wisp/lib/client"
	"wisp/lib/common/errs"
	"wisp/lib/gateway/launchd"
	"wisp/lib/gateway/process"
	"wisp/lib/wire"
)

const doctorUsage = "usage: wisp doctor"

// RunDoctor handles `wisp doctor`: what wispd knows. doctorMain has already
// said what it found, so a failure is quiet.
func RunDoctor(args []string) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if doctorMain(ctx, args, os.Stdout, os.Stderr, time.Now, process.Self()) != 0 {
		return errs.Quiet(errs.Internal)
	}
	return nil
}

// doctorMain reports wispd's build and uptime against this wisp, launchd's
// state, the spool's counts, the parked and interrupted runs, the failing
// event consumers, and a config.toml that no longer decodes. It uses
// Check, which never kicks launchd, so a wispd that is down is reported
// and not started. self is the wisp the plist runs. It returns 1 when
// wispd doesn't answer, a consumer is failing or the config doesn't
// decode (Decision 39).
func doctorMain(ctx context.Context, args []string, stdout, stderr io.Writer, now func() time.Time, self string) int {
	if len(args) != 0 {
		fmt.Fprintln(stderr, doctorUsage)
		return 1
	}
	s, err := loadDaemonSetup()
	if err != nil {
		fmt.Fprintf(stderr, "wisp: %v\n", err)
		return 1
	}
	c := client.New(s.paths.Socket, client.WithKind("cli"))
	v, checkErr := c.Check(ctx, client.ProbeBudget)
	var skew *client.SkewError
	errors.As(checkErr, &skew)
	answered := checkErr == nil || skew != nil

	if answered {
		up := "?"
		if !v.Started.IsZero() {
			up = now().Sub(v.Started).Round(time.Second).String()
		}
		fmt.Fprintf(stdout, "wispd %s, pid %d, up %s\n", v.Build, v.PID, up)
		if v.Build != c.Build() {
			fmt.Fprintf(stdout, "wisp is %s\n", c.Build())
		}
	} else {
		fmt.Fprintf(stdout, "wispd isn't answering: %v\n", checkErr)
	}

	st, stErr := launchd.Status(s.uid, launchd.Label)
	fmt.Fprintf(stdout, "launchd: %s\n", launchdSummary(st, stErr))
	// Not all good: launchd has no running or loaded agent to restart wispd.
	problems := stErr != nil || !st.Loaded

	if n, ok, err := spoolCounts(s.paths.Spool); err != nil {
		problems = true
		fmt.Fprintf(stdout, "spool:   %v\n", err)
	} else if ok {
		problems = problems || n.Bad > 0
		fmt.Fprintf(stdout, "spool:   %d waiting, %d being written, %d bad (%s)\n", n.New, n.Tmp, n.Bad, s.paths.Spool)
	} else {
		fmt.Fprintf(stdout, "spool:   none yet (%s)\n", s.paths.Spool)
	}

	if !answered {
		// As daemon status: its log tail length.
		fmt.Fprintf(stdout, "\nlast %d lines of %s:\n", statusLogTail, s.paths.Log)
		printLogTail(stdout, s.paths.Log, statusLogTail)
		return 1
	}

	// The skew and its fix come before the read: a wispd that can't serve
	// this wisp refuses it.
	if skew != nil {
		problems = true
		fmt.Fprintf(stdout, "warning: %s; %s\n", skew.Summary(), client.SkewAdvice(st.Program, self))
	}
	var d wire.Doctor
	if err := c.Do(ctx, client.ReadBudget, "GET", wire.PathDoctor, nil, &d); err != nil {
		fmt.Fprintf(stdout, "runs:    can't read them from wispd: %v\n", err)
		return 1
	}
	for _, r := range d.Parked {
		problems = true
		fmt.Fprintf(stdout, "parked: %s %s %s: %s; wisp workflow show %s\n", r.DisplayID, r.Workflow, r.Task, r.Reason, r.DisplayID)
	}
	for _, r := range d.Interrupted {
		problems = true
		fmt.Fprintf(stdout, "interrupted: %s %s %s: %s; wisp workflow show %s\n", r.DisplayID, r.Workflow, r.Task, interruptedWhy(r), r.DisplayID)
	}
	for _, c := range d.Consumers {
		problems = true
		fmt.Fprintf(stdout, "consumer %s failing since %s: %s\n", c.Name, c.FailingSince.Local().Format("Jan 2 15:04:05"), c.Error)
	}
	if d.Config != nil {
		problems = true
		fmt.Fprintf(stdout, "config.toml: %s (wispd's chores keep the previous one; commands fail until it's fixed)\n", d.Config.Error)
	}
	if !problems {
		fmt.Fprintln(stdout, "all good")
	}
	if len(d.Consumers) > 0 || d.Config != nil {
		return 1
	}
	return 0
}

// interruptedWhy is why an interrupted run stopped: its reason, or that the
// process running it is gone.
func interruptedWhy(r wire.Run) string {
	if r.Reason != "" {
		return r.Reason
	}
	return "the process running it is gone"
}

// launchdSummary is what wisp daemon status and wisp doctor say of launchd's
// state after "launchd: ".
func launchdSummary(st launchd.State, err error) string {
	switch {
	case err != nil:
		return err.Error()
	case !st.Loaded:
		return "not loaded"
	case st.Running:
		return fmt.Sprintf("running, pid %d; last exit %s", st.PID, st.LastExit)
	}
	return fmt.Sprintf("loaded, not running; last exit %s", st.LastExit)
}
