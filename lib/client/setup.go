package client

import (
	"context"
	"net/http"
	"net/url"
	"time"

	"wisp/lib/wire"
)

// SetupFinished posts a setup run's end, the run id names (POST
// /v1/setup/{id}/finished), within budget. A miss wraps ErrMissed and its
// cause, as PostHook's does: the setup window tries again, then spools
// the end, which wispd records as it drains the spool (as it starts, and
// every 2 s). A refusal is a *wire.Error.
func (c *Client) SetupFinished(ctx context.Context, budget time.Duration, id string, in wire.SetupFinished) error {
	var said wire.Said
	rep, err := c.do(ctx, budget, http.MethodPost, wire.SetupAction(id, wire.SetupFinishedAction), nil, in, &said)
	return missed(ctx, rep, err)
}

// SetupState reads where the setup of the one worktree ref names stands
// (GET /v1/setup?ref=), within budget.
func (c *Client) SetupState(ctx context.Context, budget time.Duration, ref string) (wire.SetupState, error) {
	var out wire.SetupState
	err := c.Do(ctx, budget, http.MethodGet, wire.PathSetupState+"?ref="+url.QueryEscape(ref), nil, &out)
	return out, err
}
