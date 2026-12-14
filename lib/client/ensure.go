package client

import (
	"context"
	"errors"
	"net/http"
	"time"

	"wisp/lib/wire"
)

// ensureEvery is how often Ensure asks wispd again while it waits.
const ensureEvery = 50 * time.Millisecond

// Clock is what Ensure reads the time and waits with.
type Clock interface {
	Now() time.Time
	// Sleep waits d, or until ctx ends, and then returns ctx's error.
	Sleep(ctx context.Context, d time.Duration) error
}

// WithClock sets Ensure's clock. The real one by default.
func WithClock(clock Clock) Option { return func(c *Client) { c.clock = clock } }

type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }

func (realClock) Sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
	return ctx.Err()
}

// Launcher is how Ensure has launchd start or restart wispd, and how it
// learns whether launchd runs this wisp.
type Launcher struct {
	Kick    func() error           // start wispd when it isn't running: launchctl kickstart
	Restart func() error           // stop and start it: launchctl kickstart -k
	Program func() (string, error) // the wisp launchd runs as wispd; "" when it isn't loaded
	Self    string                 // this wisp's executable, links resolved
	// Replaced reports whether Self was written since this wisp started:
	// an install put another build in its place, which a wispd launchd
	// started since runs. nil is never.
	Replaced func() bool
}

// StaleError is Ensure's error for a wispd that answers with another build
// and that a restart doesn't bring onto this one: launchd runs another wisp,
// or the restarted wispd still runs the old build when the wait ends.
type StaleError struct {
	Skew    *SkewError
	Program string // the wisp launchd runs; "" when that isn't known
	Self    string // this wisp
	// Replaced says this wisp is the old build: Self was replaced since it
	// started (Launcher.Replaced).
	Replaced bool
}

// Error is the skew and what ends it, as wisp daemon status says them.
func (e *StaleError) Error() string {
	if e.Replaced {
		return e.Skew.Summary() + "; " + e.Self + " was replaced since this wisp started: run the command again"
	}
	return e.Skew.Summary() + "; " + SkewAdvice(e.Program, e.Self)
}

func (e *StaleError) Unwrap() error { return e.Skew }

// Ensure returns the version of a wispd that answers with this client's
// build. With none answering it calls l.Kick once, then asks every 50 ms
// until wait has passed.
//
// One answering with another build is restarted only when launchd runs this
// wisp (l.Program is l.Self) and this wisp is still the one on disk
// (l.Replaced is false; else this wisp is the old build, and the wispd the
// new one launched from the same path): Ensure asks it to restart (POST /v1/restart),
// then waits for it the same way, and kicks again once the old one has gone,
// so launchd starts the new one without waiting out its throttle. A wispd
// with no restart route (7a's), or that can't take this client's API, is
// restarted with l.Restart instead. When launchd runs another wisp, or
// l.Program fails, Ensure returns a *StaleError at once: a restart would
// bring back the same build. It returns one too when the restarted wispd is
// still on the old build after the wait.
//
// l.Kick's and l.Restart's errors end it at once, as they are. So do the
// caller's ctx ending, an error /v1/restart answers with other than 404,
// and any other failure that isn't about reaching wispd, such as a socket
// path that can't be used. A wispd of another build ends it with the
// *StaleError above. Only when no wispd answered before the wait passed is
// the error ErrUnavailable (errors.Is).
func (c *Client) Ensure(ctx context.Context, l Launcher, wait time.Duration) (wire.Version, error) {
	deadline := c.clock.Now().Add(wait)
	kicked, restarted := false, false
	for {
		v, err := c.Check(ctx, ProbeBudget)
		var skew *SkewError
		switch {
		case err == nil:
			return v, nil
		case ctx.Err() != nil:
			return v, ctx.Err()
		case errors.As(err, &skew) && !restarted:
			if l.Replaced != nil && l.Replaced() {
				return v, &StaleError{Skew: skew, Program: l.Self, Self: l.Self, Replaced: true}
			}
			if program, perr := l.Program(); perr != nil || program != l.Self {
				return v, &StaleError{Skew: skew, Program: program, Self: l.Self}
			}
			restarted = true
			if err := c.restart(ctx, l.Restart); err != nil {
				return v, err
			}
			deadline, kicked = c.clock.Now().Add(wait), false
		case skew != nil:
			err = &StaleError{Skew: skew, Program: l.Self, Self: l.Self}
		case errors.Is(err, ErrUnavailable):
			if !kicked {
				kicked = true
				if err := l.Kick(); err != nil {
					return v, err
				}
			}
		default:
			return v, err
		}
		if !c.clock.Now().Before(deadline) {
			return v, err
		}
		if err := c.clock.Sleep(ctx, ensureEvery); err != nil {
			return v, err
		}
	}
}

// restart asks wispd to restart, or launchd when wispd has no restart route
// or refuses this client's API. A wispd that went away meanwhile is fine:
// Ensure goes on to wait for the new one.
func (c *Client) restart(ctx context.Context, restart func() error) error {
	err := c.Do(ctx, ProbeBudget, http.MethodPost, wire.PathRestart, nil, nil)
	var we *wire.Error
	var skew *SkewError
	switch {
	case err == nil, errors.Is(err, ErrUnavailable) && ctx.Err() == nil:
		return nil
	case errors.As(err, &we) && we.Code == wire.CodeNotFound, errors.As(err, &skew):
		return restart()
	}
	return err
}
