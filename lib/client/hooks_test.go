package client_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wisp/lib/client"
	"wisp/lib/client/clienttest"
	"wisp/lib/wire"
)

func hookEnvelope(t *testing.T) wire.HookEnvelope {
	t.Helper()
	e, err := wire.NewEnvelope("claude", "Stop", []byte(`{"session_id":"C"}`), time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// A posted hook goes to its harness's route with the tokens Claude's env
// file holds, and gives wispd's answer.
func TestPostHookSendsTheEnvelopeAndTheHeldTokens(t *testing.T) {
	var got wire.HookEnvelope
	var path, held string
	p := clienttest.Stub(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, held = r.Method+" "+r.URL.Path, r.Header.Get(wire.HeaderHeldTokens)
		_ = json.NewDecoder(r.Body).Decode(&got)
		_ = json.NewEncoder(w).Encode(wire.HookAnswer{Stdout: "hello\n"})
	}))
	e := hookEnvelope(t)
	ans, err := client.New(p.Socket).PostHook(context.Background(), time.Second, e, "a=b")
	if err != nil || ans.Stdout != "hello\n" {
		t.Fatalf("PostHook = %+v, %v", ans, err)
	}
	if path != "POST /v1/hooks/claude" || held != "a=b" || got.ID != e.ID {
		t.Errorf("wispd saw %s, held %q, envelope %s; want POST /v1/hooks/claude, a=b, %s", path, held, got.ID, e.ID)
	}

	held = "unset"
	if _, err := client.New(p.Socket).PostHook(context.Background(), time.Second, e, ""); err != nil {
		t.Fatal(err)
	}
	if held != "" {
		t.Errorf("with no held tokens, the header is %q, want none", held)
	}
}

// A miss is wispd not taking the hook: down, past the budget, a wispd
// without the route (404), one of another API (426), or one failing (5xx).
// A refusal (4xx) is wispd's answer, not a miss.
func TestPostHookTellsAMissFromARefusal(t *testing.T) {
	answer := func(status int, body any) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(body)
		})
	}
	for _, c := range []struct {
		name   string
		h      http.Handler
		missed bool
		code   string
	}{
		{"404", answer(http.StatusNotFound, wire.Error{Code: wire.CodeNotFound, Message: "no route for POST /v1/hooks/claude"}), true, ""},
		{"426", answer(http.StatusUpgradeRequired, wire.Error{Code: wire.CodeAPIMismatch, Message: "api"}), true, ""},
		{"500", answer(http.StatusInternalServerError, wire.Error{Code: wire.CodeInternal, Message: "database is locked"}), true, ""},
		{"503 with no JSON", answer(http.StatusServiceUnavailable, "busy"), true, ""},
		{"400", answer(http.StatusBadRequest, wire.Error{Code: "usage", Message: "bad envelope"}), false, "usage"},
		{"409", answer(http.StatusConflict, wire.Error{Code: "conflict", Message: "busy"}), false, "conflict"},
	} {
		p := clienttest.Stub(t, c.h)
		_, err := client.New(p.Socket).PostHook(context.Background(), time.Second, hookEnvelope(t), "")
		if got := errors.Is(err, client.ErrMissed); got != c.missed {
			t.Errorf("%s: err = %v, missed %v; want %v", c.name, err, got, c.missed)
		}
		var we *wire.Error
		if c.code != "" && (!errors.As(err, &we) || we.Code != c.code) {
			t.Errorf("%s: err = %v, want wispd's %s", c.name, err, c.code)
		}
	}

	_, err := client.New(clienttest.Paths(t).Socket).PostHook(context.Background(), time.Second, hookEnvelope(t), "")
	if !errors.Is(err, client.ErrMissed) || !errors.Is(err, client.ErrDown) {
		t.Errorf("no wispd: err = %v, want a miss, down", err)
	}
}

// A wispd that takes the connection and never answers is a miss once the
// budget runs out: PostHook returns, though its context has no deadline.
func TestPostHookToAWispdThatNeverAnswersIsAMissAtTheBudget(t *testing.T) {
	p := clienttest.Paths(t)
	l, err := net.Listen("unix", p.Socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			t.Cleanup(func() { _ = c.Close() }) // read nothing, answer nothing
		}
	}()
	_, err = client.New(p.Socket).PostHook(context.Background(), client.HookBudget, hookEnvelope(t), "")
	if !errors.Is(err, client.ErrMissed) || !errors.Is(err, client.ErrTimeout) {
		t.Errorf("err = %v, want a miss at the budget", err)
	}
}

