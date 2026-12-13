package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"wisp/apps/wispd/internal/caller"
	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-agent/agent"
	agentcaller "wisp/lib/domain-agent/caller"
	"wisp/lib/domain-session/pane"
	"wisp/lib/gateway/tmux"
	"wisp/lib/wire"
)

// you is the user, typing in a shell under no pane, on wispd's server.
var you = caller.Evidence{Peer: caller.Peer{PID: 300}, TmuxSocket: tmuxSocket}

// answer decodes a reply: the AgentToken of a 200, or the wire.Error of
// any other status.
func answer(t *testing.T, rec *httptest.ResponseRecorder) (wire.AgentToken, wire.Error) {
	t.Helper()
	var tok wire.AgentToken
	var e wire.Error
	out := any(&tok)
	if rec.Code != http.StatusOK {
		out = &e
	}
	if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
		t.Fatalf("reply %d %s: %v", rec.Code, rec.Body, err)
	}
	return tok, e
}

// openAgents counts the agents open in a pane.
func (f *edgeFixture) openAgents(t *testing.T, p pane.ID) int {
	t.Helper()
	var n int
	if err := f.d.Store.DB.QueryRow(`SELECT count(*) FROM agent WHERE pane_id = ? AND ended_at IS NULL`, string(p)).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// The user starts an agent in a pane of wispd's server: wispd starts the
// pane's agent as a fresh start does (agent.Start, startup), gives it a
// token, and keeps only the token's hash.
func TestAgentStartIssuesATokenAndStoresItsHash(t *testing.T) {
	f := newEdgeFixture(t)
	rec := f.serve(http.HandlerFunc(f.d.startAgent), you, http.MethodPost, wire.PathAgents, wire.AgentStart{Harness: "claude", Pane: "%1"})
	got, e := answer(t, rec)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST %s: %d %+v", wire.PathAgents, rec.Code, e)
	}
	id, _, ok := agentcaller.Parse(got.Token)
	if !ok || id != got.AgentID {
		t.Fatalf("token %q for agent %s: parsed %q, %v", got.Token, got.AgentID, id, ok)
	}
	if got.AgentID == string(f.agent) {
		t.Errorf("a fresh start kept the pane's open agent %s", f.agent)
	}
	row, found, err := agent.ByID(f.d.Store.DB, agent.ID(got.AgentID))
	if err != nil || !found {
		t.Fatalf("agent %s: %v, %v", got.AgentID, found, err)
	}
	if !row.Open || row.PaneID != featPane || row.TaskID != featID.Qid() || row.Harness != "claude" {
		t.Errorf("agent = %+v, want open in %s, of feat, harness claude", row, featPane)
	}
	if !row.HasToken || !agentcaller.ClaimOf(got.Token).Matches(row.TokenHash) {
		t.Errorf("the stored hash doesn't match the token")
	}
	var stored string
	if err := f.d.Store.DB.QueryRow(`SELECT token_hash FROM agent WHERE id = ?`, got.AgentID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if _, secret, _ := agentcaller.Parse(got.Token); strings.Contains(stored, secret) || strings.Contains(f.logs.String(), secret) {
		t.Error("the secret is stored or logged")
	}
	if n := f.openAgents(t, featPane); n != 1 {
		t.Errorf("%d agents open in the pane, want 1", n)
	}
}

// Resuming a conversation (Session) is a resume: the conversation's agent,
// open in this pane, stays, with a new token.
func TestAgentStartWithASessionResumesItsAgent(t *testing.T) {
	f := newEdgeFixture(t)
	if _, err := f.d.Store.DB.Exec(`INSERT INTO conversation (agent_id, session_id, started_at) VALUES (?, 'conv-1', '2026-12-12T00:00:00Z')`, string(f.agent)); err != nil {
		t.Fatal(err)
	}
	rec := f.serve(http.HandlerFunc(f.d.startAgent), you, http.MethodPost, wire.PathAgents, wire.AgentStart{Harness: "claude", Pane: "%1", Session: "conv-1"})
	got, e := answer(t, rec)
	if rec.Code != http.StatusOK || got.AgentID != string(f.agent) {
		t.Fatalf("POST %s with a session: %d %+v %+v, want agent %s kept", wire.PathAgents, rec.Code, got, e, f.agent)
	}
	row, _, _ := agent.ByID(f.d.Store.DB, f.agent)
	if !agentcaller.ClaimOf(got.Token).Matches(row.TokenHash) || agentcaller.ClaimOf(f.token).Matches(row.TokenHash) {
		t.Error("the new token doesn't match, or the old one still does")
	}
}

// An agent can't start an agent: its token is for the process wisp
// starts. The refusal is the policy's (agent/start).
func TestAnAgentCantStartAnAgent(t *testing.T) {
	f := newEdgeFixture(t)
	for name, ev := range map[string]caller.Evidence{
		"AI_AGENT":          {Peer: caller.Peer{PID: 300}, AIAgent: true, TmuxSocket: tmuxSocket},
		"a token":           {Peer: caller.Peer{PID: 300}, Token: agentcaller.ClaimOf(f.token), TmuxSocket: tmuxSocket},
		"a Claude above":    {Peer: caller.Peer{PID: 102}, TmuxSocket: tmuxSocket},
		"a malformed token": {Peer: caller.Peer{PID: 300}, Token: agentcaller.ClaimOf("wa1.x"), TmuxSocket: tmuxSocket},
	} {
		rec := f.serve(http.HandlerFunc(f.d.startAgent), ev, http.MethodPost, wire.PathAgents, wire.AgentStart{Harness: "claude", Pane: "%1"})
		_, e := answer(t, rec)
		const want = "agents can't start an agent in a pane: an agent's token is for the process wisp starts; ask the user"
		if rec.Code != http.StatusForbidden || e.Code != "refused_for_agent" || e.Message != want {
			t.Errorf("%s: %d %+v, want 403 refused_for_agent %q", name, rec.Code, e, want)
		}
	}
	if n := f.openAgents(t, featPane); n != 1 {
		t.Errorf("%d agents open in the pane, want only the first", n)
	}
	if row, _, _ := agent.ByID(f.d.Store.DB, f.agent); !row.Open || !agentcaller.ClaimOf(f.token).Matches(row.TokenHash) {
		t.Error("a refused start changed the pane's agent")
	}
}

// Only a pane of a wisp task's session on wispd's own server gets an
// agent: any other answers not_found, and nothing is written.
func TestAgentStartNeedsAWispPaneOnWispdsServer(t *testing.T) {
	f := newEdgeFixture(t)
	f.panes = append(f.panes, tmux.Pane{ID: "%2", PID: 200, Window: "@2", Session: "scratch", Socket: tmuxSocket})
	for _, c := range []struct {
		name, socket, pane, harness string
		code                        int
	}{
		{"a pane outside wisp's sessions", tmuxSocket, "%2", "claude", http.StatusNotFound},
		{"a pane tmux doesn't list", tmuxSocket, "%9", "claude", http.StatusNotFound},
		{"no socket", "", "%1", "claude", http.StatusNotFound},
		{"another server's pane", "/tmp/tmux-501/other", "%1", "claude", http.StatusNotFound},
		{"no pane", tmuxSocket, "", "claude", http.StatusBadRequest},
		{"a harness wisp doesn't know", tmuxSocket, "%1", "other", http.StatusBadRequest},
	} {
		ev := you
		ev.TmuxSocket = c.socket
		rec := f.serve(http.HandlerFunc(f.d.startAgent), ev, http.MethodPost, wire.PathAgents, wire.AgentStart{Harness: c.harness, Pane: c.pane})
		if _, e := answer(t, rec); rec.Code != c.code {
			t.Errorf("%s: %d %+v, want %d", c.name, rec.Code, e, c.code)
		}
	}
	if n := f.openAgents(t, featPane); n != 1 {
		t.Errorf("%d agents open in %%1, want only the first", n)
	}
}

// A pane wisp hasn't tagged yet, in a wisp task's session (its windows
// open before wisp tags them), is tagged and registered as a hook would.
func TestAgentStartTagsANewPane(t *testing.T) {
	f := newEdgeFixture(t)
	f.panes = append(f.panes, tmux.Pane{ID: "%2", PID: 200, Window: "@2", Session: "feat", WsSession: string(featID), Socket: tmuxSocket})
	newPane := qidtest.ID[qid.Pane](2)
	f.d.TagPane = func(tmuxPane, id string) (string, error) {
		if tmuxPane != "%2" {
			t.Errorf("tagged %s, want %%2", tmuxPane)
		}
		return string(newPane), nil // another tagged it first: its id holds
	}
	rec := f.serve(http.HandlerFunc(f.d.startAgent), you, http.MethodPost, wire.PathAgents, wire.AgentStart{Harness: "claude", Pane: "%2"})
	got, e := answer(t, rec)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST %s: %d %+v", wire.PathAgents, rec.Code, e)
	}
	if p, err := pane.Get(f.d.Store.DB, newPane); err != nil || p.TmuxPane != "%2" || p.SessionID != featID.Qid() {
		t.Errorf("pane %s = %+v, %v; want registered at %%2 in feat's session", newPane, p, err)
	}
	if row, _, _ := agent.ByID(f.d.Store.DB, agent.ID(got.AgentID)); row.PaneID != newPane {
		t.Errorf("the agent is in %s, want %s", row.PaneID, newPane)
	}
}

