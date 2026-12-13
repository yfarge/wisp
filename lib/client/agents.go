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

// OwnAgent is POST /v1/agents/own: a token for the open agent of the
// caller's own pane, which wispd finds from the caller's processes, when
// that agent holds none. It starts no agent.
func (c *Client) OwnAgent(ctx context.Context, budget time.Duration) (wire.AgentToken, error) {
	var out wire.AgentToken
	err := c.Do(ctx, budget, http.MethodPost, wire.PathOwnAgent, nil, &out)
	return out, err
}
