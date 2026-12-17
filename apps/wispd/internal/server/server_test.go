package server_test

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"wisp/apps/wispd/internal/caller"
	"wisp/apps/wispd/internal/server"
	"wisp/lib/client"
	"wisp/lib/client/clienttest"
	"wisp/lib/common/actor"
	"wisp/lib/wire"
)

const budget = 2 * time.Second

// agent1 and agent7 are agents' qids, as tokens carry.
const (
	agent1 = "qid::agent:00000000-0000-7000-8000-000000000001"
	agent7 = "qid::agent:00000000-0000-7000-8000-000000000007"
)

// logs collects a server's log lines.
type logs struct {
	mu    sync.Mutex
	lines []string
}

func (l *logs) logf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
}

func (l *logs) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.lines, "\n")
}

func config(l *logs) server.Config {
	return server.Config{
		Build:   "b-daemon",
		UID:     os.Getuid(),
		PID:     os.Getpid(),
		Started: time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC),
		Exe:     "/opt/wisp/bin/wisp",
		Logf:    l.logf,
	}
}

// serve runs s on a socket of the test's own until the test ends. It returns
// the socket and stop, which ends Serve's context and returns Serve's result,
// or an error when Serve takes longer than wait to return.
func serve(t *testing.T, s *server.Server) (socket string, stop func(wait time.Duration) error) {
	t.Helper()
	p := clienttest.Paths(t)
	ln, err := net.Listen("unix", p.Socket)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx, ln) }()
	var once sync.Once
	var result error
	stop = func(wait time.Duration) error {
		once.Do(func() {
			cancel()
			select {
			case result = <-done:
			case <-time.After(wait):
				result = fmt.Errorf("after %v, Serve still hadn't returned", wait)
			}
		})
		return result
	}
	t.Cleanup(func() {
		if err := stop(10 * time.Second); err != nil {
			t.Error(err)
		}
	})
	return p.Socket, stop
}

// noEnv keeps the test's own WISP_AGENT and TMUX_PANE out of its requests.
func noEnv(string) string { return "" }

// raw calls path on socket with headers and returns the reply, body read.
func raw(t *testing.T, socket, path string, headers map[string]string) (*http.Response, string) {
	t.Helper()
	hc := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		},
	}}
	req, err := http.NewRequest(http.MethodGet, "http://wispd"+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := hc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, string(body)
}

func wireCode(err error) string {
	var we *wire.Error
	if errors.As(err, &we) {
		return we.Code
	}
	return ""
}

func TestHealthAnswersTheOwner(t *testing.T) {
	socket, _ := serve(t, server.New(config(&logs{})))
	h, err := client.New(socket, client.WithEnv(noEnv)).Health(context.Background(), budget)
	if err != nil || !h.OK {
		t.Fatalf("Health = %+v, %v", h, err)
	}
}

func TestVersionNamesTheBuildAndProcess(t *testing.T) {
	cfg := config(&logs{})
	socket, _ := serve(t, server.New(cfg))
	v, err := client.New(socket, client.WithEnv(noEnv)).Version(context.Background(), budget)
	if err != nil {
		t.Fatal(err)
	}
	want := wire.Version{Build: "b-daemon", API: wire.API, MinAPI: wire.MinAPI, PID: cfg.PID, Started: cfg.Started, Exe: cfg.Exe}
	if !v.Started.Equal(want.Started) {
		t.Fatalf("Started = %v, want %v", v.Started, want.Started)
	}
	v.Started = want.Started
	if v != want {
		t.Fatalf("Version = %+v, want %+v", v, want)
	}
}

