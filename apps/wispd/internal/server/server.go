// Package server is wispd's HTTP server on its Unix socket. It serves only
// the owner's uid, tells every client its build and API, and hands each
// route the caller's evidence.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"time"

	"wisp/apps/wispd/internal/caller"
	"wisp/lib/wire"
)

// defaultShutdownGrace is how long Serve waits for requests to finish once its context ends.
const defaultShutdownGrace = 5 * time.Second

// defaultReadHeaderTimeout is how long a connection has to send its
// request's header before the server closes it, so a client that stops
// partway doesn't hold a connection for good. A client sends its header
// as soon as it connects, so this is well above any client's budget. Only
// the header is timed: a stream such as the picker's watch stays open for
// good, so the server sets no ReadTimeout or WriteTimeout.
const defaultReadHeaderTimeout = 10 * time.Second

// Config is what the server says about the daemon, and whom it serves.
type Config struct {
	Build         string
	UID, PID      int // the daemon's; every other uid is refused
	Started       time.Time
	Exe           string
	PeerOf        func(net.Conn) (caller.Peer, error) // caller.PeerOf by default
	ShutdownGrace time.Duration                       // 5 s by default
	// ReadHeaderTimeout is how long a connection has to send its request's
	// header: 10 s by default (defaultReadHeaderTimeout).
	ReadHeaderTimeout time.Duration
	Logf              func(format string, args ...any) // logs nothing by default
	// Restart, when set, serves POST /v1/restart: the reply is 202 {}, then
	// Restart is called with the caller's pid. It must not block.
	Restart func(peerPID int)
}

// Server serves health, version, restart when Config.Restart is set, and the
// routes added with Handle.
type Server struct {
	cfg Config
	mux *http.ServeMux
}

// New returns a server that answers health and version.
func New(cfg Config) *Server {
	if cfg.PeerOf == nil {
		cfg.PeerOf = caller.PeerOf
	}
	if cfg.ShutdownGrace <= 0 {
		cfg.ShutdownGrace = defaultShutdownGrace
	}
	if cfg.ReadHeaderTimeout <= 0 {
		cfg.ReadHeaderTimeout = defaultReadHeaderTimeout
	}
	if cfg.Logf == nil {
		cfg.Logf = func(string, ...any) {}
	}
	s := &Server{cfg: cfg, mux: http.NewServeMux()}
	s.mux.HandleFunc(wire.PathHealth, s.health)
	s.mux.HandleFunc(wire.PathVersion, s.version)
	if cfg.Restart != nil {
		s.mux.HandleFunc(http.MethodPost+" "+wire.PathRestart, s.restart)
	}
	return s
}

// Handle adds a route. Routes other than health and version get the API check.
// 7b's endpoints come in here.
func (s *Server) Handle(pattern string, h http.Handler) { s.mux.Handle(pattern, h) }

// Handler answers every request in order: the reply headers, the owner
// check, the API check (except for health and version), the caller's
// evidence into the context, then the route. The body is read to its end
// after each (readsBody).
func (s *Server) Handler() http.Handler {
	return readsBody(s.withHeaders(s.ownerOnly(s.checkAPI(s.withEvidence(http.HandlerFunc(s.route))))))
}

// Serve runs until ctx ends, then shuts down within ShutdownGrace. Every
// request's context derives from ctx, so streams added later end with it.
// It returns nil once ctx ends, or the error that stopped it serving sooner.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	srv := &http.Server{
		Handler:           s.Handler(),
		BaseContext:       func(net.Listener) context.Context { return ctx },
		ConnContext:       s.connContext,
		ReadHeaderTimeout: s.cfg.ReadHeaderTimeout,
	}
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()

	select {
	case err := <-served:
		return err
	case <-ctx.Done():
	}
	grace, cancel := context.WithTimeout(context.Background(), s.cfg.ShutdownGrace)
	defer cancel()
	if err := srv.Shutdown(grace); err != nil {
		s.cfg.Logf("requests still running %v after shutdown began; closing their connections", s.cfg.ShutdownGrace)
		_ = srv.Close()
	}
	if err := <-served; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, wire.Health{OK: true})
}

func (s *Server) version(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.Version())
}

// Version is what GET /v1/version answers, and /v1/doctor reports.
func (s *Server) Version() wire.Version {
	return wire.Version{
		Build:   s.cfg.Build,
		API:     wire.API,
		MinAPI:  wire.MinAPI,
		PID:     s.cfg.PID,
		Started: s.cfg.Started,
		Exe:     s.cfg.Exe,
	}
}

// route sends the request to its handler, or answers 404 not_found. A path
// registered for another method gets the same JSON 404, never the mux's
// plain-text 405. It dispatches through the mux's ServeHTTP, the only call
// that sets r.Pattern and the path values.
func (s *Server) route(w http.ResponseWriter, r *http.Request) {
	if _, pattern := s.mux.Handler(r); pattern == "" {
		writeError(w, http.StatusNotFound, wire.CodeNotFound, "no route for "+r.Method+" "+r.URL.Path)
		return
	}
	s.mux.ServeHTTP(w, r)
}

// restart answers 202 {}, then asks the daemon to restart. The reply goes
// out before the server stops: Serve's shutdown waits for this request.
func (s *Server) restart(w http.ResponseWriter, r *http.Request) {
	p, _ := peerOf(r) // ownerOnly has already refused a peer it couldn't read
	writeJSON(w, http.StatusAccepted, struct{}{})
	s.cfg.Restart(p.PID)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, wire.Error{Code: code, Message: message})
}