// An agent asks for its own pane's agent's token: the pane is the one its
// processes run under, never one it names, and no agent starts.
func TestOwnAgentGivesThePanesOpenAgentAToken(t *testing.T) {
	f := newEdgeFixture(t)
	hook := caller.Evidence{Peer: caller.Peer{PID: 102}, TmuxPane: "%9", TmuxSocket: tmuxSocket}
	f.dropToken(t)
	rec := f.serve(http.HandlerFunc(f.d.ownAgent), hook, http.MethodPost, wire.PathOwnAgent, nil)
	got, e := answer(t, rec)
	if rec.Code != http.StatusOK || got.AgentID != string(f.agent) {
		t.Fatalf("POST %s: %d %+v %+v, want agent %s", wire.PathOwnAgent, rec.Code, got, e, f.agent)
	}
	row, _, _ := agent.ByID(f.d.Store.DB, f.agent)
	if !agentcaller.ClaimOf(got.Token).Matches(row.TokenHash) {
		t.Error("the stored hash doesn't match the token")
	}
	if n := f.openAgents(t, featPane); n != 1 {
		t.Errorf("%d agents open, want the one", n)
	}

	for name, ev := range map[string]caller.Evidence{
		"a caller with a token":  {Peer: caller.Peer{PID: 102}, Token: agentcaller.ClaimOf(got.Token), TmuxSocket: tmuxSocket},
		"you, in the pane":       {Peer: caller.Peer{PID: 103}, TmuxPane: "%1", TmuxSocket: tmuxSocket},
		"an agent under no pane": {Peer: caller.Peer{PID: 300}, AIAgent: true, TmuxPane: "%1", TmuxSocket: tmuxSocket},
	} {
		rec := f.serve(http.HandlerFunc(f.d.ownAgent), ev, http.MethodPost, wire.PathOwnAgent, nil)
		if _, e := answer(t, rec); rec.Code == http.StatusOK {
			t.Errorf("%s got a token: %+v", name, e)
		}
	}
	if row, _, _ := agent.ByID(f.d.Store.DB, f.agent); !agentcaller.ClaimOf(got.Token).Matches(row.TokenHash) {
		t.Error("a refused request changed the agent's token")
	}
}

