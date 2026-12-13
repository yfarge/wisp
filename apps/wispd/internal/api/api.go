package api

import (
	"encoding/json"
	"net/http"
	"time"

	"wisp/apps/wispd/internal/compose"
	"wisp/apps/wispd/internal/server"
	"wisp/lib/common/errs"
	"wisp/lib/domain-orchestration/view"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/wire"
)

// Deps are what the routes read from.
type Deps struct {
	Store    *sqlite.Store
	Config   func() compose.Config // the config in force
	Composer *view.Composer        // one for wispd's life, so its caches last
	Now      func() time.Time
	Alive    func(run.Owner) (bool, error) // whether a run's owner still runs
	// Session is the pane's session when the socket is wispd's own tmux
	// server's; "" when it isn't, or there's none.
	Session func(tmuxSocket, tmuxPane string) string
	// Version is wispd's own, as GET /v1/version gives it; Schema is the
	// database schema it runs. GET /v1/doctor reports both.
	Version wire.Version
	Schema  int
}

// Register adds the read routes: GET /v1/tasks, /v1/tasks/{ref},
// /v1/runs, /v1/runs/{id} and /v1/doctor.
func Register(s *server.Server, d Deps) {
	s.Handle(http.MethodGet+" "+wire.PathTasks, http.HandlerFunc(d.tasks))
	s.Handle(http.MethodGet+" "+wire.PathTask, http.HandlerFunc(d.task))
	s.Handle(http.MethodGet+" "+wire.PathRuns, http.HandlerFunc(d.runs))
	s.Handle(http.MethodGet+" "+wire.PathRun, http.HandlerFunc(d.run))
	s.Handle(http.MethodGet+" "+wire.PathDoctor, http.HandlerFunc(d.doctor))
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