func TestEveryReplyCarriesTheDaemonsBuildAndAPI(t *testing.T) {
	ok := config(&logs{})
	notOwner := config(&logs{})
	notOwner.UID = os.Getuid() + 1
	okSocket, _ := serve(t, server.New(ok))
	refusedSocket, _ := serve(t, server.New(notOwner))

	api := strconv.Itoa(wire.API)
	for _, tc := range []struct {
		name, socket, path, clientAPI string
		status                        int
	}{
		{"200", okSocket, wire.PathHealth, api, http.StatusOK},
		{"403", refusedSocket, wire.PathHealth, api, http.StatusForbidden},
		{"404", okSocket, "/v1/nothing-here", api, http.StatusNotFound},
		{"426", okSocket, "/v1/nothing-here", "0", http.StatusUpgradeRequired},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp, body := raw(t, tc.socket, tc.path, map[string]string{wire.HeaderAPI: tc.clientAPI})
			if resp.StatusCode != tc.status {
				t.Fatalf("status = %d, want %d (%s)", resp.StatusCode, tc.status, body)
			}
			for k, want := range map[string]string{
				wire.HeaderBuild:  "b-daemon",
				wire.HeaderAPI:    strconv.Itoa(wire.API),
				wire.HeaderMinAPI: strconv.Itoa(wire.MinAPI),
			} {
				if got := resp.Header.Get(k); got != want {
					t.Errorf("%s = %q, want %q", k, got, want)
				}
			}
		})
	}
}

