package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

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
	f.routeJSON(t, event, recorded(t, name))
}

// routeJSON is route with a call given whole.
func (f *edgeFixture) routeJSON(t *testing.T, event string, call []byte) {
	t.Helper()
	var in struct {
		Tool        string          `json:"tool_name"`
		Input       json.RawMessage `json:"tool_input,omitempty"`
		Response    json.RawMessage `json:"tool_response,omitempty"`
		Cwd         string          `json:"cwd"`
		SessionID   string          `json:"session_id,omitempty"`
		ToolUseID   string          `json:"tool_use_id,omitempty"`
		AgentID     string          `json:"agent_id,omitempty"`
		Fingerprint string          `json:"fingerprint,omitempty"`
		Background  bool            `json:"background,omitempty"`
	}
	if err := json.Unmarshal(call, &in); err != nil {
		t.Fatal(err)
	}
	in.Fingerprint, in.Background = claude.Fingerprint(in.Tool, in.Input), claude.Background(in.Tool, in.Input, in.Response)
	in.Response = nil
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

// hookJSON is hookOf with a payload given whole.
func (f *edgeFixture) hookJSON(t *testing.T, event string, payload []byte) {
	t.Helper()
	in, err := claude.ParseInput(bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	in.Error = nil
	b, _ := json.Marshal(in)
	hookAnswer(t, f.postHook(context.Background(), caller.Evidence{Peer: caller.Peer{PID: 103}, TmuxSocket: tmuxSocket, TmuxPane: "%1"},
		"claude", hookEnv(t, event, string(b)), nil))
}

// whoRuns is who the wisp command pid 102 is, with ev's token: a command
// Claude ran in a shell (pid 104).
func (f *edgeFixture) whoRuns(t *testing.T, token string) string {
	t.Helper()
	return f.whoIs(t, 102, token)
}

// whoIs is who the wisp command pid is, with ev's token.
func (f *edgeFixture) whoIs(t *testing.T, pid int, token string) string {
	t.Helper()
	ev := caller.Evidence{Peer: caller.Peer{PID: pid}}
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

// A call of a wisp pane on wispd's own tmux server is heard, whatever its
// tool; one from a pane of another server (whose id names another pane
// here) begins nothing. A call whose naming fields aren't what Claude
// sends is refused, so the router asks you and reports its failure.
func TestTheRouterHearsEveryToolsCallOfItsOwnServer(t *testing.T) {
	f := bangFixture(t)
	f.route(t, "PreToolUse", "pre-tool-use")
	f.route(t, "PostToolUse", "post-tool-use")
	var in json.RawMessage = recorded(t, "pre-tool-use-parallel")
	elsewhere := caller.Evidence{Peer: caller.Peer{PID: 102}, TmuxSocket: "/tmp/tmux-501/other", TmuxPane: "%1"}
	routerAnswer(t, f.serve(http.HandlerFunc(f.d.router), elsewhere, http.MethodPost, wire.PathRouter,
		map[string]any{"event": "PreToolUse", "cwd": "/t/feat", "input": in}))
	if got := f.whoRuns(t, ""); got != actor.User {
		t.Errorf("after another server's call, a ! command is %s's, want the user's", got)
	}
	bad, _ := json.Marshal(map[string]any{"tool_name": "Read", "cwd": "/t/feat", "tool_use_id": 7, "tool_input": map[string]any{"file_path": "a"}})
	if rec := f.postRouter(map[string]any{"event": "PreToolUse", "cwd": "/t/feat", "input": json.RawMessage(bad)}); rec.Code != http.StatusBadRequest {
		t.Errorf("a call with a tool_use_id that isn't a string: %d %s, want 400", rec.Code, rec.Body)
	}
	noID, _ := json.Marshal(map[string]any{"tool_name": "Read", "cwd": "/t/feat", "session_id": "C", "tool_input": map[string]any{"file_path": "a"}})
	if rec := f.postRouter(map[string]any{"event": "PreToolUse", "cwd": "/t/feat", "input": json.RawMessage(noID)}); rec.Code != http.StatusBadRequest {
		t.Errorf("a PreToolUse with no tool_use_id: %d %s, want 400", rec.Code, rec.Body)
	}
}

// A call of any tool in flight keeps the agent: a Read, an MCP tool's, a
// subagent's (7b.40 ruling (b)). Its end lets a ! command be yours.
func TestACallOfAnyToolKeepsTheAgent(t *testing.T) {
	for _, tool := range []string{"Read", "mcp__db__query", "Agent", "PowerShell"} {
		t.Run(tool, func(t *testing.T) {
			f := bangFixture(t)
			call := func(event string) []byte {
				b, _ := json.Marshal(map[string]any{"tool_name": tool, "cwd": "/t/feat", "session_id": "C", "tool_use_id": "toolu_01T",
					"tool_input": map[string]any{"x": "y"}})
				return b
			}
			f.route(t, "PreToolUse", "pre-tool-use")
			f.route(t, "PostToolUse", "post-tool-use")
			f.routeJSON(t, "PreToolUse", call("PreToolUse"))
			if got := f.whoRuns(t, f.token); got != actor.Agent {
				t.Errorf("during a %s call, a wisp command is %s's, want the agent's", tool, got)
			}
			f.routeJSON(t, "PostToolUse", call("PostToolUse"))
			if got := f.whoRuns(t, f.token); got != actor.User {
				t.Errorf("after the %s call ended, a ! command is %s's, want the user's", tool, got)
			}
		})
	}
}

// A call you moved to the background with Ctrl+B ends at once, but its
// job runs on: a PostToolUse whose result names a background task marks
// the conversation as a background call's, through the router or wisp
// hook, and one with no PreToolUse heard still does (7b.40 ruling (c)).
func TestACallMovedToTheBackgroundKeepsTheAgent(t *testing.T) {
	post := func(id string) []byte {
		b, _ := json.Marshal(map[string]any{"tool_name": "Bash", "cwd": "/t/feat", "session_id": "C", "tool_use_id": id,
			"tool_input": map[string]any{"command": "npm run dev"}, "tool_response": map[string]any{"stdout": "", "backgroundTaskId": "b1"}})
		return b
	}
	t.Run("router", func(t *testing.T) {
		f := bangFixture(t)
		f.route(t, "PreToolUse", "pre-tool-use")
		f.routeJSON(t, "PostToolUse", post("toolu_01A"))
		f.hookOf(t, "Stop", "stop")
		if got := f.whoRuns(t, ""); got != actor.Agent {
			t.Errorf("after a call went to the background, a wisp command is %s's, want the agent's", got)
		}
	})
	t.Run("wisp hook, no PreToolUse heard", func(t *testing.T) {
		f := bangFixture(t)
		f.route(t, "PreToolUse", "pre-tool-use-parallel")
		f.route(t, "PostToolUse", "post-tool-use-parallel")
		f.hookJSON(t, "PostToolUse", post("toolu_01Z"))
		if got := f.whoRuns(t, ""); got != actor.Agent {
			t.Errorf("after a call went to the background, a wisp command is %s's, want the agent's", got)
		}
	})
}

// A Monitor's command runs on after its call: a Monitor marks the
// conversation as a background call's (7b.40 ruling (c)).
func TestAMonitorKeepsTheAgent(t *testing.T) {
	f := bangFixture(t)
	mon := func(event string) []byte {
		b, _ := json.Marshal(map[string]any{"tool_name": "Monitor", "cwd": "/t/feat", "session_id": "C", "tool_use_id": "toolu_01M",
			"tool_input": map[string]any{"command": "tail -f log", "description": "watch the log"}})
		return b
	}
	f.route(t, "PreToolUse", "pre-tool-use")
	f.route(t, "PostToolUse", "post-tool-use")
	f.routeJSON(t, "PreToolUse", mon("PreToolUse"))
	f.routeJSON(t, "PostToolUse", mon("PostToolUse"))
	f.hookOf(t, "Stop", "stop")
	if got := f.whoRuns(t, ""); got != actor.Agent {
		t.Errorf("after a Monitor, a wisp command is %s's, want the agent's", got)
	}
}

// One prompt with two calls of different commands in flight approves the
// call whose command it shows, and only it (7b.40 ruling (e)): the other
// keeps the agent until it ends.
func TestOnePromptApprovesOnlyItsOwnCall(t *testing.T) {
	f := bangFixture(t)
	f.route(t, "PreToolUse", "pre-tool-use")          // make test
	f.route(t, "PreToolUse", "pre-tool-use-parallel") // git push
	f.hookOf(t, "PermissionRequest", "permission-request")
	if got := f.whoRuns(t, ""); got != actor.Agent {
		t.Errorf("beside the call the prompt wasn't for, a wisp command is %s's, want the agent's", got)
	}
	f.route(t, "PostToolUse", "post-tool-use")
	if got := f.whoRuns(t, ""); got != actor.User {
		t.Errorf("with only the approved call in flight, a wisp command is %s's, want the user's", got)
	}
}

// A prompt for a call wispd didn't hear approves no other: its command is
// another's.
func TestAPromptForACallNotHeardApprovesNone(t *testing.T) {
	f := bangFixture(t)
	f.route(t, "PreToolUse", "pre-tool-use") // make test; the git push wasn't heard
	f.hookOf(t, "PermissionRequest", "permission-request")
	if got := f.whoRuns(t, ""); got != actor.Agent {
		t.Errorf("after another call's prompt, a wisp command is %s's, want the agent's", got)
	}
}

// While the spool holds an envelope wispd hasn't applied, or wispd is
// still recording a router call, a caller in the agent's tree is the
// agent (7b.40 ruling (d)).
func TestUnappliedHooksKeepTheAgent(t *testing.T) {
	f := bangFixture(t)
	f.route(t, "PreToolUse", "pre-tool-use")
	f.route(t, "PostToolUse", "post-tool-use")
	f.d.Spooled = func() (int, error) { return 1, nil }
	if got := f.whoRuns(t, ""); got != actor.Agent {
		t.Errorf("with a spooled hook unapplied, a wisp command is %s's, want the agent's", got)
	}
	f.d.Spooled = func() (int, error) { return 0, nil }
	f.d.Routing.Add(1)
	if got := f.whoRuns(t, ""); got != actor.Agent {
		t.Errorf("while a router call is recorded, a wisp command is %s's, want the agent's", got)
	}
	f.d.Routing.Add(-1)
	f.d.Spooled = nil
	if got := f.whoRuns(t, ""); got != actor.Agent {
		t.Errorf("with no spool to read, a wisp command is %s's, want the agent's", got)
	}
}

// A job the agent's call left behind (nohup sh -c 'sleep 2; wisp ...' &)
// is handed to launchd when the call's shell exits, and keeps the token:
// it is the agent's once the call has ended (C1, 7b.40 ruling (a)).
func TestAJobLeftBehindWithTheTokenIsTheAgents(t *testing.T) {
	f := bangFixture(t)
	f.route(t, "PreToolUse", "pre-tool-use")
	f.route(t, "PostToolUse", "post-tool-use")
	if got := f.whoIs(t, 300, f.token); got != actor.Agent {
		t.Errorf("a job left behind with the token is %s's, want the agent's", got)
	}
}

// A shell that started before the agent's last call ended is one a call
// ran, which lived on: its wisp command is the agent's.
func TestAShellThatOutlivedItsCallIsTheAgents(t *testing.T) {
	f := bangFixture(t)
	f.d.StartOf = func(int) (time.Time, error) { return time.Now().Add(-time.Hour).Truncate(time.Second), nil }
	f.route(t, "PreToolUse", "pre-tool-use")
	f.route(t, "PostToolUse", "post-tool-use")
	if got := f.whoRuns(t, f.token); got != actor.Agent {
		t.Errorf("a shell older than the call's end is %s's, want the agent's", got)
	}
}

// A router failure on a PreToolUse (it asked you, and recorded nothing)
// leaves wispd unsure it heard every call: the agent's until its Stop.
func TestARouterFailureKeepsTheAgentUntilItsStop(t *testing.T) {
	f := bangFixture(t)
	f.route(t, "PreToolUse", "pre-tool-use")
	f.route(t, "PostToolUse", "post-tool-use")
	b, _ := json.Marshal(wire.RouterFailed{Event: "PreToolUse", Error: "the call isn't JSON (12 bytes)", Cwd: "/t/feat"})
	hookAnswer(t, f.postHook(context.Background(), caller.Evidence{Peer: caller.Peer{PID: 103}, TmuxSocket: tmuxSocket, TmuxPane: "%1"},
		wire.HarnessRouter, hookEnvOf(t, wire.HarnessRouter, wire.EventRouterError, string(b)), nil))
	if got := f.whoRuns(t, ""); got != actor.Agent {
		t.Errorf("after the router failed, a wisp command is %s's, want the agent's", got)
	}
	f.hookOf(t, "Stop", "stop")
	if got := f.whoRuns(t, ""); got != actor.User {
		t.Errorf("after the turn's Stop, a ! command is %s's, want the user's", got)
	}
}

// A wispd with no hooks wired records no call, so it answers no router
// call: the router asks you (M2).
func TestARouterCallWispdCantRecordFails(t *testing.T) {
	f := newEdgeFixture(t)
	var in json.RawMessage = recorded(t, "pre-tool-use")
	if rec := f.postRouter(map[string]any{"event": "PreToolUse", "cwd": "/t/feat", "input": in}); rec.Code != http.StatusInternalServerError {
		t.Errorf("a router call with no hooks wired: %d %s, want 500", rec.Code, rec.Body)
	}
}

// A call from a pane wispd can't read fails the router's call, whatever
// its tool, so the router asks you and reports its failure. The call runs
// unrecorded, so every open agent is unsure until its turn ends: a !
// command is the agent's until its Stop, though tmux reads the pane again
// (7b.40 N1).
func TestACallFromAPaneWispdCantReadFails(t *testing.T) {
	f := bangFixture(t)
	f.route(t, "PreToolUse", "pre-tool-use")
	f.route(t, "PostToolUse", "post-tool-use")
	unread := caller.Evidence{Peer: caller.Peer{PID: 102}, TmuxSocket: tmuxSocket, TmuxPane: "%9"}
	var in json.RawMessage = recorded(t, "pre-tool-use-parallel")
	read, _ := json.Marshal(map[string]any{"tool_name": "Read", "cwd": "/t/feat", "session_id": "C", "tool_use_id": "toolu_01R"})
	for _, call := range []json.RawMessage{in, read} {
		rec := f.serve(http.HandlerFunc(f.d.router), unread, http.MethodPost, wire.PathRouter,
			map[string]any{"event": "PreToolUse", "cwd": "/t/feat", "input": call})
		if rec.Code != http.StatusInternalServerError {
			t.Errorf("a call from a pane wispd can't read: %d %s, want 500", rec.Code, rec.Body)
		}
	}
	if got := f.whoRuns(t, ""); got != actor.Agent {
		t.Errorf("after a call wispd couldn't tie to an agent, a wisp command is %s's, want the agent's", got)
	}
	f.hookOf(t, "Stop", "stop")
	if got := f.whoRuns(t, ""); got != actor.User {
		t.Errorf("after the turn's Stop, a ! command is %s's, want the user's", got)
	}
}

// withField is a recorded payload with one more field.
func withField(t *testing.T, name, key, value string) []byte {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(recorded(t, name), &m); err != nil {
		t.Fatal(err)
	}
	m[key] = value
	b, _ := json.Marshal(m)
	return b
}

// A main session started with --agent carries an agent_type, as a
// subagent's hooks do, but no agent_id: it is a Claude like any other. Its
// SessionEnd quits, taking its calls and its background mark with it, and
// the next Claude's SessionStart starts afresh (fix round 1 M4).
func TestAMainSessionStartedWithAnAgentIsAClaudeLikeAny(t *testing.T) {
	f := bangFixture(t)
	f.route(t, "PreToolUse", "pre-tool-use-background")
	f.route(t, "PostToolUse", "post-tool-use-background")
	f.hookJSON(t, "SessionEnd", withField(t, "session-end", "agent_type", "reviewer"))
	f.hookJSON(t, "SessionStart", withField(t, "session-start", "agent_type", "reviewer"))
	f.route(t, "PreToolUse", "pre-tool-use-d")
	f.route(t, "PostToolUse", "post-tool-use-d")
	if got := f.whoRuns(t, ""); got != actor.User {
		t.Errorf("in the next Claude, started with --agent, a ! command is %s's, want the user's", got)
	}
}
