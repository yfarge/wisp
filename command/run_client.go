package command

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"wisp/lib/client"
	"wisp/lib/common/errs"
	"wisp/lib/gateway/launchd"
	"wisp/lib/wire"
	"wisp/log"
)

// hidden are a test build's commands (workflow_test_wisptest.go): its
// _test-run. wisp itself has none.
var hidden = map[string]func(args []string) error{}

// Hidden is the command name runs when main.go's switch doesn't know it.
func Hidden(name string) (func(args []string) error, bool) {
	f, ok := hidden[name]
	return f, ok
}

// reconnectEvery is how long a watch waits before it reaches wispd again
// once its stream stopped short.
const reconnectEvery = 200 * time.Millisecond

// reconnect is how a watch reaches wispd again: daemon. Tests replace it.
var reconnect = daemon

// notifySignals relays Ctrl-C, SIGHUP and SIGTERM to ch until stop is
// called. A command started deaf to hangups (nohup) stays deaf to them.
// Tests replace it.
var notifySignals = func(ch chan<- os.Signal) (stop func()) {
	sigs := []os.Signal{os.Interrupt, syscall.SIGTERM}
	if !signal.Ignored(syscall.SIGHUP) {
		sigs = append(sigs, syscall.SIGHUP)
	}
	signal.Notify(ch, sigs...)
	return func() { signal.Stop(ch) }
}

// runCommand is what a command sends wispd with a run: its whole
// environment, and its -v.
func runCommand() wire.RunCommand {
	return wire.RunCommand{Env: os.Environ(), Verbose: log.Verbose()}
}

// runThroughWispd posts in to path, a command that starts or resumes a
// run and answers wire.Started, says the lines wispd answered first, each
// on its stream, then watches the run (watchCommand), printing its lines
// to stdout and stderr as it wrote them, and returns what wispd answered,
// and the run's end as an error; a start wispd refuses says the lines its
// error carries first. With nothing to run (NoRun) the lines
// are all; so too for a run in the caller's own session (InOwnSession),
// which goes on in wispd unwatched: its window closes as it runs. A
// signal that comes while the post is sent is handled once the run is
// watched.
func runThroughWispd(ctx context.Context, c *client.Client, path string, in any) (wire.Started, error) {
	sigs := make(chan os.Signal, 4)
	stop := notifySignals(sigs)
	defer stop()
	started, _, err := runThroughWispdTo(ctx, c, path, in, sigs, os.Stdout, os.Stderr)
	return started, err
}

// runThroughWispdTo is runThroughWispd with sigs as its signals, writing
// each line to stdout or stderr; stopped is set when a signal stopped it
// watching, and the run goes on. wisp prune watches each answer's run
// into a buffer.
func runThroughWispdTo(ctx context.Context, c *client.Client, path string, in any, sigs <-chan os.Signal, stdout, stderr io.Writer) (started wire.Started, stopped bool, err error) {
	if err := c.Do(ctx, client.StartBudget, http.MethodPost, path, in, &started); err != nil {
		// What wispd says before its error, as the config's warnings.
		if we, ok := errors.AsType[*wire.Error](err); ok {
			for _, l := range we.Lines {
				printLine(wire.RunUpdate{Line: l.Text, Stream: l.Stream}, stdout, stderr)
			}
		}
		return started, false, client.FromWire(err)
	}
	for _, l := range started.Lines {
		printLine(wire.RunUpdate{Line: l.Text, Stream: l.Stream}, stdout, stderr)
	}
	if started.NoRun || started.InOwnSession {
		return started, false, nil
	}
	stopped, err = watchCommand(ctx, c, started, sigs, stdout, stderr)
	return started, stopped, err
}

// watchCommand follows the run s until its end, writing each line to
// stdout or stderr as the run did, and returns its end as an error
// (Decision 29):
//   - the first Ctrl-C asks wispd to cancel the run, whose engine says on
//     the run's stream what it does: cancelling, or past the point of no
//     return, finishing;
//   - the second stops watching, and the run goes on in wispd;
//   - SIGHUP and SIGTERM stop watching, saying nothing.
//
// A run it follows, which it didn't start (Started.Following), is never
// cancelled: any signal stops watching, saying nothing. stopped is set
// when a signal stopped it watching: the run goes on.
func watchCommand(ctx context.Context, c *client.Client, s wire.Started, sigs <-chan os.Signal, stdout, stderr io.Writer) (stopped bool, err error) {
	var asking sync.WaitGroup
	defer asking.Wait() // after the cancel below: what askToCancel says is said
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type result struct {
		end *wire.End
		err error
	}
	done := make(chan result, 1)
	go func() {
		end, err := follow(ctx, c, s.ID, s.DisplayID, func(u wire.RunUpdate) { printLine(u, stdout, stderr) }, stderr)
		done <- result{end, err}
	}()
	interrupts := 0
	for {
		select {
		case r := <-done:
			if r.err != nil {
				return false, r.err
			}
			if r.end.Error != nil {
				return false, client.FromWire(r.end.Error)
			}
			return false, nil
		case sig := <-sigs:
			if sig != os.Interrupt || s.Following {
				cancel()
				<-done
				return true, errs.Quiet(errs.Internal)
			}
			if interrupts++; interrupts == 1 {
				asking.Go(func() { askToCancel(ctx, c, s, stderr) })
				continue
			}
			cancel()
			<-done
			return true, errs.New(errs.Internal, "stopped watching; the run goes on: wisp workflow show %s", s.DisplayID)
		}
	}
}

