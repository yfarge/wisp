package client

import (
	"context"
	"net/http"
	"time"

	"wisp/lib/wire"
)

// StartAgent is POST /v1/agents: wispd starts the agent of the pane in,
// and gives a token for it.
func (c *Client) StartAgent(ctx context.Context, budget time.Duration, in wire.AgentStart) (wire.AgentToken, error) {
	var out wire.AgentToken
	err := c.Do(ctx, budget, http.MethodPost, wire.PathAgents, in, &out)
	return out, err
}
