package caller

import (
	"context"
	"net/http"

	agentcaller "wisp/lib/domain-agent/caller"
	"wisp/lib/wire"
)

// Evidence is what the daemon knows about a request's caller. api's edge
// turns it into an actor (caller.Decide), when a handler asks.
type Evidence struct {
	Peer       Peer
	Client     string // Wisp-Client
	TmuxPane   string // Wisp-Tmux-Pane: a hint only
	TmuxSocket string // Wisp-Tmux-Socket: the server TmuxPane is a pane of
	Token      agentcaller.TokenClaim
	AIAgent    bool // Wisp-AI-Agent: the caller's AI_AGENT is set
}

// FromRequest reads a request's evidence: p, read from its connection, and
// what its headers claim.
func FromRequest(r *http.Request, p Peer) Evidence {
	return Evidence{
		Peer:       p,
		Client:     r.Header.Get(wire.HeaderClient),
		TmuxPane:   r.Header.Get(wire.HeaderTmuxPane),
		TmuxSocket: r.Header.Get(wire.HeaderTmuxSocket),
		Token:      agentcaller.ClaimOf(r.Header.Get(wire.HeaderAgent)),
		AIAgent:    r.Header.Get(wire.HeaderAIAgent) != "",
	}
}

type evidenceKey struct{}

// WithEvidence returns ctx carrying e.
func WithEvidence(ctx context.Context, e Evidence) context.Context {
	return context.WithValue(ctx, evidenceKey{}, e)
}

// FromContext returns the evidence WithEvidence put in ctx.
func FromContext(ctx context.Context) (Evidence, bool) {
	e, ok := ctx.Value(evidenceKey{}).(Evidence)
	return e, ok
}