// askToCancel posts the run's cancel. A conflict (it is past its point of
// no return, or undoing already) says nothing when an engine runs the
// run: it says it on the run's stream. A run past its pivot that no
// process runs now, as one wispd released (interrupted), has no engine to
// say it, so this says it finishes, even once a second Ctrl-C has ended
// ctx: watchCommand waits for it. A wispd that doesn't answer, as while it restarts, is asked
// again every 200 ms until it does or ctx ends, so the Ctrl-C isn't lost:
// the next wispd, resuming the run, cancels it. Any other failure is said
// on stderr.
func askToCancel(ctx context.Context, c *client.Client, s wire.Started, stderr io.Writer) {
	for {
		err := client.FromWire(c.Do(ctx, client.CommandBudget, http.MethodPost, wire.RunAction(s.ID, wire.RunCancel), runCommand(), nil))
		switch {
		case errs.CodeOf(err) == errs.Conflict:
			// A second Ctrl-C ends ctx; the read is answered all the same.
			if got, rerr := c.Run(context.WithoutCancel(ctx), client.ReadBudget, s.ID); rerr == nil && got.State == wire.RunInterrupted && !got.Undoing {
				fmt.Fprintln(stderr, "wisp: past the point of no return; finishing")
			}
			return
		case err == nil || ctx.Err() != nil:
			return
		case errors.Is(err, client.ErrUnavailable):
			select {
			case <-ctx.Done():
				return
			case <-time.After(reconnectEvery):
			}
			continue
		}
		fmt.Fprintf(stderr, "wisp: couldn't cancel run %s: %v\n", s.DisplayID, err)
		return
	}
}

// printLine writes a run's line to stdout or stderr, the stream the run
// wrote it to, ended as the run ended it: at a \r when it is redrawn,
// else at a \n. A state or an end prints nothing.
func printLine(u wire.RunUpdate, stdout, stderr io.Writer) {
	if u.State != nil || u.End != nil {
		return
	}
	out := stderr
	if u.Stream == wire.StreamOut {
		out = stdout
	}
	end := "\n"
	if u.Redraw {
		end = "\r"
	}
	fmt.Fprint(out, u.Line+end)
}

// follow watches the run id (client.Watch), calling each with every
// update, until its end, which it returns. A stream cut short, as when
// wispd restarts, is read again from wispd once it answers (reconnect),
// trying again every 200 ms until ctx ends; wispd not answering is said
// once on stderr. A wispd that can't be this build (an upgrade put
// another in its place) or can't be started (not installed, no launchd)
// ends it, saying the run goes on and how to watch it (wisp workflow show
// display), so it never asks wispd to restart again and again. A refusal
// (no such run) is its error.
func follow(ctx context.Context, c *client.Client, id, display string, each func(wire.RunUpdate), stderr io.Writer) (*wire.End, error) {
	goesOn := func(err error) error {
		return errs.New(errs.Internal, "%w; the run goes on: wisp workflow show %s", err, display)
	}
	said := false
	for {
		end, err := c.Watch(ctx, id, each)
		switch {
		case err == nil:
			return end, nil
		case ctx.Err() != nil:
			return nil, ctx.Err()
		case unreachable(err):
			return nil, goesOn(err)
		case !errors.Is(err, client.ErrUnavailable):
			return nil, client.FromWire(err)
		}
		for {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(reconnectEvery):
			}
			next, err := reconnect(ctx)
			if err == nil {
				c = next
				break
			}
			switch {
			case ctx.Err() != nil:
				return nil, ctx.Err()
			case unreachable(err):
				return nil, goesOn(err)
			}
			if !said {
				fmt.Fprintf(stderr, "wisp: %v\nwisp: trying again until wispd answers\n", err)
				said = true
			}
		}
	}
}

// unreachable reports whether err says this wisp can't reach a wispd of
// its own build by waiting: wispd is another build, or isn't installed,
// or there is no launchd.
func unreachable(err error) bool {
	var skew *client.SkewError
	return errors.As(err, &skew) || errors.Is(err, launchd.ErrNotInstalled) || errors.Is(err, launchd.ErrNoLaunchctl)
}