// dropToken leaves the fixture's agent holding no token, as a reopen does.
func (f *edgeFixture) dropToken(t *testing.T) {
	t.Helper()
	if _, err := f.d.Store.DB.Exec(`UPDATE agent SET token_hash = NULL WHERE id = ?`, string(f.agent)); err != nil {
		t.Fatal(err)
	}
}

// The pane's open agent already holds a token: /own gives no other, so no
// process in the pane can revoke the one the agent runs with.
func TestOwnAgentLeavesATokenTheAgentHolds(t *testing.T) {
	f := newEdgeFixture(t)
	hook := caller.Evidence{Peer: caller.Peer{PID: 102}, TmuxSocket: tmuxSocket}
	rec := f.serve(http.HandlerFunc(f.d.ownAgent), hook, http.MethodPost, wire.PathOwnAgent, nil)
	if _, e := answer(t, rec); rec.Code != http.StatusConflict || e.Code != "conflict" {
		t.Errorf("POST %s for an agent with a token: %d %+v, want 409 conflict", wire.PathOwnAgent, rec.Code, e)
	}
	if row, _, _ := agent.ByID(f.d.Store.DB, f.agent); !agentcaller.ClaimOf(f.token).Matches(row.TokenHash) {
		t.Error("the agent's token no longer matches")
	}
}

