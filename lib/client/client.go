package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/wire"
)

// What each caller waits for one call, from dialing to reading the reply.
//
// RouterBudget is long enough for a busy machine: with every core busy,
// wispd's answer to the router took up to about 220 ms, and a miss makes
// Claude ask the user about the tool call. wispd answers in about 1 ms
// when the machine isn't busy, so the wait is only paid when it is. A
// SessionStart hook with Claude's env file waits RouterBudget too, for the
// event and then for Claude's token, since a miss leaves Claude with no
// token; every other hook waits HookBudget.
const (
	HookBudget    = 30 * time.Millisecond
	RouterBudget  = time.Second
	ProbeBudget   = 300 * time.Millisecond
	CommandBudget = 2 * time.Second
	// StartBudget is what a command that starts a run waits for wispd's
	// answer: its checks, which read git for each worktree, then the
	// start. wispd answers within wire.StartWithin, so the client never
	// gives up on a start that then goes on.
	StartBudget = wire.StartWithin + 30*time.Second
)

// Option changes a Client.
type Option func(*Client)

// WithBuild sets the build the client reports. wire.ThisBuild() by default.
func WithBuild(build string) Option { return func(c *Client) { c.build = build } }

// WithKind sets the Wisp-Client header: cli, hook, router or picker.
func WithKind(kind string) Option { return func(c *Client) { c.kind = kind } }

// WithEnv sets where WISP_AGENT, AI_AGENT, TMUX and TMUX_PANE come from. os.Getenv by default.
func WithEnv(getenv func(string) string) Option { return func(c *Client) { c.getenv = getenv } }

// WithAPI sets the API the client speaks, for tests of an older or newer client.
func WithAPI(api int) Option { return func(c *Client) { c.api = api } }

// WithCwd sets the folder sent as Wisp-Cwd. os.Getwd() by default; "" sends none.
func WithCwd(cwd string) Option { return func(c *Client) { c.cwd = cwd } }

// Client calls wispd on its socket. A call never retries; only Ensure asks
// again, and has launchd start the daemon.
type Client struct {
	socket string
	build  string
	kind   string
	api    int
	getenv func(string) string
	cwd    string
	clock  Clock
}

// New returns a client for the daemon listening on socket.
func New(socket string, opts ...Option) *Client {
	c := &Client{socket: socket, build: wire.ThisBuild(), api: wire.API, getenv: os.Getenv, clock: realClock{}}
	c.cwd, _ = os.Getwd()
	for _, o := range opts {
		o(c)
	}
	return c
}

// Health asks whether the daemon is serving.
func (c *Client) Health(ctx context.Context, budget time.Duration) (wire.Health, error) {
	var h wire.Health
	err := c.Do(ctx, budget, http.MethodGet, wire.PathHealth, nil, &h)
	return h, err
}

// Version asks which build and API the daemon runs.
func (c *Client) Version(ctx context.Context, budget time.Duration) (wire.Version, error) {
	var v wire.Version
	err := c.Do(ctx, budget, http.MethodGet, wire.PathVersion, nil, &v)
	return v, err
}

// Up reports whether the daemon answers health within the budget.
func (c *Client) Up(ctx context.Context, budget time.Duration) bool {
	h, err := c.Health(ctx, budget)
	return err == nil && h.OK
}

// Check is Version, then a *SkewError (with the version) when the build or API differs.
func (c *Client) Check(ctx context.Context, budget time.Duration) (wire.Version, error) {
	v, err := c.Version(ctx, budget)
	if err != nil {
		return v, err
	}
	if v.Build != c.build || !wire.Accepts(v.MinAPI, v.API, c.api) {
		return v, &SkewError{ClientBuild: c.build, DaemonBuild: v.Build, ClientAPI: c.api, DaemonMinAPI: v.MinAPI, DaemonAPI: v.API}
	}
	return v, nil
}

// Do sends one JSON request within budget and decodes the reply into out;
// a budget of 0 has no cap, and waits for as long as ctx does. A 426 is a
// *SkewError; any other non-2xx reply is a *wire.Error.
func (c *Client) Do(ctx context.Context, budget time.Duration, method, path string, in, out any) error {
	_, err := c.do(ctx, budget, method, path, nil, in, out)
	return err
}

