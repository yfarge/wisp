package api

import (
	"encoding/json"
	"net/http"
	"sync/atomic"
	"time"

	"wisp/apps/wispd/internal/compose"
	"wisp/apps/wispd/internal/hooks"
	"wisp/apps/wispd/internal/runner"
	"wisp/apps/wispd/internal/server"
	"wisp/lib/common/errs"
	"wisp/lib/domain-orchestration/view"
	"wisp/lib/domain-platform-events/consumer"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-session/snapshot"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
	"wisp/lib/wire"
)

// Deps are what the routes read from.
type Deps struct {
	Store  *sqlite.Store
	Config func() compose.Config // the config in force
	// LoadConfig reads config.toml again: a command loads it per request,
	// so a run uses the config as it is when it starts. warnings are its
	// warnings, a line each, which a command says on stderr.
	LoadConfig func() (cfg compose.Config, warnings []string, err error)
	// LegacyDir is the folder of the old JSON records, which POST
	// /v1/import imports (task.LegacyDir); "" for none.
	LegacyDir string
	// StartWithin is how long a command that starts a run may take to
	// check and plan it (startInTime); wire.StartWithin when 0.
	StartWithin time.Duration
	Composer    *view.Composer // one for wispd's life, so its caches last
	Now         func() time.Time
	Alive       func(run.Owner) (bool, error) // whether a run's owner still runs
	// Session is the pane's session when the socket is wispd's own tmux
	// server's; "" when it isn't, or there's none.
	Session func(tmuxSocket, tmuxPane string) string
	// Version is wispd's own, as GET /v1/version gives it; Schema is the
	// database schema it runs. GET /v1/doctor reports both.
	Version wire.Version
	Schema  int
	// Procs and Panes read the process table and the panes of wispd's
	// tmux server, which decide a caller that sent no token
	// (snapshot.Procs and tmux.ListPanes). TagPane tags a tmux pane with a
	// pane id unless it has one, and gives the one it holds
	// (tmux.ClaimPaneOption of pane.Tag).
	Procs   func() ([]snapshot.Proc, error)
	Panes   func() ([]tmux.Pane, error)
	TagPane func(tmuxPane, id string) (string, error)
	// StartOf reads when a process started (snapshot.StartOf): a !
	// command's shell starts after the agent's last call. Routing counts
	// the router calls being recorded, and Spooled the envelopes the
	// spool holds unapplied: while either is above 0, wispd may not have
	// heard every call (caller.Lookups.Unapplied). Nil Spooled or Routing
	// counts as unapplied.
	StartOf func(pid int) (time.Time, error)
	Routing *atomic.Int64
	Spooled func() (int, error)
	Logf    func(format string, args ...any) // logs nothing when nil
	// Wake asks the event dispatcher for a pass soon: a handler calls it
	// after it commits a write. Failing lists the consumers whose last try
	// failed, which GET /v1/doctor reports. Either may be nil.
	Wake    func()
	Failing func() []consumer.Failure
	// Hooks applies the hooks POST /v1/hooks/{harness} takes; nil
	// answers that route with an error.
	Hooks *hooks.Deps
	// Exe is the wisp executable, which the setup windows wisp setup
	// opens run (wisp _setup).
	Exe string
	// Runner executes wispd's runs, and gives GET /v1/runs/{id}?watch
	// their updates; nil answers a watch with an error.
	Runner *runner.Runner
	// Purge pokes wispd's purge chore, which runs wisp _purge, and
	// Snapshot its snapshot chore, which captures the running sessions
	// (POST /v1/snapshot). ConfigError is why config.toml, changed since
	// wispd read it, doesn't decode, "" when it does: GET /v1/doctor
	// reports it. Any may be nil.
	Purge       func()
	Snapshot    func()
	ConfigError func() string
}

// wake is Wake, when there is one.
func (d Deps) wake() {
	if d.Wake != nil {
		d.Wake()
	}
}

// Register adds the routes, each behind the edge, which decides who is
// calling when a handler asks: the reads, GET /v1/tasks, /v1/tasks/{ref},
// /v1/runs, /v1/runs/{id} (?watch streams it), /v1/doctor, /v1/queue and
// /v1/explain/{ref}; POST /v1/import, /v1/runs/{id}/resume, cancel and
// abandon, /v1/tasks/add, /v1/agents,
// /v1/agents/own and /v1/agents/title; and /v1/hooks/{harness}, /v1/router
// and /v1/snapshot, which never ask. Health, version and restart are the
// server's own, and don't pass the edge.
func Register(s *server.Server, d Deps) {
	for pattern, h := range map[string]http.HandlerFunc{
		http.MethodGet + " " + wire.PathTasks:                d.tasks,
		http.MethodGet + " " + wire.PathTask:                 d.task,
		http.MethodGet + " " + wire.PathRuns:                 d.runs,
		http.MethodGet + " " + wire.PathRun:                  d.run,
		http.MethodGet + " " + wire.PathDoctor:               d.doctor,
		http.MethodGet + " " + wire.PathQueue:                d.queue,
		http.MethodGet + " " + wire.PathExplain:              d.explain,
		http.MethodPost + " " + wire.PathImport:              d.importRecords,
		http.MethodPost + " " + wire.PathAgents:              d.startAgent,
		http.MethodPost + " " + wire.PathOwnAgent:            d.ownAgent,
		http.MethodPost + " " + wire.PathTitle:               d.agentTitle,
		http.MethodPost + " " + wire.PathHooks + "{harness}": d.hook,
		http.MethodPost + " " + wire.PathRouter:              d.router,
		http.MethodPost + " " + wire.PathSnapshot:            d.snapshot,
	} {
		s.Handle(pattern, edge(d, h))
	}
	for pattern, h := range d.runRoutes() {
		s.Handle(pattern, edge(d, h))
	}
	for pattern, h := range d.taskRoutes() {
		s.Handle(pattern, edge(d, h))
	}
	for pattern, h := range d.setupRoutes() {
		s.Handle(pattern, edge(d, h))
	}
	for pattern, h := range d.testRoutes() {
		s.Handle(pattern, edge(d, h))
	}
}

// reply is write, with an error that is the store finding itself damaged
// turned into the damaged-database error and its recovery steps
// (sqlite.Store.Explain), as a command opening the store gives them.
func (d Deps) reply(w http.ResponseWriter, v any, err error) {
	write(w, v, d.Store.Explain(err))
}

// write answers v as JSON, 200, or err as wire.Error with its errs code:
// usage 400, not_found 404, refused_for_agent 403, conflict and parked
// 409, internal (and an error with no code) 500. The message is err's text.
func write(w http.ResponseWriter, v any, err error) {
	if err == nil {
		writeJSON(w, http.StatusOK, v)
		return
	}
	code := errs.CodeOf(err)
	writeJSON(w, statusOf(code), wire.Error{Code: string(code), Message: err.Error()})
}

// statusOf is the HTTP status a failure with code answers with.
func statusOf(code errs.Code) int {
	switch code {
	case errs.Usage:
		return http.StatusBadRequest
	case errs.NotFound:
		return http.StatusNotFound
	case errs.RefusedForAgent:
		return http.StatusForbidden
	case errs.Conflict, errs.Parked:
		return http.StatusConflict
	default:
		return http.StatusInternalServerError
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
