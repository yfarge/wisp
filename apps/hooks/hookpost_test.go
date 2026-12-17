package hooks

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wisp/lib/client"
	"wisp/lib/client/clienttest"
	"wisp/lib/client/spool"
	"wisp/lib/common/actor"
	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/gateway/tmux"
	"wisp/lib/wire"
)

// hookTest is a hook's world in a unit test: a state folder of the
// test's own, so hook.log lands there, a wispd stand-in (or none) on its
// socket, and the kicks the hook sends launchd.
type hookTest struct {
	t      *testing.T
	reach  hookReach
	kicks  int
	clock  time.Time
	envMap map[string]string
}

// newHookTest gives a hook whose wispd is h, or none when h is nil, with
// budget as its budget.
func newHookTest(t *testing.T, h http.Handler, budget time.Duration) *hookTest {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	var p client.Paths
	if h != nil {
		p = clienttest.Stub(t, h)
	} else {
		p = clienttest.Paths(t)
	}
	t.Setenv("XDG_STATE_HOME", t.TempDir()) // hook.log
	ht := &hookTest{t: t, clock: time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC), envMap: map[string]string{}}
	ht.reach = hookReach{
		paths:  p,
		kick:   func() error { ht.kicks++; return nil },
		budget: budget,
		now:    func() time.Time { return ht.clock },
		getenv: func(k string) string { return ht.envMap[k] },
	}
	return ht
}

func (ht *hookTest) envelope() wire.HookEnvelope {
	ht.t.Helper()
	e, err := wire.NewEnvelope("claude", "Stop", []byte(`{"session_id":"C"}`), ht.clock)
	if err != nil {
		ht.t.Fatal(err)
	}
	return e
}

// spooled is the ids of the envelopes in spool/new.
func (ht *hookTest) spooled() []string {
	ht.t.Helper()
	names, err := os.ReadDir(filepath.Join(ht.reach.paths.Spool, "new"))
	if err != nil && !os.IsNotExist(err) {
		ht.t.Fatal(err)
	}
	var ids []string
	for _, n := range names {
		ids = append(ids, strings.TrimSuffix(n.Name(), ".json"))
	}
	return ids
}

func replying(status int, body any) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(body)
	})
}

// neverAnswering is a socket that takes connections and never answers.
func neverAnswering(t *testing.T) client.Paths {
	t.Helper()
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
	return p
}

// A hook that wispd doesn't take is spooled, and kicks launchd, at most
// once every 2 s: wispd down, a wispd without the route (404), one of
// another API (426), one failing (5xx), and one that never answers within
// the hook's 30 ms (F10, F16).
func TestAMissedHookIsSpooledAndKicks(t *testing.T) {
	for _, c := range []struct {
		name string
		h    http.Handler
	}{
		{"wispd down", nil},
		{"404", replying(http.StatusNotFound, wire.Error{Code: wire.CodeNotFound, Message: "no route"})},
		{"426", replying(http.StatusUpgradeRequired, wire.Error{Code: wire.CodeAPIMismatch, Message: "api"})},
		{"500", replying(http.StatusInternalServerError, wire.Error{Code: wire.CodeInternal, Message: "database is locked"})},
	} {
		t.Run(c.name, func(t *testing.T) {
			ht := newHookTest(t, c.h, time.Second)
			e := ht.envelope()
			if _, ok := ht.reach.postHook(context.Background(), e, ""); ok {
				t.Fatal("postHook = taken, want a miss")
			}
			if got := ht.spooled(); len(got) != 1 || got[0] != e.ID {
				t.Errorf("spool/new holds %v, want %s", got, e.ID)
			}
			if ht.kicks != 1 {
				t.Errorf("kicks = %d, want 1", ht.kicks)
			}
			ht.clock = ht.clock.Add(time.Second)
			ht.reach.postHook(context.Background(), ht.envelope(), "")
			if ht.kicks != 1 || len(ht.spooled()) != 2 {
				t.Errorf("a second miss within 2 s: kicks = %d, spooled %d; want 1 and 2", ht.kicks, len(ht.spooled()))
			}
			ht.clock = ht.clock.Add(2 * time.Second)
			ht.reach.postHook(context.Background(), ht.envelope(), "")
			if ht.kicks != 2 {
				t.Errorf("a miss 3 s on: kicks = %d, want 2", ht.kicks)
			}
		})
	}

	t.Run("no answer within the budget", func(t *testing.T) {
		ht := newHookTest(t, nil, client.HookBudget)
		ht.reach.paths = neverAnswering(t)
		if _, ok := ht.reach.postHook(context.Background(), ht.envelope(), ""); ok {
			t.Fatal("postHook = taken, want a miss")
		}
		if len(ht.spooled()) != 1 || ht.kicks != 1 {
			t.Errorf("spooled %d, kicks %d; want 1 and 1", len(ht.spooled()), ht.kicks)
		}
	})
}

