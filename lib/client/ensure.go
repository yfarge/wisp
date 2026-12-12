package client

import (
	"context"
	"errors"
	"fmt"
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

// Ensure returns the version of a wispd that answers with this client's
// build. With none answering it calls kick once, then asks every 50 ms
// until wait has passed. One answering with another build is asked to
// restart (POST /v1/restart), then waited for the same way; kick runs again
// once the old one has gone, so launchd starts the new one without waiting
// out its throttle. A wispd with no restart route (7a's), or that can't
// take this client's API, is restarted with restart instead.
//
// kick's and restart's errors end it at once, as they are. So do the
// caller's ctx ending and any other failure that isn't about reaching
// wispd, such as a socket path that can't be used. Otherwise the error Is
// ErrUnavailable; for a wispd that stays on another build, it also holds
// the *SkewError.
func (c *Client) Ensure(ctx context.Context, kick, restart func() error, wait time.Duration) (wire.Version, error) {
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
			restarted = true
			if err := c.restart(ctx, restart); err != nil {
				return v, err
			}
			deadline, kicked = c.clock.Now().Add(wait), false
		case skew != nil:
			err = fmt.Errorf("%w: %w", ErrUnavailable, skew)
		case errors.Is(err, ErrUnavailable):
			if !kicked {
				kicked = true
				if err := kick(); err != nil {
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