// Build is the build the client reports, and expects of wispd.
func (c *Client) Build() string { return c.build }

// reply is what do read of a reply besides its body: its status, zero
// when no reply came.
type reply struct {
	status int
}

// do is Do, with header's fields added to the request's, and gives what
// it read of the reply.
func (c *Client) do(ctx context.Context, budget time.Duration, method, path string, header http.Header, in, out any) (rep reply, err error) {
	if budget > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, budget)
		defer cancel()
	}

	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return rep, fmt.Errorf("encode request: %w", err)
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://wispd"+path, body)
	if err != nil {
		return rep, err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	c.setHeaders(req)
	for name, values := range header {
		req.Header[name] = values
	}

	resp, err := c.http().Do(req)
	if err != nil {
		return rep, classify(err)
	}
	defer resp.Body.Close()
	rep = reply{status: resp.StatusCode}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return rep, classify(err)
	}

	if resp.StatusCode == http.StatusUpgradeRequired {
		return rep, c.skew(resp)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var we wire.Error
		if json.Unmarshal(data, &we) != nil || we.Code == "" {
			we = wire.Error{Code: wire.CodeInternal, Message: fmt.Sprintf("%s %s: status %d", method, path, resp.StatusCode)}
		}
		return rep, &we
	}
	if out == nil {
		return rep, nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return rep, fmt.Errorf("decode reply to %s %s: %w", method, path, err)
	}
	return rep, nil
}

func (c *Client) setHeaders(req *http.Request) {
	req.Header.Set(wire.HeaderBuild, c.build)
	req.Header.Set(wire.HeaderAPI, strconv.Itoa(c.api))
	if c.kind != "" {
		req.Header.Set(wire.HeaderClient, c.kind)
	}
	if c.cwd != "" {
		req.Header.Set(wire.HeaderCwd, c.cwd)
	}
	if agent := c.getenv(wire.EnvAgent); agent != "" {
		req.Header.Set(wire.HeaderAgent, agent)
	}
	if c.getenv(actor.EnvAIAgent) != "" {
		req.Header.Set(wire.HeaderAIAgent, "1")
	}
	// Inside tmux only: a TMUX_PANE without TMUX is a stale copy. The
	// server's socket goes with the pane, whose id another server reuses.
	if tm := c.getenv("TMUX"); tm != "" {
		socket, _, _ := strings.Cut(tm, ",")
		req.Header.Set(wire.HeaderTmuxSocket, socket)
		if pane := c.getenv("TMUX_PANE"); pane != "" {
			req.Header.Set(wire.HeaderTmuxPane, pane)
		}
	}
}

// skew reads the daemon's build and API from a 426 reply's headers.
func (c *Client) skew(resp *http.Response) *SkewError {
	num := func(h string) int { n, _ := strconv.Atoi(resp.Header.Get(h)); return n }
	return &SkewError{
		ClientBuild:  c.build,
		DaemonBuild:  resp.Header.Get(wire.HeaderBuild),
		ClientAPI:    c.api,
		DaemonMinAPI: num(wire.HeaderMinAPI),
		DaemonAPI:    num(wire.HeaderAPI),
	}
}

// http returns a client with its own connection: clients are short-lived processes.
func (c *Client) http() *http.Client {
	return &http.Client{Transport: &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", c.socket)
		},
	}}
}

// classify turns a transport error into ErrDown, ErrTimeout or ErrUnavailable
// when it is one. The caller's own cancellation stays as it is, and so do
// errors like EACCES and ENOTDIR, which mean the socket's path is wrong.
func classify(err error) error {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("%w (%v)", ErrTimeout, err)
	case errors.Is(err, syscall.ENOENT), errors.Is(err, syscall.ECONNREFUSED),
		// The daemon went away while we connected or after: it died or restarted.
		errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF),
		errors.Is(err, syscall.ECONNRESET), errors.Is(err, syscall.EPIPE):
		return fmt.Errorf("%w (%v)", ErrDown, err)
	case errors.Is(err, syscall.EAGAIN):
		// The daemon's listen backlog is full: it's there, but can't take the call now.
		return fmt.Errorf("%w (%v)", ErrUnavailable, err)
	}
	return err
}
