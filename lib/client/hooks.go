package client

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"wisp/lib/wire"
)

// ErrMissed means wispd didn't take a posted hook: it is down or didn't
// answer within the budget, or answered 404 (a wispd without the route),
// 426 (one that doesn't serve this API) or 5xx (one that can't apply it
// now). The hook spools its envelope for a wispd that will.
var ErrMissed = errors.New("wispd didn't take the hook")

// PostHook is POST /v1/hooks/{harness}: it gives wispd a hook's envelope
// within budget, and gives wispd's answer. held, when not "", names the
// tokens the harness's env file holds (wire.HeaderHeldTokens), never their
// secrets. A miss wraps ErrMissed and its cause. A 2xx is applied, by any
// build. Any other reply is wispd refusing the hook, a *wire.Error.
func (c *Client) PostHook(ctx context.Context, budget time.Duration, env wire.HookEnvelope, held string) (wire.HookAnswer, error) {
	var header http.Header
	if held != "" {
		header = http.Header{wire.HeaderHeldTokens: {held}}
	}
	var ans wire.HookAnswer
	rep, err := c.do(ctx, budget, http.MethodPost, wire.PathHooks+env.Harness, header, env, &ans)
	if err == nil {
		return ans, nil
	}
	var skew *SkewError
	switch {
	case errors.Is(err, ErrUnavailable), errors.As(err, &skew),
		rep.status == http.StatusNotFound, rep.status >= 500,
		rep.status == 0 && !errors.Is(err, ctx.Err()):
		return ans, fmt.Errorf("%w: %w", ErrMissed, err)
	case rep.status >= 200 && rep.status <= 299:
		return ans, nil // applied: an answer this build can't read gives nothing
	}
	return ans, err
}