func TestACallerWithAnotherUIDIsRefused(t *testing.T) {
	l := &logs{}
	cfg := config(l)
	cfg.UID = os.Getuid() + 1
	s := server.New(cfg)
	var ran atomic.Bool
	s.Handle("/v1/test", http.HandlerFunc(func(http.ResponseWriter, *http.Request) { ran.Store(true) }))
	socket, _ := serve(t, s)

	tok, _, err := actor.Issue(agent7, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	c := client.New(socket, client.WithEnv(func(k string) string {
		if k == wire.EnvAgent {
			return tok
		}
		return ""
	}))
	if _, err := c.Health(context.Background(), budget); wireCode(err) != wire.CodeNotOwner {
		t.Fatalf("Health = %v, want %s", err, wire.CodeNotOwner)
	}
	err = c.Do(context.Background(), budget, http.MethodGet, "/v1/test", nil, nil)
	if wireCode(err) != wire.CodeNotOwner {
		t.Fatalf("GET /v1/test = %v, want %s", err, wire.CodeNotOwner)
	}
	if ran.Load() {
		t.Fatal("the route's handler ran for a caller that isn't the owner")
	}
	out := l.String()
	for _, want := range []string{"uid " + strconv.Itoa(os.Getuid()), "pid " + strconv.Itoa(os.Getpid()), agent7} {
		if !strings.Contains(out, want) {
			t.Errorf("log doesn't name %q:\n%s", want, out)
		}
	}
	if _, secret, _ := actor.Parse(tok); strings.Contains(out, secret) {
		t.Errorf("log prints the token's secret:\n%s", out)
	}
}

func TestAPeerThatCantBeReadIsRefused(t *testing.T) {
	l := &logs{}
	cfg := config(l)
	cfg.PeerOf = func(net.Conn) (caller.Peer, error) { return caller.Peer{}, errors.New("no credentials") }
	socket, _ := serve(t, server.New(cfg))
	_, err := client.New(socket, client.WithEnv(noEnv)).Health(context.Background(), budget)
	if wireCode(err) != wire.CodeNotOwner {
		t.Fatalf("Health = %v, want %s", err, wire.CodeNotOwner)
	}
	if !strings.Contains(l.String(), "no credentials") {
		t.Errorf("log doesn't say why:\n%s", l.String())
	}
}

func TestAClientOutsideTheAPIRangeGets426(t *testing.T) {
	s := server.New(config(&logs{}))
	var ran atomic.Bool
	s.Handle("/v1/test", http.HandlerFunc(func(http.ResponseWriter, *http.Request) { ran.Store(true) }))
	socket, _ := serve(t, s)

	for _, api := range []int{0, wire.API + 1} {
		c := client.New(socket, client.WithAPI(api), client.WithBuild("b-client"), client.WithEnv(noEnv))
		err := c.Do(context.Background(), budget, http.MethodGet, "/v1/test", nil, nil)
		var skew *client.SkewError
		if !errors.As(err, &skew) {
			t.Fatalf("API %d: err = %v, want a *client.SkewError", api, err)
		}
		want := client.SkewError{ClientBuild: "b-client", DaemonBuild: "b-daemon", ClientAPI: api, DaemonMinAPI: wire.MinAPI, DaemonAPI: wire.API}
		if *skew != want {
			t.Errorf("API %d: SkewError = %+v, want %+v", api, *skew, want)
		}
	}
	// A request without the header is outside the range too.
	if resp, body := raw(t, socket, "/v1/test", nil); resp.StatusCode != http.StatusUpgradeRequired || !strings.Contains(body, wire.CodeAPIMismatch) {
		t.Fatalf("no Wisp-API: %d %s, want 426 %s", resp.StatusCode, body, wire.CodeAPIMismatch)
	}
	if ran.Load() {
		t.Fatal("the route's handler ran for a client outside the API range")
	}
}

func TestHealthAndVersionAnswerAnyAPI(t *testing.T) {
	socket, _ := serve(t, server.New(config(&logs{})))
	c := client.New(socket, client.WithAPI(99), client.WithEnv(noEnv))
	if h, err := c.Health(context.Background(), budget); err != nil || !h.OK {
		t.Fatalf("Health = %+v, %v", h, err)
	}
	if v, err := c.Version(context.Background(), budget); err != nil || v.Build != "b-daemon" {
		t.Fatalf("Version = %+v, %v", v, err)
	}
}

func TestHandlersSeeTheCallersEvidence(t *testing.T) {
	s := server.New(config(&logs{}))
	got := make(chan caller.Evidence, 1)
	s.Handle("/v1/test", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ev, ok := caller.FromContext(r.Context())
		if !ok {
			http.Error(w, "no evidence", http.StatusInternalServerError)
			return
		}
		got <- ev
		_, _ = io.WriteString(w, "{}")
	}))
	socket, _ := serve(t, s)

	tok, hash, err := actor.Issue(agent1, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]string{wire.EnvAgent: tok, "TMUX": "/tmp/tmux-501/default,1,0", "TMUX_PANE": "%3"}
	c := client.New(socket, client.WithKind("cli"), client.WithEnv(func(k string) string { return env[k] }))
	if err := c.Do(context.Background(), budget, http.MethodGet, "/v1/test", nil, nil); err != nil {
		t.Fatal(err)
	}
	ev := <-got
	if want := (caller.Peer{UID: os.Getuid(), PID: os.Getpid()}); ev.Peer != want {
		t.Errorf("Peer = %+v, want %+v", ev.Peer, want)
	}
	if ev.Client != "cli" || ev.TmuxPane != "%3" || ev.TmuxSocket != "/tmp/tmux-501/default" {
		t.Errorf("Client, TmuxPane, TmuxSocket = %q, %q, %q; want cli, %%3, /tmp/tmux-501/default", ev.Client, ev.TmuxPane, ev.TmuxSocket)
	}
	if ev.Token.AgentID != agent1 || !ev.Token.Matches(hash) {
		t.Errorf("Token = %v, want agent-1 matching its hash", ev.Token)
	}
}

func TestUnknownPathIsNotFound(t *testing.T) {
	socket, _ := serve(t, server.New(config(&logs{})))
	err := client.New(socket, client.WithEnv(noEnv)).Do(context.Background(), budget, http.MethodGet, "/v1/nothing-here", nil, nil)
	if wireCode(err) != wire.CodeNotFound {
		t.Fatalf("err = %v, want %s", err, wire.CodeNotFound)
	}
}

