package api_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"wisp/lib/client"
	"wisp/lib/wire"
)

// POST /v1/agents passes the edge, which reads AI_AGENT from the header the
// client sends: an agent is refused by the policy, and you, outside
// tmux, name no pane of wispd's server.
func TestTheAgentRoutesPassTheEdge(t *testing.T) {
	d := fixture(t)
	start := func(env map[string]string) error {
		c := client.New(d.paths.Socket, client.WithBuild(build), client.WithEnv(func(k string) string { return env[k] }))
		_, err := c.StartAgent(context.Background(), 5*time.Second, wire.AgentStart{Harness: "claude", Pane: "%1"})
		return err
	}
	var we *wire.Error
	if err := start(map[string]string{"AI_AGENT": "claude-code"}); !errors.As(err, &we) || we.Code != "refused_for_agent" {
		t.Errorf("an agent's start: %v, want refused_for_agent", err)
	}
	if err := start(nil); !errors.As(err, &we) || we.Code != wire.CodeNotFound {
		t.Errorf("your start outside tmux: %v, want not_found", err)
	}
}