// The router's call goes to POST /v1/router, kind router, and gives
// wispd's answer; a miss is told from a refusal as a hook's is.
func TestPostRouterSendsTheCallAndTellsAMissFromARefusal(t *testing.T) {
	var got wire.RouterCall
	var path, kind string
	p := clienttest.Stub(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, kind = r.Method+" "+r.URL.Path, r.Header.Get(wire.HeaderClient)
		_ = json.NewDecoder(r.Body).Decode(&got)
		_ = json.NewEncoder(w).Encode(wire.RouterAnswer{Task: "feat", Repos: []wire.RouterRepo{{Name: "backend", Dir: "/b", Hooks: json.RawMessage(`[]`)}}})
	}))
	call := wire.RouterCall{Event: "PreToolUse", Cwd: "/b", Input: json.RawMessage(`{"tool_name":"Bash"}`)}
	ans, err := client.New(p.Socket, client.WithKind("router")).PostRouter(context.Background(), time.Second, call)
	if err != nil || ans.Task != "feat" || len(ans.Repos) != 1 || ans.Repos[0].Name != "backend" {
		t.Fatalf("PostRouter = %+v, %v", ans, err)
	}
	if path != "POST "+wire.PathRouter || kind != "router" || got.Event != "PreToolUse" || string(got.Input) != `{"tool_name":"Bash"}` {
		t.Errorf("wispd saw %s from %q with %+v", path, kind, got)
	}

	for _, c := range []struct {
		status int
		missed bool
	}{{http.StatusNotFound, true}, {http.StatusUpgradeRequired, true}, {http.StatusInternalServerError, true}, {http.StatusBadRequest, false}} {
		p := clienttest.Stub(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(c.status)
			_ = json.NewEncoder(w).Encode(wire.Error{Code: "usage", Message: "no"})
		}))
		_, err := client.New(p.Socket).PostRouter(context.Background(), time.Second, call)
		if got := errors.Is(err, client.ErrMissed); got != c.missed {
			t.Errorf("%d: err = %v, missed %v; want %v", c.status, err, got, c.missed)
		}
	}
	if _, err := client.New(clienttest.Paths(t).Socket).PostRouter(context.Background(), time.Second, call); !errors.Is(err, client.ErrMissed) {
		t.Errorf("no wispd: err = %v, want a miss", err)
	}
}

// An answer this build can't read is no answer: an error, not a miss, and
// never an answer of no repo, which would let the call through.
func TestPostRouterTellsAnAnswerItCantRead(t *testing.T) {
	p := clienttest.Stub(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"task": "feat", "repos": "not a list"}`)
	}))
	ans, err := client.New(p.Socket).PostRouter(context.Background(), time.Second, wire.RouterCall{Event: "PreToolUse", Input: json.RawMessage(`{}`)})
	if err == nil || errors.Is(err, client.ErrMissed) {
		t.Errorf("err = %v, want an error that isn't a miss", err)
	}
	if ans.Task != "" || ans.Repos != nil {
		t.Errorf("answer = %+v, want none", ans)
	}
}

// On a busy machine wispd can take a few hundred milliseconds to answer
// the router (every core busy: up to about 220 ms, before the hook
// process's own start). The router still waits for that answer, so
// Claude gets the repo's decision instead of asking the user.
func TestTheRouterWaitsForASlowWispdOnABusyMachine(t *testing.T) {
	p := clienttest.Stub(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(500 * time.Millisecond)
		_, _ = io.WriteString(w, `{"task": "feat", "repos": []}`)
	}))
	ans, err := client.New(p.Socket).PostRouter(context.Background(), client.RouterBudget, wire.RouterCall{Event: "PreToolUse", Input: json.RawMessage(`{}`)})
	if err != nil || ans.Task != "feat" {
		t.Errorf("answer %+v, err %v: want wispd's answer after 500 ms", ans, err)
	}
}

// A wispd that never answers the router is a miss at the budget given.
func TestPostRouterToAWispdThatNeverAnswersIsAMissAtTheBudget(t *testing.T) {
	p := clienttest.Paths(t)
	l, err := net.Listen("unix", p.Socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			t.Cleanup(func() { _ = c.Close() })
		}
	}()
	_, err = client.New(p.Socket).PostRouter(context.Background(), client.RouterBudget, wire.RouterCall{Event: "PreToolUse", Input: json.RawMessage(`{}`)})
	if !errors.Is(err, client.ErrMissed) || !errors.Is(err, client.ErrTimeout) {
		t.Errorf("err = %v, want a miss at the budget", err)
	}
}

// A hook wispd missed is spooled for wispd to apply when it starts, and
// launchd is kicked to start it.
func TestSpoolHookPutsTheEnvelopeAndKicks(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir()) // hook.log
	_, p := daemonState(t)
	var k kicks
	env := hookEnvelope(t)
	client.SpoolHook(p, env, k.kick, time.Now())
	got, err := os.ReadDir(filepath.Join(p.Spool, "new"))
	if err != nil || len(got) != 1 || got[0].Name() != env.ID+".json" {
		t.Fatalf("spool/new = %v (%v), want %s", got, err, env.ID)
	}
	if k.count() != 1 {
		t.Errorf("kicked %d times, want 1", k.count())
	}
}

// What goes wrong spooling goes to hook.log, naming the hook; with no
// state folder known there is nowhere to spool to, and nothing is kicked.
func TestSpoolHookLogsWhatWentWrong(t *testing.T) {
	state := t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	log := filepath.Join(state, "wisp", "logs", "hook.log")
	env := hookEnvelope(t)

	var k kicks
	client.SpoolHook(client.Paths{}, env, k.kick, time.Now())
	b, _ := os.ReadFile(log)
	if want := "spooling hook " + env.ID + " (Stop): no state folder to spool to\n"; !strings.HasSuffix(string(b), want) || k.count() != 0 {
		t.Errorf("hook.log = %q, kicks %d; want a line ending %q and no kick", b, k.count(), want)
	}

	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	p := client.PathsIn(t.TempDir())
	p.Spool = filepath.Join(file, "spool") // a file where its folder would be
	client.SpoolHook(p, env, k.kick, time.Now())
	b, _ = os.ReadFile(log)
	if want := "spooling hook " + env.ID + " (Stop): "; !strings.Contains(string(b), want) || k.count() != 1 {
		t.Errorf("hook.log = %q, kicks %d; want a line with %q and a kick", b, k.count(), want)
	}
}
