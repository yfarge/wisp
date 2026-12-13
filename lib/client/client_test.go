package client_test

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"wisp/lib/client"
	"wisp/lib/client/clienttest"
	"wisp/lib/wire"
)

func versionHandler(v wire.Version) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc(wire.PathHealth, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(wire.Health{OK: true})
	})
	mux.HandleFunc(wire.PathVersion, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(v)
	})
	return mux
}

func thisVersion() wire.Version {
	return wire.Version{Build: wire.ThisBuild(), API: wire.API, MinAPI: wire.MinAPI, PID: 1}
}

func TestHealthAgainstAStub(t *testing.T) {
	p := clienttest.Stub(t, versionHandler(thisVersion()))
	h, err := client.New(p.Socket).Health(context.Background(), time.Second)
	if err != nil || !h.OK {
		t.Fatalf("Health = %+v, %v", h, err)
	}
}

func TestEveryRequestCarriesTheBuildAPIClientAndAgentHeaders(t *testing.T) {
	var mu sync.Mutex
	var seen []http.Header
	h := versionHandler(thisVersion())
	p := clienttest.Stub(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Header.Clone())
		mu.Unlock()
		h.ServeHTTP(w, r)
	}))
	env := map[string]string{wire.EnvAgent: "wa1.a.tok", "AI_AGENT": "claude-code", "TMUX": "/tmp/tmux-501/default,123,0", "TMUX_PANE": "%7"}
	c := client.New(p.Socket, client.WithBuild("b1"), client.WithKind("hook"), client.WithAPI(1),
		client.WithEnv(func(k string) string { return env[k] }))
	if _, err := c.Health(context.Background(), time.Second); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Version(context.Background(), time.Second); err != nil {
		t.Fatal(err)
	}
	// With nothing in the environment, the agent headers are absent.
	bare := client.New(p.Socket, client.WithEnv(func(string) string { return "" }))
	if _, err := bare.Health(context.Background(), time.Second); err != nil {
		t.Fatal(err)
	}
	// A TMUX_PANE without TMUX is no pane: outside tmux it is a stale copy.
	stale := client.New(p.Socket, client.WithEnv(func(k string) string {
		if k == "TMUX_PANE" {
			return "%7"
		}
		return ""
	}))
	if _, err := stale.Health(context.Background(), time.Second); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 4 {
		t.Fatalf("saw %d requests, want 4", len(seen))
	}
	for i, hd := range seen[:2] {
		for k, want := range map[string]string{
			wire.HeaderBuild: "b1", wire.HeaderAPI: "1", wire.HeaderClient: "hook",
			wire.HeaderAgent: "wa1.a.tok", wire.HeaderAIAgent: "1", wire.HeaderTmuxPane: "%7", wire.HeaderTmuxSocket: "/tmp/tmux-501/default",
		} {
			if got := hd.Get(k); got != want {
				t.Errorf("request %d: %s = %q, want %q", i, k, got, want)
			}
		}
	}
	for _, k := range []string{wire.HeaderAgent, wire.HeaderAIAgent, wire.HeaderTmuxPane, wire.HeaderTmuxSocket} {
		if _, ok := seen[2][k]; ok {
			t.Errorf("%s is set with nothing in the environment", k)
		}
		if _, ok := seen[3][k]; ok {
			t.Errorf("%s is set with TMUX_PANE but no TMUX", k)
		}
	}
	if got := seen[2].Get(wire.HeaderBuild); got != wire.ThisBuild() {
		t.Errorf("default build = %q, want %q", got, wire.ThisBuild())
	}
}

func TestNoSocketIsDown(t *testing.T) {
	p := clienttest.Paths(t)
	_, err := client.New(p.Socket).Health(context.Background(), time.Second)
	if !errors.Is(err, client.ErrDown) || !errors.Is(err, client.ErrUnavailable) {
		t.Errorf("err = %v, want ErrDown and ErrUnavailable", err)
	}
	if errors.Is(err, client.ErrTimeout) {
		t.Error("a missing socket is not a timeout")
	}
}

func TestAStaleSocketFileIsDown(t *testing.T) {
	p := clienttest.Paths(t)
	l, err := net.Listen("unix", p.Socket)
	if err != nil {
		t.Fatal(err)
	}
	l.(*net.UnixListener).SetUnlinkOnClose(false)
	_ = l.Close()
	if _, err := os.Stat(p.Socket); err != nil {
		t.Fatalf("the stale socket file is gone: %v", err)
	}
	start := time.Now()
	_, err = client.New(p.Socket).Health(context.Background(), time.Second)
	if !errors.Is(err, client.ErrDown) {
		t.Errorf("err = %v, want ErrDown", err)
	}
	if d := time.Since(start); d > 500*time.Millisecond {
		t.Errorf("took %v: a stale socket must fail at once", d)
	}
}

