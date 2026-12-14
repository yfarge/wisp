package client

import (
	"context"
	"net/http"
	"time"

	"wisp/lib/wire"
)

// SetupFinished posts a setup run's end, the run id names (POST
// /v1/setup/{id}/finished), within budget. A miss wraps ErrMissed and its
// cause, as PostHook's does: the setup window tries again, then spools
// the end for wispd to record when it starts. A refusal is a *wire.Error.
func (c *Client) SetupFinished(ctx context.Context, budget time.Duration, id string, in wire.SetupFinished) error {
	var said wire.Said
	rep, err := c.do(ctx, budget, http.MethodPost, wire.SetupAction(id, wire.SetupFinishedAction), nil, in, &said)
	return missed(ctx, rep, err)
}