func TestServeEndsWhenItsContextEnds(t *testing.T) {
	cfg := config(&logs{})
	cfg.ShutdownGrace = 100 * time.Millisecond
	s := server.New(cfg)

	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	blocked := make(chan struct{})
	s.Handle("/v1/stuck", http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		close(blocked)
		<-release // ignores its context: only the grace period ends it
	}))
	streaming := make(chan struct{})
	ended := make(chan struct{})
	s.Handle("/v1/stream", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(streaming)
		<-r.Context().Done()
		close(ended)
	}))
	socket, stop := serve(t, s)

	c := client.New(socket, client.WithEnv(noEnv))
	go func() { _ = c.Do(context.Background(), 10*time.Second, http.MethodGet, "/v1/stuck", nil, nil) }()
	go func() { _ = c.Do(context.Background(), 10*time.Second, http.MethodGet, "/v1/stream", nil, nil) }()
	for _, ch := range []chan struct{}{blocked, streaming} {
		select {
		case <-ch:
		case <-time.After(budget):
			t.Fatal("the requests never reached their handlers")
		}
	}

	if err := stop(time.Second); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ended:
	case <-time.After(time.Second):
		t.Fatal("a request's context didn't end with Serve's")
	}
}

func TestRoutesSeeTheirPatternAndPathValues(t *testing.T) {
	s := server.New(config(&logs{}))
	type seen struct{ pattern, id string }
	got := make(chan seen, 1)
	s.Handle("GET /v1/test/{id}", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got <- seen{r.Pattern, r.PathValue("id")}
		_, _ = io.WriteString(w, "{}")
	}))
	socket, _ := serve(t, s)
	if err := client.New(socket, client.WithEnv(noEnv)).Do(context.Background(), budget, http.MethodGet, "/v1/test/a1", nil, nil); err != nil {
		t.Fatal(err)
	}
	if g := <-got; g != (seen{"GET /v1/test/{id}", "a1"}) {
		t.Fatalf("Pattern, PathValue(id) = %q, %q; want %q, %q", g.pattern, g.id, "GET /v1/test/{id}", "a1")
	}
}

func TestAWrongMethodIsNotFound(t *testing.T) {
	s := server.New(config(&logs{}))
	var ran atomic.Bool
	s.Handle("GET /v1/test", http.HandlerFunc(func(http.ResponseWriter, *http.Request) { ran.Store(true) }))
	socket, _ := serve(t, s)
	err := client.New(socket, client.WithEnv(noEnv)).Do(context.Background(), budget, http.MethodPost, "/v1/test", nil, nil)
	if wireCode(err) != wire.CodeNotFound {
		t.Fatalf("POST /v1/test = %v, want %s", err, wire.CodeNotFound)
	}
	if ran.Load() {
		t.Fatal("the GET route's handler ran for a POST")
	}
}

func TestRestartIsAcceptedAndNamesTheCallersPID(t *testing.T) {
	cfg := config(&logs{})
	asked := make(chan int, 1)
	cfg.Restart = func(pid int) { asked <- pid }
	socket, _ := serve(t, server.New(cfg))
	c := client.New(socket, client.WithEnv(noEnv))

	var reply map[string]any
	if err := c.Do(context.Background(), budget, http.MethodPost, wire.PathRestart, nil, &reply); err != nil {
		t.Fatal(err)
	}
	if len(reply) != 0 {
		t.Errorf("reply = %v, want {}", reply)
	}
	if pid := <-asked; pid != os.Getpid() {
		t.Errorf("Restart got pid %d, want the caller's, %d", pid, os.Getpid())
	}
	if err := c.Do(context.Background(), budget, http.MethodGet, wire.PathRestart, nil, nil); wireCode(err) != wire.CodeNotFound {
		t.Errorf("GET %s = %v, want %s", wire.PathRestart, err, wire.CodeNotFound)
	}
}