// A hook wispd takes is answered, never spooled, and kicks nothing; one
// wispd refuses (4xx) is answered with the refusal.
func TestATakenHookIsAnsweredAndNotSpooled(t *testing.T) {
	ht := newHookTest(t, replying(http.StatusOK, wire.HookAnswer{Stdout: "hi\n"}), time.Second)
	ans, ok := ht.reach.postHook(context.Background(), ht.envelope(), "")
	if !ok || ans.Stdout != "hi\n" || ans.Error != nil {
		t.Errorf("postHook = %+v, %v; want the answer", ans, ok)
	}
	refused := newHookTest(t, replying(http.StatusBadRequest, wire.Error{Code: "usage", Message: "bad envelope"}), time.Second)
	ans, ok = refused.reach.postHook(context.Background(), refused.envelope(), "")
	if !ok || ans.Error == nil || ans.Error.Code != "usage" {
		t.Errorf("a refused hook: %+v, %v; want the refusal", ans, ok)
	}
	for _, x := range []*hookTest{ht, refused} {
		if len(x.spooled()) != 0 || x.kicks != 0 {
			t.Errorf("spooled %v, kicks %d; want neither", x.spooled(), x.kicks)
		}
	}
}

// paneIn reads every pane as one in a wisp session, at %5 on socket.
func paneIn(socket string) func(string) (tmux.Pane, error) {
	return func(target string) (tmux.Pane, error) {
		return tmux.Pane{ID: target, PID: 1, Window: "@1", Session: "feat", WsPane: "qid::pane:x", WsSession: "qid::task:y", Socket: socket}, nil
	}
}

// wisp pane status and set-resume report wispd's error, as they did when
// they applied it themselves, and spool only on a miss, exiting 0 (F18).
func TestPaneStatusReportsWispdsErrorAndSpoolsOnlyOnAMiss(t *testing.T) {
	ht := newHookTest(t, replying(http.StatusOK, wire.HookAnswer{Error: &wire.Error{Code: string(errs.Conflict), Message: "the pane is busy"}}), time.Second)
	ht.envMap["TMUX_PANE"] = "%5"
	reach := func() (hookReach, error) { return ht.reach, nil }
	read := paneIn("/tmp/tmux-test/default")
	codeErr(t, runPane([]string{"status", "working"}, reach, read), errs.Conflict, "the pane is busy")
	codeErr(t, runPane([]string{"set-resume", "--pid", "1", "--", "claude"}, reach, read), errs.Conflict, "the pane is busy")

	down := newHookTest(t, nil, time.Second)
	down.envMap["TMUX_PANE"] = "%5"
	reach = func() (hookReach, error) { return down.reach, nil }
	if err := runPane([]string{"status", "working"}, reach, read); err != nil {
		t.Errorf("pane status with wispd down = %v, want nil", err)
	}
	if err := runPane([]string{"set-resume", "--pid", "1", "--", "claude"}, reach, read); err != nil {
		t.Errorf("set-resume with wispd down = %v, want nil", err)
	}
	if got := down.spooled(); len(got) != 2 {
		t.Errorf("spool/new holds %v, want both commands", got)
	}
	counts, err := spool.CountIn(down.reach.paths.Spool)
	if err != nil || counts.Bad != 0 {
		t.Errorf("spool counts %+v, %v", counts, err)
	}
}

