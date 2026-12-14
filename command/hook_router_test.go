package command

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	"wisp/lib/client"
	"wisp/lib/domain-repo/permissions"
	taskconfig "wisp/lib/domain-task/config"
	"wisp/lib/gateway/claude"
	"wisp/lib/gateway/tmux"
	"wisp/lib/wire"
)

func TestARepoHookRunsInItsRepoWithItsProjectDir(t *testing.T) {
	dir := t.TempDir()
	exit, out, errOut := runRepoHook(`echo "$CLAUDE_PROJECT_DIR"; pwd; cat; echo oops >&2; exit 2`, nil, dir, []byte("the input"), time.Minute)
	if exit != 2 {
		t.Errorf("exit = %d, want 2", exit)
	}
	real, _ := filepath.EvalSymlinks(dir)
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) != 3 || lines[0] != dir || (lines[1] != dir && lines[1] != real) || lines[2] != "the input" {
		t.Errorf("stdout = %q, want the repo folder twice, then the input", out)
	}
	if strings.TrimSpace(string(errOut)) != "oops" {
		t.Errorf("stderr = %q", errOut)
	}
}

func TestARepoHookIsStoppedAtItsTimeout(t *testing.T) {
	start := time.Now()
	// The child keeps the output open: stopping sh alone would wait for it.
	exit, _, errOut := runRepoHook("sleep 30 & sleep 30", nil, t.TempDir(), nil, 200*time.Millisecond)
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("took %v, want it stopped at its timeout", took)
	}
	if exit == 0 || exit == 2 {
		t.Errorf("exit = %d, want a failure that neither passes nor blocks", exit)
	}
	if !strings.Contains(string(errOut), "timed out") {
		t.Errorf("stderr = %q, want it to say it timed out", errOut)
	}
}

// stubWispd stands in for wispd: it answers POST /v1/router from task's
// repos as wispd does (permissions.Route), or with status when that is
// set, and takes the router's envelopes at POST /v1/hooks/router, with
// hookStatus when that is set. It records what it was sent.
type stubWispd struct {
	t          *testing.T
	task       string
	repos      []permissions.RepoDir
	status     int
	hookStatus int
	onHook     func() // called as an envelope arrives

	mu     sync.Mutex
	calls  []wire.RouterCall
	posted []wire.HookEnvelope
}

func (s *stubWispd) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch r.URL.Path {
	case wire.PathRouter:
		var c wire.RouterCall
		if err := json.NewDecoder(r.Body).Decode(&c); err != nil {
			s.t.Errorf("the router's call: %v", err)
		}
		s.calls = append(s.calls, c)
		if s.status != 0 {
			replying(s.status, wire.Error{Code: wire.CodeInternal, Message: "no"}).ServeHTTP(w, r)
			return
		}
		ans := wire.RouterAnswer{Task: s.task}
		for _, rp := range permissions.Route(c.Event, c.Input, s.repos, permissions.ReadSettings) {
			ans.Repos = append(ans.Repos, wire.NewRouterRepo(rp.Name, rp.Dir, rp.Hooks, rp.Error, rp.Decision, rp.Rule))
		}
		replying(http.StatusOK, ans).ServeHTTP(w, r)
	case wire.PathHooks + wire.HarnessRouter:
		var e wire.HookEnvelope
		if err := json.NewDecoder(r.Body).Decode(&e); err != nil {
			s.t.Errorf("the router's envelope: %v", err)
		}
		s.posted = append(s.posted, e)
		if s.onHook != nil {
			s.onHook()
		}
		status := http.StatusOK
		if s.hookStatus != 0 {
			status = s.hookStatus
		}
		replying(status, wire.HookAnswer{}).ServeHTTP(w, r)
	default:
		s.t.Errorf("the router asked %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}
}

func (s *stubWispd) sent() ([]wire.RouterCall, []wire.HookEnvelope) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]wire.RouterCall(nil), s.calls...), append([]wire.HookEnvelope(nil), s.posted...)
}

// routerTest is _hook's world in a unit test: newHookTest's, with h as
// wispd (none when nil), the router waiting budget for it and running
// repo hooks for real. It is never in tmux.
func routerTest(t *testing.T, h http.Handler, budget time.Duration) (*hookTest, hookRouterDeps) {
	t.Helper()
	ht := newHookTest(t, h, time.Second)
	return ht, hookRouterDeps{reach: ht.reach, budget: budget, run: runRepoHook,
		pane: func(target string) (tmux.Pane, error) {
			t.Errorf("read tmux pane %s outside tmux", target)
			return tmux.Pane{}, nil
		}}
}

// runRouter runs _hook event with in on stdin.
func runRouter(d hookRouterDeps, event string, in []byte) (exit int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	exit = hookRouter([]string{event}, bytes.NewReader(in), &out, &errOut, d)
	return exit, out.String(), errOut.String()
}

