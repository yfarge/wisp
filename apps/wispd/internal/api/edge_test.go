package api

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"wisp/apps/wispd/internal/caller"
	"wisp/lib/common/actor"
	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-agent/agent"
	agentcaller "wisp/lib/domain-agent/caller"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-session/snapshot"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

// The edge's fixture: task feat (sub task feat-sub under it), whose
// session has one pane, %1, tagged and registered, with an agent open in
// it that holds a token. wispd's tmux server is tmuxSocket. %1's shell is
// pid 100; pid 300 runs under no pane.
var (
	featID    = qidtest.ID[qid.Task](1)
	featSubID = qidtest.ID[qid.Task](2)
	featPane  = qidtest.ID[qid.Pane](1)
)

const tmuxSocket = "/tmp/tmux-501/default"

type edgeFixture struct {
	d     Deps
	agent agent.ID
	token string
	reads *int // ps and list-panes reads, together
	logs  *bytes.Buffer
	panes []tmux.Pane
}

func newEdgeFixture(t *testing.T) *edgeFixture {
	t.Helper()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := st.DB.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO task (id, display_id, name, folder, created_at) VALUES (?, ?, 'feat', '/t/feat', ?)`, string(featID), featID.DisplayID(), sqlite.Now())
	exec(`INSERT INTO task (id, display_id, name, folder, created_at, parent_id) VALUES (?, ?, 'feat-sub', '/t/feat-sub', ?, ?)`, string(featSubID), featSubID.DisplayID(), sqlite.Now(), string(featID))
	exec(`INSERT INTO session (id, key, tmux_name) VALUES (?, ?, 'feat')`, string(featID), string(featID))
	if err := pane.Register(st, pane.Pane{ID: featPane, SessionID: featID.Qid(), TmuxPane: "%1", Window: "@1"}); err != nil {
		t.Fatal(err)
	}
	id, err := agent.Start(st, featPane, featID.Qid(), "claude", agent.SourceStartup, "")
	if err != nil {
		t.Fatal(err)
	}
	tok, hash, err := agentcaller.Issue(string(id), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := agent.SetTokenHash(st.DB, id, hash); err != nil {
		t.Fatal(err)
	}
	f := &edgeFixture{agent: id, token: tok, reads: new(int), logs: &bytes.Buffer{}}
	f.panes = []tmux.Pane{{ID: "%1", PID: 100, Window: "@1", Session: "feat", WsPane: string(featPane), WsSession: string(featID), Socket: tmuxSocket}}
	procs := []snapshot.Proc{
		{PID: 100, PPID: 1, Args: "-zsh"},
		{PID: 101, PPID: 100, Args: "claude"},
		{PID: 104, PPID: 101, Args: "/bin/zsh -c wisp title x"},
		{PID: 102, PPID: 104, Args: "wisp"},
		{PID: 103, PPID: 100, Args: "wisp"},
		{PID: 300, PPID: 1, Args: "wisp"},
	}
	f.d = Deps{
		Store: st,
		Procs: func() ([]snapshot.Proc, error) { *f.reads++; return procs, nil },
		Panes: func() ([]tmux.Pane, error) { *f.reads++; return f.panes, nil },
		// Every shell started after the calls a test makes, which are as
		// of now, unless a test says otherwise.
		StartOf: func(int) (time.Time, error) { return time.Now().Add(time.Hour).Truncate(time.Second), nil },
		Routing: new(atomic.Int64),
		Spooled: func() (int, error) { return 0, nil },
		TagPane: func(tmuxPane, id string) (string, error) {
			t.Errorf("tagged %s: every pane here is tagged", tmuxPane)
			return id, nil
		},
		Logf: func(format string, args ...any) { _, _ = fmt.Fprintf(f.logs, format+"\n", args...) },
	}
	return f
}

// serve sends a request with ev as its evidence through the edge to h.
func (f *edgeFixture) serve(h http.Handler, ev caller.Evidence, method, path string, body any) *httptest.ResponseRecorder {
	var in io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		in = bytes.NewReader(b)
	}
	r := httptest.NewRequest(method, path, in)
	r = r.WithContext(caller.WithEvidence(r.Context(), ev))
	rec := httptest.NewRecorder()
	edge(f.d, h).ServeHTTP(rec, r)
	return rec
}

// actorOf is who the edge decided ev's caller is, as a handler sees it.
func (f *edgeFixture) actorOf(t *testing.T, ev caller.Evidence) actor.Actor {
	t.Helper()
	var got actor.Actor
	f.serve(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		a, ok := actor.From(r.Context())
		if !ok {
			t.Fatal("the handler's context has no actor")
		}
		got = a
	}), ev, http.MethodGet, "/v1/test", nil)
	return got
}

// A request with a token that matches gets its agent, its pane and task,
// and the scope of that task and its sub tasks, without ps or tmux.
func TestEveryHandlerSeesTheEdgesActor(t *testing.T) {
	f := newEdgeFixture(t)
	got := f.actorOf(t, caller.Evidence{Peer: caller.Peer{PID: 300}, Token: agentcaller.ClaimOf(f.token)})
	want := actor.Actor{Kind: actor.Agent, Task: "feat", TaskID: string(featID), Pane: string(featPane), AgentID: string(f.agent),
		Scope: actor.Scope{Tasks: []string{string(featID), string(featSubID)}, Worktrees: []string{}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("actor = %+v\nwant    %+v", got, want)
	}
	if *f.reads != 0 {
		t.Errorf("a matching token cost %d ps or tmux reads, want none", *f.reads)
	}
}

// The agent's id with another secret is an agent with no task: it may act
// on nothing.
func TestAStolenAgentIDWithoutItsSecretHasNoScope(t *testing.T) {
	f := newEdgeFixture(t)
	stolen, _, err := agentcaller.Issue(string(f.agent), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	got := f.actorOf(t, caller.Evidence{Peer: caller.Peer{PID: 103}, Token: agentcaller.ClaimOf(stolen), TmuxPane: "%1", TmuxSocket: tmuxSocket})
	if want := (actor.Actor{Kind: actor.Agent}); !reflect.DeepEqual(got, want) {
		t.Errorf("actor = %+v, want %+v", got, want)
	}
	if bytes.Contains(f.logs.Bytes(), []byte(stolen)) {
		t.Error("the log holds the token")
	}
}

// Wisp-AI-Agent only restricts: a process under no pane that sends it,
// with a pane hint, is an agent with no task, not the user in that pane.
func TestTheAIAgentHeaderOnlyRestricts(t *testing.T) {
	f := newEdgeFixture(t)
	got := f.actorOf(t, caller.Evidence{Peer: caller.Peer{PID: 300}, AIAgent: true, TmuxPane: "%1", TmuxSocket: tmuxSocket})
	if want := (actor.Actor{Kind: actor.Agent}); !reflect.DeepEqual(got, want) {
		t.Errorf("actor = %+v, want %+v", got, want)
	}
}

// A Claude above the caller in its pane makes it that pane's agent.
func TestAClaudeInTheCallersPaneMakesItThePanesAgent(t *testing.T) {
	f := newEdgeFixture(t)
	got := f.actorOf(t, caller.Evidence{Peer: caller.Peer{PID: 102}})
	if got.Kind != actor.Agent || got.TaskID != string(featID) || got.AgentID != string(f.agent) || !got.Scope.HasTask(string(featSubID)) {
		t.Errorf("actor = %+v, want feat's agent with feat-sub in its scope", got)
	}
}

// The edge decides only when a handler asks, and once however often it
// asks: a read that never authorizes reads neither ps nor tmux.
func TestTheEdgeDecidesOnlyWhenAsked(t *testing.T) {
	f := newEdgeFixture(t)
	ev := caller.Evidence{Peer: caller.Peer{PID: 103}, TmuxPane: "%1", TmuxSocket: tmuxSocket}
	f.serve(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}), ev, http.MethodGet, "/v1/test", nil)
	if *f.reads != 0 {
		t.Errorf("a handler that never asked cost %d reads, want none", *f.reads)
	}
	f.serve(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		for range 3 {
			actor.From(r.Context())
		}
	}), ev, http.MethodGet, "/v1/test", nil)
	if *f.reads != 2 {
		t.Errorf("three asks cost %d reads, want one ps and one list-panes", *f.reads)
	}
}

// Your pane hint counts only with the socket of wispd's own tmux server:
// a pane id means something only on its server, and a hint sent with no
// socket, or another server's, names no pane.
func TestAPaneHintCountsOnlyOnWispdsServer(t *testing.T) {
	f := newEdgeFixture(t)
	for _, c := range []struct {
		name, socket string
		want         actor.Actor
	}{
		{"wispd's server", tmuxSocket, actor.Actor{Kind: actor.User, Task: "feat", TaskID: string(featID), Pane: string(featPane)}},
		{"no socket", "", actor.Actor{Kind: actor.User}},
		{"another server", "/tmp/tmux-501/other", actor.Actor{Kind: actor.User}},
	} {
		got := f.actorOf(t, caller.Evidence{Peer: caller.Peer{PID: 300}, TmuxPane: "%1", TmuxSocket: c.socket})
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: actor = %+v, want %+v", c.name, got, c.want)
		}
	}
	// A server whose panes don't say their socket can't vouch for a hint.
	f.panes[0].Socket = ""
	if got := f.actorOf(t, caller.Evidence{Peer: caller.Peer{PID: 300}, TmuxPane: "%1", TmuxSocket: tmuxSocket}); got.Pane != "" {
		t.Errorf("a pane with no socket listed: actor = %+v, want no pane", got)
	}
}

// A request that came with no evidence is no one wispd can vouch for: an
// agent with no task.
func TestNoEvidenceIsAnAgentWithNoTask(t *testing.T) {
	f := newEdgeFixture(t)
	var got actor.Actor
	r := httptest.NewRequest(http.MethodGet, "/v1/test", nil)
	edge(f.d, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got, _ = actor.From(r.Context()) })).ServeHTTP(httptest.NewRecorder(), r)
	if want := (actor.Actor{Kind: actor.Agent}); !reflect.DeepEqual(got, want) {
		t.Errorf("actor = %+v, want %+v", got, want)
	}
}