// /own answers 409 for two reasons, and says which: the agent holds a token
// already, or it ended while the request ran (the first token is stored
// only for an open agent).
func TestOwnAgentsConflictSaysWhy(t *testing.T) {
	f := newEdgeFixture(t)
	err := f.d.ownConflict(f.agent)
	if errs.CodeOf(err) != errs.Conflict || !strings.Contains(err.Error(), "already holds a token") {
		t.Errorf("for an agent with a token: %v, want a conflict saying it holds one", err)
	}

	if err := agent.End(f.d.Store, featPane, time.Now()); err != nil {
		t.Fatal(err)
	}
	err = f.d.ownConflict(f.agent)
	if errs.CodeOf(err) != errs.Conflict || !strings.Contains(err.Error(), "ended") || strings.Contains(err.Error(), "holds a token") {
		t.Errorf("for an agent that ended: %v, want a conflict saying it ended", err)
	}
}

// The agent ends, then comes back as a resume of its conversation (an
// unwrapped Claude's SessionStart, restore and the check reopen it the
// same way): its old token names no task. The agent's own process gets a
// new one from /own.
func TestAReopenedAgentsOldTokenIsRefused(t *testing.T) {
	f := newEdgeFixture(t)
	if _, err := f.d.Store.DB.Exec(`INSERT INTO conversation (agent_id, session_id, started_at) VALUES (?, 'conv-1', '2026-12-12T00:00:00Z')`, string(f.agent)); err != nil {
		t.Fatal(err)
	}
	if err := agent.End(f.d.Store, featPane, time.Now()); err != nil {
		t.Fatal(err)
	}
	if id, err := agent.Start(f.d.Store, featPane, featID.Qid(), "claude", agent.SourceResume, "conv-1"); err != nil || id != f.agent {
		t.Fatalf("the resume gave %s, %v; want %s reopened", id, err, f.agent)
	}
	old := caller.Evidence{Peer: caller.Peer{PID: 300}, Token: agentcaller.ClaimOf(f.token)}
	if got := f.actorOf(t, old); got.Kind != actor.Agent || got.TaskID != "" || got.AgentID != "" {
		t.Errorf("the old token gives %+v, want an agent with no task", got)
	}

	rec := f.serve(http.HandlerFunc(f.d.ownAgent), caller.Evidence{Peer: caller.Peer{PID: 102}, TmuxSocket: tmuxSocket}, http.MethodPost, wire.PathOwnAgent, nil)
	got, e := answer(t, rec)
	if rec.Code != http.StatusOK || got.AgentID != string(f.agent) {
		t.Fatalf("POST %s: %d %+v, want a new token for %s", wire.PathOwnAgent, rec.Code, e, f.agent)
	}
	if a := f.actorOf(t, caller.Evidence{Peer: caller.Peer{PID: 300}, Token: agentcaller.ClaimOf(got.Token)}); a.AgentID != string(f.agent) || a.TaskID != string(featID) {
		t.Errorf("the new token gives %+v, want agent %s of feat", a, f.agent)
	}
}