// backendWithSettings is a worktree folder whose settings are settings.
func backendWithSettings(t *testing.T, settings string) string {
	t.Helper()
	backend := t.TempDir()
	if err := os.MkdirAll(filepath.Join(backend, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(backend, ".claude", "settings.json"), []byte(settings), 0o644); err != nil {
		t.Fatal(err)
	}
	return backend
}

func payloadOf(t *testing.T, e wire.HookEnvelope, v any) {
	t.Helper()
	if err := json.Unmarshal(e.Payload, v); err != nil {
		t.Fatalf("the envelope's payload %s: %v", e.Payload, err)
	}
}

func hookLogText(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(stateLog("hook.log"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(b)
}

// A call no repo can be about is still sent to wispd, which keeps every
// tool's calls in flight (7b.40 ruling (b)), with what names it and of its
// input only its timeout; wispd answers no repo, so it runs no hook and
// says nothing. Another event, or input that isn't JSON for an event
// other than PreToolUse (which is the router's own error), isn't sent.
func TestTheRouterSendsWispdEveryToolsCall(t *testing.T) {
	stub := &stubWispd{t: t}
	_, d := routerTest(t, stub, time.Second)
	for event, in := range map[string]string{
		"PreToolUse":       `{"tool_name": "mcp__linear__save_issue", "tool_use_id": "U1", "session_id": "S", "cwd": "/tasks/feat/backend", "tool_input": {"title": "a secret"}}`,
		"PostToolUse":      `{"tool_name": "WebFetch", "tool_use_id": "U2", "session_id": "S", "cwd": "/tasks/feat/backend", "tool_input": {"url": "a secret"}, "tool_response": "a secret"}`,
		"UserPromptSubmit": `{"prompt": "hi", "cwd": "/tasks/feat/backend"}`,
		"Stop":             `not json`,
	} {
		if exit, out, errOut := runRouter(d, event, []byte(in)); exit != 0 || out != "" || errOut != "" {
			t.Errorf("%s: exit %d, stdout %q, stderr %q; want 0 and nothing", event, exit, out, errOut)
		}
	}
	calls, _ := stub.sent()
	if len(calls) != 2 {
		t.Fatalf("asked wispd %+v, want the two tool calls", calls)
	}
	for _, c := range calls {
		if strings.Contains(string(c.Input), "secret") {
			t.Errorf("sent wispd %s, which holds the input of a call no repo can be about", c.Input)
		}
		var sent wire.RouterToolCall
		if err := json.Unmarshal(c.Input, &sent); err != nil || sent.ToolUseID == "" || sent.Fingerprint == "" {
			t.Errorf("sent wispd %s, want what names the call and its fingerprint", c.Input)
		}
	}
}

// _hook sends wispd only what it decides by: the event, the folder, and
// the call's tool, its input and its folder, and what names the call for
// the calls in flight (Decision 37, F16, the 7b.40 ruling): its
// conversation, its tool_use_id, from a subagent the subagent, its
// fingerprint, and whether its job runs on. Never Claude's raw input,
// which holds the transcript and, after the call, its result.
func TestTheRouterSendsWispdOnlyWhatItDecidesBy(t *testing.T) {
	for _, c := range []struct{ name, more string }{
		{name: "the conversation"},
		{name: "a subagent", more: `, "agent_id": "sub-1", "agent_type": "Explore"`},
	} {
		t.Run(c.name, func(t *testing.T) {
			stub := &stubWispd{t: t}
			_, d := routerTest(t, stub, time.Second)
			in := `{"session_id": "S", "transcript_path": "/t.jsonl", "hook_event_name": "PostToolUse", "tool_name": "Bash",
				"tool_use_id": "U", "cwd": "/tasks/feat", "tool_input": {"command": "make", "timeout": 5}, "tool_response": {"stdout": "a secret"}` + c.more + `}`
			if exit, _, _ := runRouter(d, "PostToolUse", []byte(in)); exit != 0 {
				t.Errorf("exit %d, want 0", exit)
			}
			calls, _ := stub.sent()
			if len(calls) != 1 || calls[0].Event != "PostToolUse" || calls[0].Cwd != "/tasks/feat" {
				t.Fatalf("asked wispd %+v, want PostToolUse from /tasks/feat", calls)
			}
			var sent map[string]any
			if err := json.Unmarshal(calls[0].Input, &sent); err != nil {
				t.Fatal(err)
			}
			want := map[string]any{"tool_name": "Bash", "cwd": "/tasks/feat", "tool_input": map[string]any{"command": "make", "timeout": float64(5)},
				"session_id": "S", "tool_use_id": "U", "fingerprint": claude.Fingerprint("Bash", json.RawMessage(`{"command": "make", "timeout": 5}`))}
			if c.more != "" {
				want["agent_id"] = "sub-1"
			}
			if !reflect.DeepEqual(sent, want) {
				t.Errorf("sent wispd %v, want %v", sent, want)
			}
		})
	}
}

// A PostToolUse whose result names a background task (a call moved to
// the background with Ctrl+B) is sent as a background call, without its
// result.
func TestTheRouterSendsACallMovedToTheBackground(t *testing.T) {
	stub := &stubWispd{t: t}
	_, d := routerTest(t, stub, time.Second)
	in := `{"session_id": "S", "tool_name": "Bash", "tool_use_id": "U", "cwd": "/tasks/feat", "tool_input": {"command": "npm run dev"},
		"tool_response": {"stdout": "a secret", "backgroundTaskId": "b1"}}`
	if exit, _, _ := runRouter(d, "PostToolUse", []byte(in)); exit != 0 {
		t.Errorf("exit %d, want 0", exit)
	}
	calls, _ := stub.sent()
	var sent wire.RouterToolCall
	if len(calls) != 1 || json.Unmarshal(calls[0].Input, &sent) != nil || !sent.Background || strings.Contains(string(calls[0].Input), "secret") {
		t.Errorf("sent wispd %+v, want the call as a background one, without its result", calls)
	}
}

// A call wispd failed (5xx: it is up, and couldn't record the call) is
// the router's failure, not a miss, whatever the tool: PreToolUse asks
// you, nothing is spooled or kicked, and the failure is posted as
// router_error, which marks the agents unsure (N1).
func TestACallWispdFailedAsksAndIsReported(t *testing.T) {
	stub := &stubWispd{t: t, status: http.StatusInternalServerError}
	ht, d := routerTest(t, stub, time.Second)
	in := `{"session_id": "S", "tool_name": "Read", "tool_use_id": "U", "cwd": "/tasks/feat", "tool_input": {"file_path": "/tasks/feat/a"}}`
	if exit, out, _ := runRouter(d, "PreToolUse", []byte(in)); exit != 0 || out != askJSON {
		t.Errorf("exit %d, stdout %q; want 0 and %s", exit, out, askJSON)
	}
	_, posted := stub.sent()
	var failed wire.RouterFailed
	if len(posted) != 1 || posted[0].Event != wire.EventRouterError || json.Unmarshal(posted[0].Payload, &failed) != nil || failed.Event != "PreToolUse" {
		t.Errorf("posted %+v, want the PreToolUse's router_error", posted)
	}
	if n := len(ht.spooled()); n != 0 || ht.kicks != 0 {
		t.Errorf("spooled %d, kicked %d; want neither", n, ht.kicks)
	}
}

// A call outside any task goes through: wispd answers no repo.
func TestTheRouterLetsACallThroughWhenWispdFindsNoTask(t *testing.T) {
	stub := &stubWispd{t: t}
	_, d := routerTest(t, stub, time.Second)
	in := `{"tool_name": "Edit", "cwd": "/somewhere", "tool_input": {"file_path": "/somewhere/a"}}`
	if exit, out, errOut := runRouter(d, "PreToolUse", []byte(in)); exit != 0 || out != "" || errOut != "" {
		t.Errorf("exit %d, stdout %q, stderr %q; want 0 and nothing", exit, out, errOut)
	}
	if _, posted := stub.sent(); len(posted) != 0 {
		t.Errorf("posted %+v, want nothing", posted)
	}
}

// askJSON is what PreToolUse answers when wispd doesn't answer (Decision 22).
const askJSON = `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"ask","permissionDecisionReason":"wisp couldn't reach wispd; asking you"}}`

// When wispd gives no answer, PreToolUse asks you: it never allows, since
// no repo's rules were read. A miss (down, past the router's budget, or a
// wispd without the route or of another API) spools the call and kicks
// launchd; a refusal (any other 4xx) or an answer this build can't read
// doesn't, since wispd is up. A failure (5xx) is the router's own, which
// it reports: here wispd fails that post too, so the router_error is
// what is spooled (7b.40 N1). Each is logged without the call's input
// (F10, F16: the budget is pinned by a listener that never answers, not by
// a clock).
func TestTheRouterAsksWhenWispdMissesTheCall(t *testing.T) {
	unreadable := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(wire.HeaderAPI, strconv.Itoa(wire.API))
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"repos": "not a list"}`)
	})
	for _, c := range []struct {
		name    string
		h       http.Handler
		paths   func(t *testing.T) client.Paths
		refused bool   // wispd is up: no kick
		spools  string // the event spooled, when not the call's
	}{
		{name: "wispd down"},
		{name: "404", h: replying(http.StatusNotFound, wire.Error{Code: wire.CodeNotFound, Message: "no route"})},
		{name: "426", h: replying(http.StatusUpgradeRequired, wire.Error{Code: wire.CodeAPIMismatch, Message: "api"})},
		{name: "500", h: replying(http.StatusInternalServerError, wire.Error{Code: wire.CodeInternal, Message: "database is locked"}), spools: wire.EventRouterError},
		{name: "never answers", paths: neverAnswering},
		{name: "400", h: replying(http.StatusBadRequest, wire.Error{Code: "usage", Message: "the request's body isn't a router call"}), refused: true},
		{name: "413", h: replying(http.StatusRequestEntityTooLarge, wire.Error{Code: "usage", Message: "too large"}), refused: true},
		{name: "an answer this build can't read", h: unreadable, refused: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			ht, d := routerTest(t, c.h, client.RouterBudget)
			if c.paths != nil {
				d.reach.paths = c.paths(t)
				ht.reach.paths = d.reach.paths // where it spools
			}
			ran := false
			d.run = func(string, []string, string, []byte, time.Duration) (int, []byte, []byte) {
				ran = true
				return 0, nil, nil
			}
			in := `{"tool_name": "Bash", "cwd": "/tasks/feat/backend", "tool_input": {"command": "cat the-secret-file"}}`
			exit, out, errOut := runRouter(d, "PreToolUse", []byte(in))
			if exit != 0 || out != askJSON || errOut != "" {
				t.Errorf("exit %d, stdout %q, stderr %q; want 0 and %s", exit, out, errOut, askJSON)
			}
			if ran {
				t.Error("ran a repo hook without wispd's answer")
			}
			if wantKicks := map[bool]int{false: 1, true: 0}[c.refused]; ht.kicks != wantKicks {
				t.Errorf("kicks = %d, want %d", ht.kicks, wantKicks)
			}
			// A miss spools the call, for the calls in flight (F16); a
			// refusal is wispd's, which is up.
			ids := ht.spooled()
			if got, want := len(ids), map[bool]int{false: 1, true: 0}[c.refused]; got != want {
				t.Errorf("spooled %d envelopes, want %d", got, want)
			}
			if want := map[bool]string{true: c.spools, false: "PreToolUse"}[c.spools != ""]; len(ids) == 1 && !c.refused {
				b, err := os.ReadFile(filepath.Join(ht.reach.paths.Spool, "new", ids[0]+".json"))
				var e wire.HookEnvelope
				if err != nil || json.Unmarshal(b, &e) != nil || e.Event != want {
					t.Errorf("spooled %s (%v), want a %s envelope", b, err, want)
				}
			}
			log := hookLogText(t)
			if !strings.Contains(log, "PreToolUse") || !strings.Contains(log, "wispd") {
				t.Errorf("hook.log = %q, want a line saying wispd missed PreToolUse", log)
			}
			if strings.Contains(log, "the-secret-file") {
				t.Errorf("hook.log = %q, holds the call's input", log)
			}
		})
	}
}

// When wispd misses a PostToolUse, the call is spooled for wispd, with only
// the fields it reads, and the repos' PostToolUse hooks don't run: their
// list is wispd's answer.
func TestPostToolUseIsSpooledWhenWispdMissesIt(t *testing.T) {
	ht, d := routerTest(t, nil, client.RouterBudget)
	d.run = func(command string, _ []string, _ string, _ []byte, _ time.Duration) (int, []byte, []byte) {
		t.Errorf("ran %s without wispd's answer", command)
		return 0, nil, nil
	}
	in := `{"session_id": "S", "transcript_path": "/t.jsonl", "tool_name": "Write", "tool_use_id": "U", "cwd": "/tasks/feat",
		"tool_input": {"file_path": "/tasks/feat/backend/a", "content": "a secret"}, "tool_response": {"filePath": "a secret too"}}`
	if exit, out, errOut := runRouter(d, "PostToolUse", []byte(in)); exit != 0 || out != "" || errOut != "" {
		t.Errorf("exit %d, stdout %q, stderr %q; want 0 and nothing", exit, out, errOut)
	}
	ids := ht.spooled()
	if len(ids) != 1 {
		t.Fatalf("spool/new holds %v, want one envelope", ids)
	}
	b, err := os.ReadFile(filepath.Join(ht.reach.paths.Spool, "new", ids[0]+".json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "secret") {
		t.Errorf("the spooled envelope holds the call's input or result:\n%s", b)
	}
	var e wire.HookEnvelope
	if err := json.Unmarshal(b, &e); err != nil {
		t.Fatal(err)
	}
	if e.Harness != wire.HarnessRouter || e.Event != "PostToolUse" {
		t.Errorf("spooled %s/%s, want router/PostToolUse", e.Harness, e.Event)
	}
	var p map[string]any
	payloadOf(t, e, &p)
	if want := map[string]any{"tool_name": "Write", "tool_use_id": "U", "session_id": "S", "cwd": "/tasks/feat", "tool_input": map[string]any{},
		"fingerprint": claude.Fingerprint("Write", json.RawMessage(`{"file_path": "/tasks/feat/backend/a", "content": "a secret"}`))}; !reflect.DeepEqual(p, want) {
		t.Errorf("payload = %v, want %v", p, want)
	}
	if ht.kicks != 1 {
		t.Errorf("kicks = %d, want 1", ht.kicks)
	}
}

// When wispd misses a PreToolUse, the router still asks you, and spools
// the call for wispd, which applies it before it serves (Decision 37,
// F16): with what names the call and how long it runs, never its command.
// A spooled call counts as approved only once a PermissionRequest for it
// comes: the router's ask isn't one.
func TestAPreToolUseWispdMissedIsSpooled(t *testing.T) {
	ht, d := routerTest(t, nil, client.RouterBudget)
	in := `{"session_id": "S", "transcript_path": "/t.jsonl", "tool_name": "Bash", "tool_use_id": "U", "cwd": "/tasks/feat",
		"agent_id": "sub-1", "tool_input": {"command": "cat a-secret", "description": "a secret too", "timeout": 5000, "run_in_background": true}}`
	if exit, out, _ := runRouter(d, "PreToolUse", []byte(in)); exit != 0 || out != askJSON {
		t.Errorf("exit %d, stdout %q; want 0 and %s", exit, out, askJSON)
	}
	ids := ht.spooled()
	if len(ids) != 1 {
		t.Fatalf("spool/new holds %v, want one envelope", ids)
	}
	b, err := os.ReadFile(filepath.Join(ht.reach.paths.Spool, "new", ids[0]+".json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "secret") {
		t.Errorf("the spooled envelope holds the call's command:\n%s", b)
	}
	var e wire.HookEnvelope
	if err := json.Unmarshal(b, &e); err != nil {
		t.Fatal(err)
	}
	if e.Harness != wire.HarnessRouter || e.Event != "PreToolUse" {
		t.Errorf("spooled %s/%s, want router/PreToolUse", e.Harness, e.Event)
	}
	var p map[string]any
	payloadOf(t, e, &p)
	want := map[string]any{"tool_name": "Bash", "tool_use_id": "U", "session_id": "S", "cwd": "/tasks/feat", "agent_id": "sub-1",
		"tool_input": map[string]any{"timeout": float64(5000)}, "background": true,
		"fingerprint": claude.Fingerprint("Bash", json.RawMessage(`{"command": "cat a-secret", "description": "a secret too", "timeout": 5000, "run_in_background": true}`))}
	if !reflect.DeepEqual(p, want) {
		t.Errorf("payload = %v, want %v", p, want)
	}
	if ht.kicks != 1 {
		t.Errorf("kicks = %d, want 1", ht.kicks)
	}
}

// When wispd misses a PreToolUse no repo can be about, the call goes
// through, as before, and is spooled for wispd's calls in flight. When it
// can't be spooled either, the router asks you: wispd would never hear
// the call.
func TestACallNoRepoCanBeAboutIsSpooledWhenWispdMissesIt(t *testing.T) {
	ht, d := routerTest(t, nil, client.RouterBudget)
	in := `{"session_id": "S", "tool_name": "mcp__db__query", "tool_use_id": "U", "cwd": "/tasks/feat", "tool_input": {"sql": "a secret"}}`
	if exit, out, _ := runRouter(d, "PreToolUse", []byte(in)); exit != 0 || out != "" {
		t.Errorf("exit %d, stdout %q; want 0 and nothing", exit, out)
	}
	if ids := ht.spooled(); len(ids) != 1 {
		t.Errorf("spool/new holds %v, want the call", ids)
	}
	d.reach.paths.Spool = ""
	if exit, out, _ := runRouter(d, "PreToolUse", []byte(in)); exit != 0 || out != askJSON {
		t.Errorf("with nowhere to spool: exit %d, stdout %q; want 0 and %s", exit, out, askJSON)
	}
	// And it says so, for a wispd that answers by then to mark its agents
	// unsure: hook.log has it either way.
	if log := hookLogText(t); !strings.Contains(log, "couldn't spool the call") {
		t.Errorf("hook.log = %q, want the failed spool", log)
	}
}

// The router's own failures, before any repo's rules were read, ask on
// PreToolUse and let PostToolUse through. Either way they go to hook.log
// and are posted to wispd, which records router_error: a bad argument
// count, a stdin it can't read, input that isn't JSON, a call with no cwd
// or one that isn't a string, and a crash before the answer is written,
// which names the task once wispd has.
func TestTheRoutersOwnFailuresAskOnPreToolUse(t *testing.T) {
	crashing := func(event string) func(t *testing.T, s *stubWispd, d *hookRouterDeps) []byte {
		return func(t *testing.T, s *stubWispd, d *hookRouterDeps) []byte {
			d.run = func(string, []string, string, []byte, time.Duration) (int, []byte, []byte) { panic("boom") }
			backend := backendWithSettings(t, `{"hooks": {"`+event+`": [{"hooks": [{"command": "make"}]}]}}`)
			s.repos = []permissions.RepoDir{{Name: "backend", Dir: backend}}
			in, _ := json.Marshal(map[string]any{"tool_name": "Bash", "cwd": backend, "tool_input": map[string]any{"command": "make"}})
			return in
		}
	}
	for _, c := range []struct {
		name  string
		extra []string // more arguments after the event
		stdin io.Reader
		in    func(t *testing.T, s *stubWispd, d *hookRouterDeps) []byte
		says  string // in the logged and posted error
		task  bool   // the error names the task
	}{
		{name: "a bad argument count", extra: []string{"again"}, says: "want one hook event"},
		{name: "a stdin it can't read", stdin: iotest.ErrReader(errors.New("stdin is gone")), says: "stdin is gone"},
		{name: "input that isn't JSON", in: func(*testing.T, *stubWispd, *hookRouterDeps) []byte { return []byte("not json") }, says: "isn't JSON"},
		{name: "no cwd", in: func(*testing.T, *stubWispd, *hookRouterDeps) []byte {
			return []byte(`{"tool_name": "Bash", "tool_input": {"command": "make"}}`)
		}, says: "cwd"},
		{name: "a cwd that isn't a string", in: func(*testing.T, *stubWispd, *hookRouterDeps) []byte {
			return []byte(`{"tool_name": "Bash", "cwd": 7, "tool_input": {"command": "make"}}`)
		}, says: "cwd"},
		{name: "a crash", says: "boom", task: true},
	} {
		for _, event := range []string{"PreToolUse", "PostToolUse"} {
			t.Run(c.name+"/"+event, func(t *testing.T) {
				stub := &stubWispd{t: t, task: "ENG-1"}
				_, d := routerTest(t, stub, time.Second)
				var in []byte
				switch {
				case c.in != nil:
					in = c.in(t, stub, &d)
				case c.name == "a crash":
					in = crashing(event)(t, stub, &d)
				default:
					in = []byte(`{"tool_name": "Bash", "cwd": "/tasks/feat/backend", "tool_input": {"command": "make"}}`)
				}
				stdin := c.stdin
				if stdin == nil {
					stdin = bytes.NewReader(in)
				}
				var out, errOut bytes.Buffer
				exit := hookRouter(append([]string{event}, c.extra...), stdin, &out, &errOut, d)
				want := map[string]string{"PreToolUse": askJSON, "PostToolUse": ""}[event]
				if exit != 0 || out.String() != want {
					t.Errorf("exit %d, stdout %q; want 0 and %q", exit, out.String(), want)
				}
				if log := hookLogText(t); !strings.Contains(log, event) || !strings.Contains(log, c.says) {
					t.Errorf("hook.log = %q, want a line for %s saying %q", log, event, c.says)
				} else if c.task && !strings.Contains(log, "(ENG-1)") {
					t.Errorf("hook.log = %q, want it to name ENG-1", log)
				}
				_, posted := stub.sent()
				if len(posted) != 1 || posted[0].Harness != wire.HarnessRouter || posted[0].Event != wire.EventRouterError {
					t.Fatalf("posted %+v, want the router's error", posted)
				}
				var failed wire.RouterFailed
				payloadOf(t, posted[0], &failed)
				if !strings.HasPrefix(failed.Event, event) || !strings.Contains(failed.Error, c.says) {
					t.Errorf("the error = %+v, want %s's, saying %q", failed, event, c.says)
				}
			})
		}
	}
}

// A crash once the answer is written doesn't answer again: the call keeps
// the answer its repos gave.
func TestACrashAfterTheAnswerDoesntAsk(t *testing.T) {
	backend := backendWithSettings(t, `{"permissions": {"deny": ["Bash(rm *)"]}}`)
	stub := &stubWispd{t: t, task: "ENG-1", repos: []permissions.RepoDir{{Name: "backend", Dir: backend}}}
	_, d := routerTest(t, stub, time.Second)
	in, _ := json.Marshal(map[string]any{"tool_name": "Bash", "cwd": backend, "tool_input": map[string]any{"command": "rm x"}})
	var out bytes.Buffer
	if exit := hookRouter([]string{"PreToolUse"}, bytes.NewReader(in), &out, panickingWriter{}, d); exit != 0 {
		t.Errorf("exit %d, want 0", exit)
	}
	if got := out.String(); !strings.Contains(got, `"deny"`) || strings.Contains(got, `"ask"`) {
		t.Errorf("stdout = %q, want the deny alone", got)
	}
}

// panickingWriter panics on every write.
type panickingWriter struct{}

func (panickingWriter) Write([]byte) (int, error) { panic("the pipe is gone") }

// The router copies no byte of a call into hook.log or a router_error
// event, which is kept for good: an error about the call names its kind
// and its length only.
func TestTheRoutersErrorsHoldNoneOfTheCall(t *testing.T) {
	for name, in := range map[string]string{
		"not JSON":             `the-secret-file is not json`,
		"a cwd not a string":   `{"tool_name": "Bash", "cwd": 98765, "tool_input": {"command": "cat the-secret-file"}}`,
		"not JSON, and binary": "\x00the-secret-file\xff",
	} {
		t.Run(name, func(t *testing.T) {
			stub := &stubWispd{t: t}
			_, d := routerTest(t, stub, time.Second)
			runRouter(d, "PreToolUse", []byte(in))
			_, posted := stub.sent()
			if len(posted) != 1 {
				t.Fatalf("posted %+v, want the router's error", posted)
			}
			var failed wire.RouterFailed
			payloadOf(t, posted[0], &failed)
			for _, text := range []string{hookLogText(t), failed.Error} {
				if strings.Contains(text, "secret") || strings.Contains(text, "98765") {
					t.Errorf("%q holds bytes of the call", text)
				}
			}
			if want := strconv.Itoa(len(in)) + " bytes"; !strings.Contains(failed.Error, want) {
				t.Errorf("the error = %q, want it to give the call's length, %s", failed.Error, want)
			}
		})
	}
}

// A refusal from wispd (a 4xx other than 404) is no answer: PreToolUse
// asks you, since no repo's rules were read, and PostToolUse lets the call
// through, its hooks unrun. Either is the router's own error: logged, and
// posted for wispd to record.
func TestARefusalFromWispdAsksOnPreToolUse(t *testing.T) {
	for _, c := range []struct{ event, stdout string }{{"PreToolUse", askJSON}, {"PostToolUse", ""}} {
		t.Run(c.event, func(t *testing.T) {
			stub := &stubWispd{t: t, status: http.StatusBadRequest}
			ht, d := routerTest(t, stub, time.Second)
			d.run = func(command string, _ []string, _ string, _ []byte, _ time.Duration) (int, []byte, []byte) {
				t.Errorf("ran %s without wispd's answer", command)
				return 0, nil, nil
			}
			in := `{"tool_name": "Bash", "cwd": "/tasks/feat/backend", "tool_input": {"command": "make"}}`
			if exit, out, errOut := runRouter(d, c.event, []byte(in)); exit != 0 || out != c.stdout || errOut != "" {
				t.Errorf("exit %d, stdout %q, stderr %q; want 0 and %q", exit, out, errOut, c.stdout)
			}
			_, posted := stub.sent()
			if len(posted) != 1 || posted[0].Event != wire.EventRouterError {
				t.Fatalf("posted %+v, want the router's error", posted)
			}
			var failed wire.RouterFailed
			payloadOf(t, posted[0], &failed)
			if failed.Event != c.event || failed.Cwd != "/tasks/feat/backend" || !strings.Contains(failed.Error, "wispd") {
				t.Errorf("the error = %+v, want %s's in backend, naming wispd", failed, c.event)
			}
			if ht.kicks != 0 {
				t.Errorf("kicks = %d, want none: wispd answered", ht.kicks)
			}
			if got := ht.spooled(); len(got) != 0 {
				t.Errorf("spooled %v, want nothing", got)
			}
		})
	}
}

// Each block is posted to wispd, which records it as hook_blocked: the
// hook or the rule that refused the call, its repo, and what it was about.
func TestBlocksArePostedToWispd(t *testing.T) {
	backend := backendWithSettings(t, `{
		"hooks": {"PreToolUse": [{"matcher": "Edit", "hooks": [{"type": "command", "command": "echo no casting >&2; exit 2"}]}]},
		"permissions": {"deny": ["Bash(rm *)"]}}`)
	stub := &stubWispd{t: t, task: "ENG-1", repos: []permissions.RepoDir{{Name: "backend", Dir: backend}}}
	_, d := routerTest(t, stub, time.Second)
	run := func(call map[string]any) (int, string) {
		t.Helper()
		in, _ := json.Marshal(call)
		exit, out, errOut := runRouter(d, "PreToolUse", in)
		return exit, out + errOut
	}

	edit := filepath.Join(backend, "a.go")
	if exit, out := run(map[string]any{"tool_name": "Edit", "cwd": backend, "tool_input": map[string]any{"file_path": edit}}); exit != 2 {
		t.Errorf("the edit: exit %d (%s), want 2", exit, out)
	}
	if exit, out := run(map[string]any{"tool_name": "Bash", "cwd": backend, "tool_input": map[string]any{"command": "rm -rf x"}}); exit != 0 || !strings.Contains(out, `"deny"`) {
		t.Errorf("the rm: exit %d (%s), want 0 and a deny", exit, out)
	}
	if exit, _ := run(map[string]any{"tool_name": "Bash", "cwd": backend, "tool_input": map[string]any{"command": "make"}}); exit != 0 {
		t.Errorf("make: exit %d, want 0", exit)
	}

	_, posted := stub.sent()
	if len(posted) != 2 {
		t.Fatalf("posted %+v, want the edit's block and the rm's", posted)
	}
	want := []wire.RouterBlocked{
		{Event: "PreToolUse", Tool: "Edit", Cwd: backend, Blocks: []wire.RouterBlock{{Repo: "backend", Hook: "echo no casting >&2; exit 2", Target: edit}}},
		{Event: "PreToolUse", Tool: "Bash", Cwd: backend, Blocks: []wire.RouterBlock{{Repo: "backend", Hook: "permissions.deny: Bash(rm *)", Target: "rm -rf x"}}},
	}
	for i, e := range posted {
		if e.Harness != wire.HarnessRouter || e.Event != wire.EventRouterBlocked {
			t.Errorf("envelope %d is %s/%s, want router/%s", i, e.Harness, e.Event, wire.EventRouterBlocked)
		}
		var got wire.RouterBlocked
		payloadOf(t, e, &got)
		if !reflect.DeepEqual(got, want[i]) {
			t.Errorf("block %d = %+v, want %+v", i, got, want[i])
		}
	}
}

// I5: exec form spawns the command with its args: no shell.
func TestARepoHookRunsInExecForm(t *testing.T) {
	dir := t.TempDir()
	exit, out, errOut := runRepoHook("printf", []string{"%s|", "a b", "$HOME", "it's"}, dir, nil, time.Minute)
	if exit != 0 || string(out) != "a b|$HOME|it's|" {
		t.Errorf("exit %d, stdout %q (%s); want each arg as written", exit, out, errOut)
	}
	// A command that isn't there fails without blocking.
	if exit, _, errOut := runRepoHook("no-such-hook-wisp", []string{}, dir, nil, time.Minute); exit == 0 || exit == 2 || len(errOut) == 0 {
		t.Errorf("missing command: exit %d, stderr %q; want a failure that says why", exit, errOut)
	}
}

// orderedWriter records, in one list with the posts, when it was written.
type orderedWriter struct {
	mu   *sync.Mutex
	what string
	log  *[]string
	buf  bytes.Buffer
}

func (w *orderedWriter) Write(b []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(b) > 0 {
		*w.log = append(*w.log, w.what)
	}
	return w.buf.Write(b)
}

// M1: the answer goes out before anything is recorded, so a failure in
// recording can't lose a block: a block wispd doesn't take is spooled.
func TestTheAnswerIsWrittenBeforeTheBlockIsRecorded(t *testing.T) {
	backend := backendWithSettings(t, `{
		"hooks": {"PreToolUse": [{"matcher": "Edit", "hooks": [{"type": "command", "command": "echo no >&2; exit 2"}]}]},
		"permissions": {"deny": ["Bash(rm *)"]}}`)
	var mu sync.Mutex
	var order []string
	stub := &stubWispd{t: t, task: "ENG-1", repos: []permissions.RepoDir{{Name: "backend", Dir: backend}},
		hookStatus: http.StatusInternalServerError}
	stub.onHook = func() { mu.Lock(); order = append(order, "posted"); mu.Unlock() }
	ht, d := routerTest(t, stub, time.Second)

	route := func(call map[string]any) (int, *orderedWriter, *orderedWriter) {
		in, _ := json.Marshal(call)
		out := &orderedWriter{mu: &mu, what: "stdout", log: &order}
		errOut := &orderedWriter{mu: &mu, what: "stderr", log: &order}
		return hookRouter([]string{"PreToolUse"}, bytes.NewReader(in), out, errOut, d), out, errOut
	}
	exit, _, errOut := route(map[string]any{"tool_name": "Edit", "cwd": backend, "tool_input": map[string]any{"file_path": filepath.Join(backend, "a")}})
	if exit != 2 || strings.TrimSpace(errOut.buf.String()) != "backend: no" {
		t.Errorf("exit %d, stderr %q; want 2 and backend's message", exit, errOut.buf.String())
	}
	exit, out, _ := route(map[string]any{"tool_name": "Bash", "cwd": backend, "tool_input": map[string]any{"command": "rm x"}})
	if exit != 0 || !strings.Contains(out.buf.String(), `"deny"`) {
		t.Errorf("exit %d, stdout %q; want the deny", exit, out.buf.String())
	}
	mu.Lock()
	defer mu.Unlock()
	if want := []string{"stderr", "posted", "stdout", "posted"}; !reflect.DeepEqual(order, want) {
		t.Errorf("order = %v, want each answer before its post: %v", order, want)
	}
	if got := ht.spooled(); len(got) != 2 {
		t.Errorf("spool/new holds %v, want both blocks, which wispd didn't take", got)
	}
}

// I5: a hook the router can't run blocks, and says so in hook.log, naming
// the task wispd answered with.
func TestAHookTheRouterCantRunIsLoggedAndPosted(t *testing.T) {
	backend := backendWithSettings(t, `{
		"hooks": {"PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "http", "url": "http://localhost:1/check"}]}]}}`)
	stub := &stubWispd{t: t, task: "ENG-1", repos: []permissions.RepoDir{{Name: "backend", Dir: backend}}}
	_, d := routerTest(t, stub, time.Second)
	in, _ := json.Marshal(map[string]any{"tool_name": "Bash", "cwd": backend, "tool_input": map[string]any{"command": "make"}})
	if exit, _, errOut := runRouter(d, "PreToolUse", in); exit != 2 {
		t.Errorf("exit %d (%s), want 2", exit, errOut)
	}
	if log := hookLogText(t); !strings.Contains(log, "http hook") || !strings.Contains(log, "ENG-1") {
		t.Errorf("hook.log = %q, want a line naming the http hook and the task", log)
	}
	_, posted := stub.sent()
	if len(posted) != 1 {
		t.Fatalf("posted %+v, want the block", posted)
	}
	var got wire.RouterBlocked
	payloadOf(t, posted[0], &got)
	if len(got.Blocks) != 1 || got.Blocks[0].Hook != "http hook" || got.Blocks[0].Repo != "backend" {
		t.Errorf("block = %+v, want backend's http hook", got)
	}
}

// Inside tmux, the router's envelopes carry the pane, read as the hook
// runs, so wispd can name the pane's agent.
func TestTheRoutersEnvelopesCarryItsPane(t *testing.T) {
	stub := &stubWispd{t: t}
	ht, d := routerTest(t, stub, time.Second)
	ht.envMap["TMUX_PANE"] = "%5"
	d.pane = paneIn("/tmp/tmux-1/default")
	if exit, _, _ := runRouter(d, "PreToolUse", []byte("not json")); exit != 0 {
		t.Errorf("exit %d, want 0", exit)
	}
	_, posted := stub.sent()
	if len(posted) != 1 || posted[0].Pane != "%5" || posted[0].TmuxSocket != "/tmp/tmux-1/default" || posted[0].WsPane != "qid::pane:x" {
		t.Errorf("posted %+v, want the error from %%5 with its server and tag", posted)
	}
}

// The test build's WISP_TEST_HOOK_BUDGET raises the router's budget too;
// a production build reads only client.RouterBudget (F5).
func TestAProductionBuildIgnoresWISP_TEST_HOOK_BUDGETForTheRouter(t *testing.T) {
	t.Setenv("WISP_TEST_HOOK_BUDGET", "10s")
	if got := routerBudget(); got != client.RouterBudget {
		t.Errorf("routerBudget = %v, want %v", got, client.RouterBudget)
	}
}

func TestTaskSettingsReplaceALinkAndLeaveItsTarget(t *testing.T) {
	home := t.TempDir()
	base := filepath.Join(home, "task.json")
	if err := os.WriteFile(base, []byte(`{"model": "opus"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(home, "ENG-1")
	if err := os.MkdirAll(filepath.Join(folder, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(home, "old.json")
	if err := os.WriteFile(old, []byte(`{"old": true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(folder, ".claude", "settings.json")
	if err := os.Symlink(old, link); err != nil {
		t.Fatal(err)
	}

	writeTaskSettings(taskconfig.Section{Task: taskconfig.Task{Settings: base}}, folder, os.Stderr)

	fi, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}
	if !fi.Mode().IsRegular() {
		t.Errorf("settings.json is %v, want a regular file", fi.Mode())
	}
	got, _ := os.ReadFile(link)
	if !strings.Contains(string(got), `"opus"`) || !strings.Contains(string(got), "_hook PreToolUse") || strings.Contains(string(got), `"old"`) {
		t.Errorf("settings.json = %s, want the base and the router", got)
	}
	if b, _ := os.ReadFile(old); string(b) != `{"old": true}` {
		t.Errorf("the link's target changed: %s", b)
	}
}
