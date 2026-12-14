package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"wisp/apps/wispd/internal/caller"
	"wisp/lib/common/actor"
	agentcaller "wisp/lib/domain-agent/caller"
	"wisp/lib/gateway/claude"
	"wisp/lib/wire"
)

// The tests here replay hook payloads recorded from Claude Code
// (testdata/bang) through the routes wispd serves them on, and ask who a
// wisp command run in the agent's pane is (Decision 37, 7b-5 F16). No
// Claude runs: the fixture's pane %1 runs claude (pid 101), and pid 102,
// a wisp under it, is a command Claude ran: its Bash tool's, or one you
// typed with !. The process tree can't tell them apart; the calls in
// flight do.

// recorded is a payload of testdata/bang.
func recorded(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "bang", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// route is what the router (wisp _hook) does with a recorded PreToolUse
// or PostToolUse: it posts wispd the fields it reads (routerInput) from
// the agent's pane.
func (f *edgeFixture) route(t *testing.T, event, name string) {
	t.Helper()
	var in struct {
		Tool      string          `json:"tool_name"`
		Input     json.RawMessage `json:"tool_input,omitempty"`
		Cwd       string          `json:"cwd"`
		SessionID string          `json:"session_id,omitempty"`
		ToolUseID string          `json:"tool_use_id,omitempty"`
		AgentID   string          `json:"agent_id,omitempty"`
	}
	if err := json.Unmarshal(recorded(t, name), &in); err != nil {
		t.Fatal(err)
	}
	sent, _ := json.Marshal(in)
	routerAnswer(t, f.postRouter(map[string]any{"event": event, "cwd": in.Cwd, "input": json.RawMessage(sent)}))
}

// hookOf is what wisp hook claude <event> does with a recorded payload: it
// posts wispd the fields it reads (claude.Input) from the agent's pane.
func (f *edgeFixture) hookOf(t *testing.T, event, name string) {
	t.Helper()
	in, err := claude.ParseInput(bytes.NewReader(recorded(t, name)))
	if err != nil {
		t.Fatal(err)
	}
	in.Error = nil // wisp hook sends only StopFailure's
	b, _ := json.Marshal(in)
	hookAnswer(t, f.postHook(context.Background(), caller.Evidence{Peer: caller.Peer{PID: 103}, TmuxSocket: tmuxSocket, TmuxPane: "%1"},
		"claude", hookEnv(t, event, string(b)), nil))
}

// whoRuns is who the wisp command pid 102 is, with ev's token.
func (f *edgeFixture) whoRuns(t *testing.T, token string) string {
	t.Helper()
	ev := caller.Evidence{Peer: caller.Peer{PID: 102}}
	if token != "" {
		ev.Token = agentcaller.ClaimOf(token)
	}
	a := f.actorOf(t, ev)
	if a.Kind == actor.User && (a.Pane != string(featPane) || a.TaskID != string(featID) || a.Task != "feat") {
		t.Errorf("the user = %+v, want them in the agent's pane and task", a)
	}
	return a.Kind
}

func bangFixture(t *testing.T) *edgeFixture {
	t.Helper()
	f := newEdgeFixture(t)
	f.withHooks()
	return f
}

// A wisp command with no Bash call in flight, once wispd has seen the
// conversation's calls, is yours: you typed it with !.
func TestABangCommandIsTheUsers(t *testing.T) {
	f := bangFixture(t)
	f.route(t, "PreToolUse", "pre-tool-use")
	f.route(t, "PostToolUse", "post-tool-use")
	if got := f.whoRuns(t, ""); got != actor.User {
		t.Errorf("a ! command after the agent's call ended is %s's, want the user's", got)
	}
}

// While the agent's Bash call is in flight (its PreToolUse came, its
// PostToolUse hasn't), a wisp command under Claude is the agent's.
func TestAToolCallIsTheAgents(t *testing.T) {
	f := bangFixture(t)
	f.route(t, "PreToolUse", "pre-tool-use")
	if got := f.whoRuns(t, ""); got != actor.Agent {
		t.Errorf("a wisp command during the agent's call is %s's, want the agent's", got)
	}
}

// A call you approved at a permission prompt is yours.
func TestAnApprovedToolCallIsTheUsers(t *testing.T) {
	f := bangFixture(t)
	f.route(t, "PreToolUse", "pre-tool-use-parallel")
	f.hookOf(t, "PermissionRequest", "permission-request")
	if got := f.whoRuns(t, ""); got != actor.User {
		t.Errorf("a wisp command in a call you approved is %s's, want the user's", got)
	}
}

// Beside an approved call, one with no prompt keeps the agent. One prompt
// with two calls in flight approves neither: Claude's PermissionRequest
// doesn't say which it was for.
func TestAnUnapprovedParallelCallKeepsTheAgent(t *testing.T) {
	f := bangFixture(t)
	f.route(t, "PreToolUse", "pre-tool-use")
	f.route(t, "PreToolUse", "pre-tool-use-parallel")
	f.hookOf(t, "PermissionRequest", "permission-request")
	f.route(t, "PostToolUse", "post-tool-use-parallel")
	if got := f.whoRuns(t, ""); got != actor.Agent {
		t.Errorf("beside an unapproved parallel call, a wisp command is %s's, want the agent's", got)
	}
}

// A call that fails ends at PostToolUseFailure, which Claude sends in
// place of PostToolUse; one you interrupt with Esc too.
func TestAFailedCallEnds(t *testing.T) {
	for _, name := range []string{"post-tool-use-failure", "post-tool-use-interrupted"} {
		t.Run(name, func(t *testing.T) {
			f := bangFixture(t)
			f.route(t, "PreToolUse", "pre-tool-use")
			f.hookOf(t, "PostToolUseFailure", name)
			if got := f.whoRuns(t, ""); got != actor.User {
				t.Errorf("after the call failed, a ! command is %s's, want the user's", got)
			}
		})
	}
}

// A conversation that started a background Bash job stays the agent's
// until the conversation ends: the call's PostToolUse, as soon as the job
// starts, and the turn's Stop keep it. A new Claude in the pane starts
// with no mark.
func TestABackgroundCallKeepsTheConversationTheAgents(t *testing.T) {
	f := bangFixture(t)
	f.route(t, "PreToolUse", "pre-tool-use-background")
	f.route(t, "PostToolUse", "post-tool-use-background")
	f.hookOf(t, "PostToolUse", "post-tool-use-background")
	f.hookOf(t, "Stop", "stop")
	if got := f.whoRuns(t, ""); got != actor.Agent {
		t.Errorf("after a background job started, a wisp command is %s's, want the agent's", got)
	}
	f.hookOf(t, "SessionEnd", "session-end")
	f.hookOf(t, "SessionStart", "session-start")
	f.route(t, "PreToolUse", "pre-tool-use-d")
	f.route(t, "PostToolUse", "post-tool-use-d")
	if got := f.whoRuns(t, ""); got != actor.User {
		t.Errorf("in the next Claude, a ! command is %s's, want the user's", got)
	}
}

// An agent whose Bash calls wispd never heard stays the agent: its folder
// may load no router. A PostToolUse alone, which every Claude sends wisp
// hook, doesn't count as hearing one.
func TestAConversationWispdNeverHeardIsTheAgents(t *testing.T) {
	f := bangFixture(t)
	if got := f.whoRuns(t, ""); got != actor.Agent {
		t.Errorf("before any call, a wisp command is %s's, want the agent's", got)
	}
	f.hookOf(t, "PostToolUse", "post-tool-use")
	if got := f.whoRuns(t, ""); got != actor.Agent {
		t.Errorf("after a PostToolUse alone, a wisp command is %s's, want the agent's", got)
	}
}

// A ! command's shell inherits WISP_AGENT: with the agent's token, it is
// still yours when no call is in flight.
func TestABangCommandWithTheTokenIsTheUsers(t *testing.T) {
	f := bangFixture(t)
	f.route(t, "PreToolUse", "pre-tool-use")
	if got := f.whoRuns(t, f.token); got != actor.Agent {
		t.Errorf("with the token, during the agent's call, a wisp command is %s's, want the agent's", got)
	}
	f.route(t, "PostToolUse", "post-tool-use")
	if got := f.whoRuns(t, f.token); got != actor.User {
		t.Errorf("with the token, a ! command is %s's, want the user's", got)
	}
}

// Stop ends the calls whose end wispd missed: the turn is over.
func TestStopEndsACallWhoseEndWasMissed(t *testing.T) {
	f := bangFixture(t)
	f.route(t, "PreToolUse", "pre-tool-use")
	f.hookOf(t, "Stop", "stop")
	if got := f.whoRuns(t, ""); got != actor.User {
		t.Errorf("after Stop, a ! command is %s's, want the user's", got)
	}
}

// Only a Bash call of a wisp pane on wispd's own tmux server is heard:
// another tool's, or one from a pane of another server (whose id names
// another pane here), begins nothing. A Bash call whose naming fields
// aren't what Claude sends is refused, so the router asks you.
func TestTheRouterHearsOnlyBashCallsOfItsOwnServer(t *testing.T) {
	f := bangFixture(t)
	read, _ := json.Marshal(map[string]any{"tool_name": "Read", "cwd": "/t/feat", "session_id": "C", "tool_use_id": "toolu_01R",
		"tool_input": map[string]any{"file_path": "/t/feat/a"}})
	routerAnswer(t, f.postRouter(map[string]any{"event": "PreToolUse", "cwd": "/t/feat", "input": json.RawMessage(read)}))
	var in json.RawMessage = recorded(t, "pre-tool-use")
	elsewhere := caller.Evidence{Peer: caller.Peer{PID: 102}, TmuxSocket: "/tmp/tmux-501/other", TmuxPane: "%1"}
	routerAnswer(t, f.serve(http.HandlerFunc(f.d.router), elsewhere, http.MethodPost, wire.PathRouter,
		map[string]any{"event": "PreToolUse", "cwd": "/t/feat", "input": in}))
	f.route(t, "PostToolUse", "post-tool-use-d") // a call that never began
	if got := f.whoRuns(t, ""); got != actor.Agent {
		t.Errorf("after only another tool's call and another server's, a wisp command is %s's, want the agent's", got)
	}
	bad, _ := json.Marshal(map[string]any{"tool_name": "Bash", "cwd": "/t/feat", "tool_use_id": 7, "tool_input": map[string]any{"command": "ls"}})
	if rec := f.postRouter(map[string]any{"event": "PreToolUse", "cwd": "/t/feat", "input": json.RawMessage(bad)}); rec.Code != http.StatusBadRequest {
		t.Errorf("a Bash call with a tool_use_id that isn't a string: %d %s, want 400", rec.Code, rec.Body)
	}
}

// A Bash call from a pane wispd can't read fails the router's call, so
// the router asks you and spools it: the call would otherwise run unheard,
// and the agent's commands in it pass for yours. Another tool's call is
// answered as before.
func TestABashCallFromAPaneWispdCantReadFails(t *testing.T) {
	f := bangFixture(t)
	f.route(t, "PreToolUse", "pre-tool-use")
	f.route(t, "PostToolUse", "post-tool-use")
	unread := caller.Evidence{Peer: caller.Peer{PID: 102}, TmuxSocket: tmuxSocket, TmuxPane: "%9"}
	var in json.RawMessage = recorded(t, "pre-tool-use-parallel")
	rec := f.serve(http.HandlerFunc(f.d.router), unread, http.MethodPost, wire.PathRouter,
		map[string]any{"event": "PreToolUse", "cwd": "/t/feat", "input": in})
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("a Bash call from a pane wispd can't read: %d %s, want 500", rec.Code, rec.Body)
	}
	read, _ := json.Marshal(map[string]any{"tool_name": "Read", "cwd": "/t/feat", "session_id": "C", "tool_use_id": "toolu_01R"})
	routerAnswer(t, f.serve(http.HandlerFunc(f.d.router), unread, http.MethodPost, wire.PathRouter,
		map[string]any{"event": "PreToolUse", "cwd": "/t/feat", "input": json.RawMessage(read)}))
}
