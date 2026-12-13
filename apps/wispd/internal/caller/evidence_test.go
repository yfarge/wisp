package caller_test

import (
	"context"
	"crypto/rand"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"wisp/apps/wispd/internal/caller"
	agentcaller "wisp/lib/domain-agent/caller"
	"wisp/lib/wire"
)

// agent1 is an agent's qid, as tokens carry.
const agent1 = "qid::agent:00000000-0000-7000-8000-000000000001"

func TestEvidenceFromRequest(t *testing.T) {
	tok, hash, err := agentcaller.Issue(agent1, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	peer := caller.Peer{UID: 501, PID: 42}

	t.Run("a well-formed token", func(t *testing.T) {
		r := httptest.NewRequest("GET", wire.PathHealth, nil)
		r.Header.Set(wire.HeaderAgent, tok)
		r.Header.Set(wire.HeaderClient, "hook")
		r.Header.Set(wire.HeaderTmuxPane, "%7")
		r.Header.Set(wire.HeaderTmuxSocket, "/tmp/tmux-501/default")
		ev := caller.FromRequest(r, peer)
		if ev.Peer != peer || ev.Client != "hook" || ev.TmuxPane != "%7" || ev.TmuxSocket != "/tmp/tmux-501/default" {
			t.Fatalf("FromRequest = %+v", ev)
		}
		if !ev.Token.Sent || !ev.Token.WellFormed || ev.Token.AgentID != agent1 || !ev.Token.Matches(hash) {
			t.Fatalf("Token = %+v", ev.Token)
		}
	})

	t.Run("a malformed token", func(t *testing.T) {
		r := httptest.NewRequest("GET", wire.PathHealth, nil)
		r.Header.Set(wire.HeaderAgent, "wa1.agent-1.short")
		ev := caller.FromRequest(r, peer)
		if !ev.Token.Sent || ev.Token.WellFormed || ev.Token.AgentID != "" {
			t.Fatalf("Token = %+v, want sent, not well-formed, no agent id", ev.Token)
		}
	})

	t.Run("AI_AGENT", func(t *testing.T) {
		r := httptest.NewRequest("GET", wire.PathHealth, nil)
		r.Header.Set(wire.HeaderAIAgent, "1")
		if ev := caller.FromRequest(r, peer); !ev.AIAgent {
			t.Fatalf("FromRequest = %+v, want AIAgent", ev)
		}
	})

	t.Run("no token", func(t *testing.T) {
		ev := caller.FromRequest(httptest.NewRequest("GET", wire.PathHealth, nil), peer)
		if ev.Token.Sent || ev.Token.WellFormed || ev.Token.AgentID != "" || ev.Client != "" || ev.TmuxPane != "" || ev.TmuxSocket != "" || ev.AIAgent {
			t.Fatalf("FromRequest = %+v, want nothing but the peer", ev)
		}
	})
}

func TestEvidenceRidesTheContext(t *testing.T) {
	if _, ok := caller.FromContext(context.Background()); ok {
		t.Fatal("FromContext found evidence in an empty context")
	}
	want := caller.Evidence{Peer: caller.Peer{UID: 1, PID: 2}, Client: "cli"}
	got, ok := caller.FromContext(caller.WithEvidence(context.Background(), want))
	if !ok || got != want {
		t.Fatalf("FromContext = %+v, %v; want %+v", got, ok, want)
	}
}

func TestEvidenceNeverPrintsTheSecret(t *testing.T) {
	tok, _, err := agentcaller.Issue(agent1, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	_, secret, _ := agentcaller.Parse(tok)
	r := httptest.NewRequest("GET", wire.PathHealth, nil)
	r.Header.Set(wire.HeaderAgent, tok)
	ev := caller.FromRequest(r, caller.Peer{UID: 501, PID: 42})

	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%d"} {
		out := fmt.Sprintf(verb, ev) + fmt.Sprintf(verb, ev.Token)
		if strings.Contains(out, secret) {
			t.Errorf("%s prints the secret: %s", verb, out)
		}
	}
	if out := fmt.Sprintf("%+v", ev); !strings.Contains(out, agent1) {
		t.Errorf("%%+v = %s, want it to name the agent id", out)
	}
}
