package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"wisp/apps/wispd/internal/caller"
	"wisp/apps/wispd/internal/hooks"
	agentcaller "wisp/lib/domain-agent/caller"
	"wisp/lib/domain-status/status"
	"wisp/lib/gateway/tmux"
	"wisp/lib/wire"
)

// withHooks gives the fixture an applier over its store and panes.
func (f *edgeFixture) withHooks() {
	f.d.Hooks = &hooks.Deps{
		Store: f.d.Store,
		Now:   time.Now,
		Logf:  f.d.Logf,
		Pane: func(target string) (tmux.Pane, error) {
			for _, p := range f.panes {
				if p.ID == target {
					return p, nil
				}
			}
			return tmux.Pane{}, fmt.Errorf("tmux pane %s: can't find pane", target)
		},
	}
}

// hookEnv is a Claude hook's envelope from %1, as its hook sends it.
func hookEnv(t *testing.T, event, payload string) wire.HookEnvelope {
	t.Helper()
	return hookEnvOf(t, "claude", event, payload)
}

// hookEnvOf is a hook's envelope of harness from %1.
func hookEnvOf(t *testing.T, harness, event, payload string) wire.HookEnvelope {
	t.Helper()
	e, err := wire.NewEnvelope(harness, event, []byte(payload), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	e.Pane, e.TmuxSocket, e.WsPane = "%1", tmuxSocket, string(featPane)
	return e
}

// postHook posts body to POST /v1/hooks/{harness}, as wispd routes it,
// through the edge, with ev as the request's evidence and the headers
// given. ctx is the request's.
func (f *edgeFixture) postHook(ctx context.Context, ev caller.Evidence, harness string, body any, header http.Header) *httptest.ResponseRecorder {
	b, _ := json.Marshal(body)
	r := httptest.NewRequest(http.MethodPost, wire.PathHooks+harness, bytes.NewReader(b)).WithContext(ctx)
	for k, vs := range header {
		r.Header[k] = vs
	}
	r = r.WithContext(caller.WithEvidence(r.Context(), ev))
	mux := http.NewServeMux()
	mux.Handle(http.MethodPost+" "+wire.PathHooks+"{harness}", edge(f.d, http.HandlerFunc(f.d.hook)))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, r)
	return rec
}

func hookAnswer(t *testing.T, rec *httptest.ResponseRecorder) wire.HookAnswer {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("POST %s: %d %s", wire.PathHooks, rec.Code, rec.Body)
	}
	var a wire.HookAnswer
	if err := json.Unmarshal(rec.Body.Bytes(), &a); err != nil {
		t.Fatalf("answer %s: %v", rec.Body, err)
	}
	return a
}

// A posted hook is applied and answered, and the route never decides who
// is calling: a hook can't wait for ps and tmux.
func TestAPostedHookIsAppliedWithoutDecidingTheCaller(t *testing.T) {
	f := newEdgeFixture(t)
	f.withHooks()
	rec := f.postHook(context.Background(), caller.Evidence{Peer: caller.Peer{PID: 102}, TmuxSocket: tmuxSocket, TmuxPane: "%1"},
		"claude", hookEnv(t, "UserPromptSubmit", `{"session_id":"C","prompt":"go on"}`), nil)
	hookAnswer(t, rec)
	if p, err := status.Get(f.d.Store, featPane); err != nil || p == nil || p.Status != status.Working {
		t.Errorf("after the prompt, the pane = %+v, %v; want working", p, err)
	}
	if *f.reads != 0 {
		t.Errorf("the hook route read ps or tmux's panes %d times, want none", *f.reads)
	}
}

// A hook that gives up waiting doesn't undo its work: wispd applies it
// anyway, and the inbox drops the copy the hook spooled.
func TestAHookIsAppliedWhenItsCallerHangsUp(t *testing.T) {
	f := newEdgeFixture(t)
	f.withHooks()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	f.postHook(ctx, you, "claude", hookEnv(t, "UserPromptSubmit", `{"session_id":"C"}`), nil)
	if p, err := status.Get(f.d.Store, featPane); err != nil || p == nil || p.Status != status.Working {
		t.Errorf("after a prompt whose hook hung up, the pane = %+v, %v; want working", p, err)
	}
}

// Neither the agent's token nor the tokens Claude's env file holds reach
// wispd's log, even when the hook fails.
func TestAHooksTokensNeverReachTheLog(t *testing.T) {
	f := newEdgeFixture(t)
	f.withHooks()
	held, _ := agentcaller.HeldOf(f.token)
	other, _, err := agentcaller.Issue(string(f.agent), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	otherHeld, _ := agentcaller.HeldOf(other)
	header := http.Header{}
	header.Set(wire.HeaderAgent, f.token)
	value := agentcaller.FormatHeld([]agentcaller.HeldToken{held, otherHeld})
	header.Set(wire.HeaderHeldTokens, value)
	ev := caller.Evidence{Peer: caller.Peer{PID: 102}, TmuxSocket: tmuxSocket, Token: agentcaller.ClaimOf(f.token)}
	for _, body := range []any{
		hookEnv(t, "SessionStart", `{"session_id":"C","source":"startup"}`),
		hookEnv(t, "Stop", `{"session_id":7}`), // fails
		"not an envelope",
	} {
		f.postHook(context.Background(), ev, "claude", body, header)
	}
	logs := f.logs.String()
	if logs == "" {
		t.Fatal("nothing was logged: the test proves nothing")
	}
	_, secret, _ := agentcaller.Parse(f.token)
	_, otherSecret, _ := agentcaller.Parse(other)
	for _, s := range []string{secret, otherSecret, value, fmt.Sprintf("%x", held.Hash), fmt.Sprintf("%x", otherHeld.Hash)} {
		if strings.Contains(logs, s) {
			t.Errorf("the log holds %q:\n%s", s, logs)
		}
	}
}

// The route takes only its harness's envelopes. One of a newer format is
// a skew the hook spools for a newer wispd.
func TestTheHookRouteRefusesWhatItCantApply(t *testing.T) {
	f := newEdgeFixture(t)
	f.withHooks()
	other := hookEnv(t, "Stop", `{}`)
	other.Harness = "other"
	if rec := f.postHook(context.Background(), you, "claude", other, nil); rec.Code != http.StatusBadRequest {
		t.Errorf("another harness's envelope: %d %s, want 400", rec.Code, rec.Body)
	}
	newer := hookEnv(t, "Stop", `{}`)
	newer.Format = wire.EnvelopeFormat + 1
	if rec := f.postHook(context.Background(), you, "claude", newer, nil); rec.Code != http.StatusUpgradeRequired {
		t.Errorf("a newer format: %d %s, want 426", rec.Code, rec.Body)
	}
	if rec := f.postHook(context.Background(), you, "claude", "{", nil); rec.Code != http.StatusBadRequest {
		t.Errorf("a body that isn't an envelope: %d %s, want 400", rec.Code, rec.Body)
	}
}