// issueToken is a well-formed agent token for a new agent id.
func issueToken(t *testing.T) string {
	t.Helper()
	tok, _, err := actor.Issue(string(qid.NewOf[qid.Agent](time.Now())), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// A SessionStart names the tokens Claude's env file holds by agent id and
// hash, never their secrets, and drops the lines wispd says don't hold.
// With no line left that holds, and no WISP_AGENT, it asks wispd for one,
// after its envelope was answered. A miss drops every token line and asks
// nothing, and spools no secret (F2).
func TestASessionStartsTokensFollowWispdsVerdict(t *testing.T) {
	live, dead, fresh := issueToken(t), issueToken(t), issueToken(t)
	var held string
	var order []string
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		order = append(order, r.URL.Path)
		switch r.URL.Path {
		case wire.PathHooks + "claude":
			held = r.Header.Get(wire.HeaderHeldTokens)
			_ = json.NewEncoder(w).Encode(wire.HookAnswer{Tokens: &wire.HeldVerdict{Dead: []int{0, 1}}})
		case wire.PathOwnAgent:
			_ = json.NewEncoder(w).Encode(wire.AgentToken{Token: fresh})
		}
	})
	ht := newHookTest(t, h, time.Second)
	file := filepath.Join(t.TempDir(), "claude-env.sh")
	if err := os.WriteFile(file, []byte("export WISP_AGENT="+dead+"\nexport A=1\nexport WISP_AGENT="+live+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ht.envMap["TMUX_PANE"], ht.envMap["CLAUDE_ENV_FILE"] = "%5", file
	reach := func() (hookReach, error) { return ht.reach, nil }
	read := paneIn("/tmp/tmux-test/default")
	if err := runHook("SessionStart", strings.NewReader(`{"session_id":"C","source":"startup"}`), reach, read); err != nil {
		t.Fatal(err)
	}
	for _, tok := range []string{live, dead} {
		_, secret, _ := actor.Parse(tok)
		if strings.Contains(held, secret) {
			t.Errorf("Wisp-Held-Tokens %q holds a secret", held)
		}
	}
	h0, _ := actor.HeldOf(dead)
	h1, _ := actor.HeldOf(live)
	if want := actor.FormatHeld([]actor.HeldToken{h0, h1}); held != want {
		t.Errorf("Wisp-Held-Tokens = %q, want %q", held, want)
	}
	if strings.Join(order, " ") != wire.PathHooks+"claude "+wire.PathOwnAgent {
		t.Errorf("asked wispd %v, want the hook, then a token", order)
	}
	if b, _ := os.ReadFile(file); string(b) != "export A=1\nexport WISP_AGENT="+fresh+"\n" {
		t.Errorf("Claude's env file = %q, want the dead lines gone and wispd's token", b)
	}

	// With wispd down, every token line goes, and nothing is asked.
	down := newHookTest(t, nil, time.Second)
	if err := os.WriteFile(file, []byte("export A=1\nexport WISP_AGENT="+live+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	down.envMap["TMUX_PANE"], down.envMap["CLAUDE_ENV_FILE"], down.envMap["WISP_AGENT"] = "%5", file, live
	reach = func() (hookReach, error) { return down.reach, nil }
	if err := runHook("SessionStart", strings.NewReader(`{"session_id":"C","source":"startup"}`), reach, read); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(file); string(b) != "export A=1\n" {
		t.Errorf("after a miss, Claude's env file = %q, want no token line", b)
	}
	ids := down.spooled()
	if len(ids) != 1 {
		t.Fatalf("spool/new holds %v, want the SessionStart", ids)
	}
	b, err := os.ReadFile(filepath.Join(down.reach.paths.Spool, "new", ids[0]+".json"))
	if err != nil {
		t.Fatal(err)
	}
	id, secret, _ := actor.Parse(live)
	var e wire.HookEnvelope
	if err := json.Unmarshal(b, &e); err != nil || strings.Contains(string(b), secret) || e.Agent != id {
		t.Errorf("the spooled envelope %s (%v): want agent %s and no secret", b, err, id)
	}
}

// A Claude hook whose apply fails in wispd says so as the in-process apply
// did (7b.19 m1): a status event prints `wisp: <error>` to stderr, a
// resume record (CwdChanged) only logs it. Either exits 0, spooling
// nothing: wispd took it.
func TestAClaudeHooksApplyErrorReachesItsStderr(t *testing.T) {
	answer := replying(http.StatusOK, wire.HookAnswer{Error: &wire.Error{Code: string(errs.Usage), Message: "the pane is gone"}})
	for _, c := range []struct{ event, stderr string }{
		{"Stop", "wisp: the pane is gone\n"},
		{"CwdChanged", ""},
	} {
		t.Run(c.event, func(t *testing.T) {
			ht := newHookTest(t, answer, time.Second)
			ht.envMap["TMUX_PANE"] = "%5"
			reach := func() (hookReach, error) { return ht.reach, nil }
			var err error
			got := stderrOf(t, func() {
				err = runHook(c.event, strings.NewReader(`{"session_id":"C","new_cwd":"/w"}`), reach, paneIn("/tmp/tmux-test/default"))
			})
			if err != nil || got != c.stderr {
				t.Errorf("runHook = %v, stderr %q; want nil and %q", err, got, c.stderr)
			}
			if ids := ht.spooled(); len(ids) != 0 {
				t.Errorf("spooled %v, want nothing: wispd took it", ids)
			}
		})
	}
}

// On a busy machine wispd can take longer than the hook budget to answer
// SessionStart, and Claude's env file would then get no token. So a
// SessionStart with an env file waits routerBudget for wispd; other
// events, and a SessionStart with no env file, keep the hook budget.
func TestASessionStartWaitsTheRoutersBudgetForAToken(t *testing.T) {
	fresh := issueToken(t)
	slow := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case wire.PathHooks + "claude":
			time.Sleep(200 * time.Millisecond)
			_ = json.NewEncoder(w).Encode(wire.HookAnswer{Tokens: &wire.HeldVerdict{}})
		case wire.PathOwnAgent:
			_ = json.NewEncoder(w).Encode(wire.AgentToken{Token: fresh})
		}
	})
	read := paneIn("/tmp/tmux-test/default")
	in := `{"session_id":"C","source":"startup"}`

	ht := newHookTest(t, slow, client.HookBudget)
	file := filepath.Join(t.TempDir(), "claude-env.sh")
	if err := os.WriteFile(file, []byte("export A=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ht.envMap["TMUX_PANE"], ht.envMap["CLAUDE_ENV_FILE"] = "%5", file
	reach := func() (hookReach, error) { return ht.reach, nil }
	if err := runHook("SessionStart", strings.NewReader(in), reach, read); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(file); string(b) != "export A=1\nexport WISP_AGENT="+fresh+"\n" {
		t.Errorf("Claude's env file = %q, want wispd's token after its slow answer", b)
	}
	if ids := ht.spooled(); len(ids) != 0 {
		t.Errorf("spooled %v, want nothing: wispd took SessionStart", ids)
	}

	for _, c := range []struct{ name, event string }{
		{"Stop", "Stop"},
		{"SessionStart with no env file", "SessionStart"},
	} {
		t.Run(c.name, func(t *testing.T) {
			ht := newHookTest(t, slow, client.HookBudget)
			ht.envMap["TMUX_PANE"] = "%5"
			reach := func() (hookReach, error) { return ht.reach, nil }
			if err := runHook(c.event, strings.NewReader(in), reach, read); err != nil {
				t.Fatal(err)
			}
			if ids := ht.spooled(); len(ids) != 1 {
				t.Errorf("spooled %v, want the %s: it keeps the hook budget", ids, c.event)
			}
		})
	}
}

// wispd decides whose token /v1/agents/own gives by reading ps and tmux,
// which can take longer than a probe on a busy machine. The hook waits the
// router's budget for it, so Claude's env file still gets the token.
func TestTheTokenRequestWaitsTheRoutersBudget(t *testing.T) {
	fresh := issueToken(t)
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case wire.PathHooks + "claude":
			_ = json.NewEncoder(w).Encode(wire.HookAnswer{Tokens: &wire.HeldVerdict{}})
		case wire.PathOwnAgent:
			time.Sleep(client.ProbeBudget + 200*time.Millisecond)
			_ = json.NewEncoder(w).Encode(wire.AgentToken{Token: fresh})
		}
	})
	ht := newHookTest(t, h, client.HookBudget)
	file := filepath.Join(t.TempDir(), "claude-env.sh")
	ht.envMap["TMUX_PANE"], ht.envMap["CLAUDE_ENV_FILE"] = "%5", file
	reach := func() (hookReach, error) { return ht.reach, nil }
	if err := runHook("SessionStart", strings.NewReader(`{"session_id":"C","source":"startup"}`), reach, paneIn("/tmp/tmux-test/default")); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(file); string(b) != "export WISP_AGENT="+fresh+"\n" {
		t.Errorf("Claude's env file = %q, want wispd's token after its slow answer", b)
	}
}