func TestAHungDaemonTimesOutWithinTheBudget(t *testing.T) {
	release := make(chan struct{})
	p := clienttest.Stub(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
	}))
	t.Cleanup(func() { close(release) })
	start := time.Now()
	_, err := client.New(p.Socket).Health(context.Background(), 50*time.Millisecond)
	if !errors.Is(err, client.ErrTimeout) || !errors.Is(err, client.ErrUnavailable) {
		t.Errorf("err = %v, want ErrTimeout and ErrUnavailable", err)
	}
	if errors.Is(err, client.ErrDown) {
		t.Error("a hung daemon is not down")
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("took %v, want about 50ms", d)
	}
}

func TestUpIsFalseWhenDownAndTrueWhenAnswering(t *testing.T) {
	if client.New(clienttest.Paths(t).Socket).Up(context.Background(), time.Second) {
		t.Error("Up is true with no daemon")
	}
	p := clienttest.Stub(t, versionHandler(thisVersion()))
	if !client.New(p.Socket).Up(context.Background(), time.Second) {
		t.Error("Up is false with a daemon answering")
	}
}

func TestCheckReportsBuildSkew(t *testing.T) {
	v := thisVersion()
	v.Build = "otherbuild"
	p := clienttest.Stub(t, versionHandler(v))
	got, err := client.New(p.Socket, client.WithBuild("mine")).Check(context.Background(), time.Second)
	var skew *client.SkewError
	if !errors.As(err, &skew) {
		t.Fatalf("err = %v, want *SkewError", err)
	}
	if !skew.Compatible() {
		t.Error("a build difference alone is compatible")
	}
	if got.Build != "otherbuild" || skew.DaemonBuild != "otherbuild" || skew.ClientBuild != "mine" {
		t.Errorf("version %+v, skew %+v", got, skew)
	}
	// Same build: no error.
	if _, err := client.New(p.Socket, client.WithBuild("otherbuild")).Check(context.Background(), time.Second); err != nil {
		t.Errorf("same build: %v", err)
	}
}

func TestCheckReportsAPISkew(t *testing.T) {
	v := thisVersion()
	v.MinAPI, v.API = 2, 2
	p := clienttest.Stub(t, versionHandler(v))
	_, err := client.New(p.Socket, client.WithBuild(v.Build)).Check(context.Background(), time.Second)
	var skew *client.SkewError
	if !errors.As(err, &skew) {
		t.Fatalf("err = %v, want *SkewError", err)
	}
	if skew.Compatible() {
		t.Error("API 1 against a daemon serving 2..2 is not compatible")
	}
	if skew.ClientAPI != 1 || skew.DaemonMinAPI != 2 || skew.DaemonAPI != 2 {
		t.Errorf("skew = %+v", skew)
	}
	if skew.Error() == "" {
		t.Error("empty message")
	}
}

func TestA426IsASkewError(t *testing.T) {
	p := clienttest.Stub(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(wire.HeaderBuild, "daemonbuild")
		w.Header().Set(wire.HeaderAPI, "3")
		w.Header().Set(wire.HeaderMinAPI, "2")
		w.WriteHeader(http.StatusUpgradeRequired)
		_ = json.NewEncoder(w).Encode(wire.Error{Code: wire.CodeAPIMismatch, Message: "old client"})
	}))
	err := client.New(p.Socket, client.WithBuild("mine")).Do(context.Background(), time.Second, "GET", "/v1/x", nil, nil)
	var skew *client.SkewError
	if !errors.As(err, &skew) {
		t.Fatalf("err = %v, want *SkewError", err)
	}
	if skew.Compatible() || skew.DaemonBuild != "daemonbuild" || skew.DaemonAPI != 3 || skew.DaemonMinAPI != 2 || skew.ClientBuild != "mine" {
		t.Errorf("skew = %+v", skew)
	}
}

func TestAnErrorReplyIsAWireError(t *testing.T) {
	p := clienttest.Stub(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(wire.Error{Code: wire.CodeNotFound, Message: "no such thing"})
	}))
	err := client.New(p.Socket).Do(context.Background(), time.Second, "GET", "/v1/nope", nil, nil)
	var we *wire.Error
	if !errors.As(err, &we) || we.Code != wire.CodeNotFound {
		t.Fatalf("err = %v, want *wire.Error not_found", err)
	}
	if errors.Is(err, client.ErrUnavailable) {
		t.Error("an error reply is not unavailability")
	}
}