// POST /v1/agents resuming an ended agent's conversation reopens it with a
// new token, and the one it held before stays dead.
func TestAgentStartReopeningAnAgentRevokesItsOldToken(t *testing.T) {
	f := newEdgeFixture(t)
	if _, err := f.d.Store.DB.Exec(`INSERT INTO conversation (agent_id, session_id, started_at) VALUES (?, 'conv-1', '2026-12-12T00:00:00Z')`, string(f.agent)); err != nil {
		t.Fatal(err)
	}
	if err := agent.End(f.d.Store, featPane, time.Now()); err != nil {
		t.Fatal(err)
	}
	rec := f.serve(http.HandlerFunc(f.d.startAgent), you, http.MethodPost, wire.PathAgents, wire.AgentStart{Harness: "claude", Pane: "%1", Session: "conv-1"})
	got, e := answer(t, rec)
	if rec.Code != http.StatusOK || got.AgentID != string(f.agent) {
		t.Fatalf("POST %s: %d %+v, want agent %s reopened", wire.PathAgents, rec.Code, e, f.agent)
	}
	row, _, _ := agent.ByID(f.d.Store.DB, f.agent)
	if !row.Open || !agentcaller.ClaimOf(got.Token).Matches(row.TokenHash) || agentcaller.ClaimOf(f.token).Matches(row.TokenHash) {
		t.Errorf("agent = %+v: want open, the new token matching and the old one not", row)
	}
}

// A write that commits wakes the dispatcher, so its consumers see it
// soon; a refused one doesn't.
func TestAgentWritesWakeTheDispatcher(t *testing.T) {
	f := newEdgeFixture(t)
	woken := 0
	f.d.Wake = func() { woken++ }

	rec := f.serve(http.HandlerFunc(f.d.startAgent), you, http.MethodPost, wire.PathAgents, wire.AgentStart{Harness: "claude", Pane: "%9"})
	if rec.Code == http.StatusOK || woken != 0 {
		t.Fatalf("a refused start: %d, woke %d times; want refused, none", rec.Code, woken)
	}
	rec = f.serve(http.HandlerFunc(f.d.startAgent), you, http.MethodPost, wire.PathAgents, wire.AgentStart{Harness: "claude", Pane: "%1"})
	if rec.Code != http.StatusOK || woken != 1 {
		t.Errorf("a start: %d, woke %d times; want 200, once", rec.Code, woken)
	}

	// The pane's agent, from its own process, gets a token once; asking
	// again is a conflict.
	g := newEdgeFixture(t)
	g.d.Wake = func() { woken++ }
	g.dropToken(t)
	hook := caller.Evidence{Peer: caller.Peer{PID: 102}, TmuxPane: "%9", TmuxSocket: tmuxSocket}
	rec = g.serve(http.HandlerFunc(g.d.ownAgent), hook, http.MethodPost, wire.PathOwnAgent, nil)
	if rec.Code != http.StatusOK || woken != 2 {
		t.Errorf("own: %d, woke %d times in all; want 200, twice", rec.Code, woken)
	}
	rec = g.serve(http.HandlerFunc(g.d.ownAgent), hook, http.MethodPost, wire.PathOwnAgent, nil)
	if rec.Code == http.StatusOK || woken != 2 {
		t.Errorf("own again: %d, woke %d times in all; want a conflict, still twice", rec.Code, woken)
	}
}
