//go:build wisptest

package wispd

import (
	"context"
	"net/http"

	"wisp/apps/wispd/internal/server"
	"wisp/lib/domain-platform-events/consumer"
)

// Test routes, served only by a test build, run a chore once, now, for a
// sandbox test whose wispd runs no timers (WISP_TEST_CHORES=manual, F5).
const (
	pathTestStatus   = "/v1/test/chores/status"
	pathTestNotify   = "/v1/test/chores/notify"
	pathTestSnapshot = "/v1/test/chores/snapshot"
	pathTestConfig   = "/v1/test/chores/config"
)

// registerTestRoutes serves the test routes:
//   - POST /v1/test/chores/status runs the status chore once, then the
//     consumers, and answers once both are done;
//   - POST /v1/test/chores/notify runs the consumers, so the changes so
//     far are scheduled, the notify chore, then the consumers again, so
//     what it requested is posted;
//   - POST /v1/test/chores/snapshot captures the running sessions now, as
//     the snapshot chore does 500 ms after wisp snapshot asks;
//   - POST /v1/test/chores/config runs the config chore once: it reads
//     config.toml again if it changed, which pokes the task watch.
func registerTestRoutes(srv *server.Server, disp *consumer.Dispatcher, status, notes, snapshot, config func(context.Context)) {
	run := func(steps ...func(context.Context)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			for _, step := range steps {
				if step != nil {
					step(r.Context())
				}
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte("{}"))
		}
	}
	srv.Handle(http.MethodPost+" "+pathTestStatus, run(status, disp.Pass))
	srv.Handle(http.MethodPost+" "+pathTestNotify, run(disp.Pass, notes, disp.Pass))
	srv.Handle(http.MethodPost+" "+pathTestSnapshot, run(snapshot))
	srv.Handle(http.MethodPost+" "+pathTestConfig, run(config))
}