func TestDoSendsAndDecodesJSON(t *testing.T) {
	p := clienttest.Stub(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in map[string]string
		_ = json.NewDecoder(r.Body).Decode(&in)
		if r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" {
			http.Error(w, "bad", 400)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"echo": in["say"]})
	}))
	var out map[string]string
	err := client.New(p.Socket).Do(context.Background(), time.Second, "POST", "/v1/echo", map[string]string{"say": "hi"}, &out)
	if err != nil || out["echo"] != "hi" {
		t.Errorf("out = %v, err = %v", out, err)
	}
}

func TestStubSocketIsInTheTestsFolder(t *testing.T) {
	p := clienttest.Paths(t)
	if len(p.Socket) > client.MaxSocketPath {
		t.Errorf("socket path is %d bytes", len(p.Socket))
	}
	if filepath.Base(p.Socket) != "wispd.sock" {
		t.Errorf("socket = %q", p.Socket)
	}
}

func TestADaemonThatDiesMidCallIsDown(t *testing.T) {
	p := clienttest.Stub(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		_ = conn.Close()
	}))
	_, err := client.New(p.Socket).Health(context.Background(), time.Second)
	if !errors.Is(err, client.ErrDown) || !errors.Is(err, client.ErrUnavailable) {
		t.Errorf("err = %v, want ErrDown and ErrUnavailable", err)
	}
}

func TestNoKindSendsNoClientHeader(t *testing.T) {
	var got http.Header
	p := clienttest.Stub(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		_ = json.NewEncoder(w).Encode(wire.Health{OK: true})
	}))
	if _, err := client.New(p.Socket).Health(context.Background(), time.Second); err != nil {
		t.Fatal(err)
	}
	if _, ok := got[wire.HeaderClient]; ok {
		t.Errorf("%s is set with no kind", wire.HeaderClient)
	}
}

func TestSkewErrorSaysWhatEndsTheSkew(t *testing.T) {
	for _, e := range []*client.SkewError{
		{ClientBuild: "mine", DaemonBuild: "theirs", ClientAPI: 1, DaemonMinAPI: 1, DaemonAPI: 1},
		{ClientBuild: "mine", DaemonBuild: "theirs", ClientAPI: 1, DaemonMinAPI: 2, DaemonAPI: 2},
	} {
		msg := e.Error()
		if strings.Contains(msg, "daemon restart") {
			t.Errorf("%q names wisp daemon restart, which doesn't exist", msg)
		}
		if !strings.Contains(msg, "theirs") || !strings.Contains(msg, "mine") {
			t.Errorf("%q doesn't name both builds", msg)
		}
		if !strings.HasSuffix(msg, client.SkewAdvice("", "")) {
			t.Errorf("%q doesn't end with the advice for an unknown launchd program", msg)
		}
	}
}

func TestSkewAdviceDependsOnWhatLaunchdRuns(t *testing.T) {
	same := client.SkewAdvice("/bin/wisp", "/bin/wisp")
	if !strings.Contains(same, "by itself") || !strings.Contains(same, "11 s") || strings.Contains(same, "install") {
		t.Errorf("launchd runs this wisp: %q", same)
	}
	other := client.SkewAdvice("/old/wisp", "/bin/wisp")
	for _, want := range []string{"/old/wisp", "/bin/wisp", "wisp daemon install"} {
		if !strings.Contains(other, want) {
			t.Errorf("launchd runs another wisp: %q lacks %q", other, want)
		}
	}
	if unknown := client.SkewAdvice("", "/bin/wisp"); !strings.Contains(unknown, "by itself") || !strings.Contains(unknown, "wisp daemon install") {
		t.Errorf("launchd's program unknown: %q", unknown)
	}
}

func TestEveryRequestCarriesTheCwd(t *testing.T) {
	var mu sync.Mutex
	var seen []http.Header
	h := versionHandler(thisVersion())
	p := clienttest.Stub(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Header.Clone())
		mu.Unlock()
		h.ServeHTTP(w, r)
	}))
	ctx := context.Background()
	for _, c := range []*client.Client{
		client.New(p.Socket, client.WithCwd("/work/acme")),
		client.New(p.Socket, client.WithCwd("")),
		client.New(p.Socket),
	} {
		if _, err := c.Health(ctx, time.Second); err != nil {
			t.Fatal(err)
		}
		if _, err := c.Version(ctx, time.Second); err != nil {
			t.Fatal(err)
		}
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 6 {
		t.Fatalf("saw %d requests, want 6", len(seen))
	}
	for i, want := range []string{"/work/acme", "/work/acme", "", "", wd, wd} {
		got, ok := seen[i][wire.HeaderCwd]
		if want == "" {
			if ok {
				t.Errorf("request %d sends %s = %q, want none", i, wire.HeaderCwd, got)
			}
			continue
		}
		if len(got) != 1 || got[0] != want {
			t.Errorf("request %d: %s = %q, want %q", i, wire.HeaderCwd, got, want)
		}
	}
}