func TestRestartAnswers202(t *testing.T) {
	cfg := config(&logs{})
	cfg.Restart = func(int) {}
	s := server.New(cfg)
	socket, _ := serve(t, s)
	hc := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		},
	}}
	req, err := http.NewRequest(http.MethodPost, "http://wispd"+wire.PathRestart, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(wire.HeaderAPI, strconv.Itoa(wire.API))
	resp, err := hc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusAccepted || strings.TrimSpace(string(body)) != "{}" {
		t.Fatalf("reply = %d %q, want 202 {}", resp.StatusCode, body)
	}
}

func TestWithoutRestartThereIsNoRestartRoute(t *testing.T) {
	socket, _ := serve(t, server.New(config(&logs{})))
	err := client.New(socket, client.WithEnv(noEnv)).Do(context.Background(), budget, http.MethodPost, wire.PathRestart, nil, nil)
	if wireCode(err) != wire.CodeNotFound {
		t.Fatalf("err = %v, want %s", err, wire.CodeNotFound)
	}
}

// A refusal reaches a client whose request is large, as a start carrying
// a big environment is: wispd reads the body it doesn't use, so the
// client's write of it doesn't fail on a closed connection and hide the
// reason (a broken pipe, or "socket is not connected" on macOS). So for
// the owner check's 403, the API check's 426, and a route's own refusal.
func TestARefusalReachesAClientWithALargeRequest(t *testing.T) {
	big := wire.RunCommand{Env: []string{"BIG=" + strings.Repeat("x", 16<<10)}}
	refuses := func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"code":"`+wire.CodeNotOwner+`","message":"the route refused"}`)
	}
	notOwner := config(&logs{})
	notOwner.UID = os.Getuid() + 1
	for _, tc := range []struct {
		name string
		cfg  server.Config
		opts []client.Option
		ok   func(error) bool
	}{
		{"403", notOwner, nil, func(err error) bool { return wireCode(err) == wire.CodeNotOwner }},
		{"426", config(&logs{}), []client.Option{client.WithAPI(0)}, func(err error) bool {
			var skew *client.SkewError
			return errors.As(err, &skew)
		}},
		{"route", config(&logs{}), nil, func(err error) bool {
			var we *wire.Error
			return errors.As(err, &we) && we.Message == "the route refused"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := server.New(tc.cfg)
			s.Handle("POST /v1/test", http.HandlerFunc(refuses))
			socket, _ := serve(t, s)
			c := client.New(socket, append([]client.Option{client.WithEnv(noEnv)}, tc.opts...)...)
			for range 50 { // the client's write races the server's close
				if err := c.Do(context.Background(), budget, http.MethodPost, "/v1/test", big, nil); !tc.ok(err) {
					t.Fatalf("POST /v1/test = %v, want the refusal", err)
				}
			}
		})
	}
}

// A connection that never finishes its request's header is closed after
// ReadHeaderTimeout, so it can't hold a connection open for good. A
// stream, once its header is read, stays open past that timeout.
func TestAPartialHeaderIsClosedAfterTheHeaderTimeout(t *testing.T) {
	cfg := config(&logs{})
	cfg.ReadHeaderTimeout = 100 * time.Millisecond
	s := server.New(cfg)
	s.Handle("/v1/stream", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, line := range []string{"one\n", "two\n"} {
			_, _ = io.WriteString(w, line)
			w.(http.Flusher).Flush()
			time.Sleep(300 * time.Millisecond)
		}
	}))
	socket, _ := serve(t, s)

	conn, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := io.WriteString(conn, "GET /v1/health HTTP/1.1\r\nHost: wispd\r\n"); err != nil {
		t.Fatal(err)
	}
	if err := conn.SetReadDeadline(time.Now().Add(budget)); err != nil {
		t.Fatal(err)
	}
	if got, err := io.ReadAll(conn); err != nil {
		t.Errorf("reading a connection with a partial header: %q, %v; want it closed", got, err)
	}

	_, got := raw(t, socket, "/v1/stream", map[string]string{wire.HeaderAPI: strconv.Itoa(wire.API)})
	if got != "one\ntwo\n" {
		t.Errorf("the stream gave %q, want both lines past the header timeout", got)
	}
}
