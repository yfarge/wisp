//go:build !wisptest

package wispd

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"wisp/lib/client"
	"wisp/lib/client/clienttest"
)

// WISP_TEST_CHORES=manual turns the dispatcher's timer off only in a test
// build (-tags wisptest), and WISP_TEST_RESUME=manual the resuming of
// unfinished runs as wispd starts. This test runs in a production build,
// which ignores both (F5).
func TestAProductionBuildIgnoresWISP_TEST_CHORES(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("WISP_TEST_CHORES", "manual")
	t.Setenv("WISP_TEST_RESUME", "manual")
	t.Setenv("WISP_TEST_WATCH_EVERY", "100ms")
	t.Setenv("WISP_TEST_WATCH_TASK_EVERY", "100ms")
	opts, err := DefaultOptions()
	if err != nil {
		t.Fatal(err)
	}
	if opts.ManualChores {
		t.Error("ManualChores is set in a production build")
	}
	if opts.ManualResume {
		t.Error("ManualResume is set in a production build")
	}
	if opts.WatchEvery != 10*time.Second {
		t.Errorf("WatchEvery = %v in a production build, want 10s whatever WISP_TEST_WATCH_EVERY says", opts.WatchEvery)
	}
	if opts.WatchTaskEvery != 2*time.Second {
		t.Errorf("WatchTaskEvery = %v in a production build, want 2s whatever WISP_TEST_CHORES and WISP_TEST_WATCH_TASK_EVERY say", opts.WatchTaskEvery)
	}
	if opts.DispatchEvery != time.Second || opts.StatusEvery != 5*time.Second || opts.NotifyEvery != 250*time.Millisecond || opts.EventsEvery != time.Hour {
		t.Errorf("DispatchEvery, StatusEvery, NotifyEvery, EventsEvery = %v, %v, %v, %v; want 1s, 5s, 250ms, 1h", opts.DispatchEvery, opts.StatusEvery, opts.NotifyEvery, opts.EventsEvery)
	}

	// Nor does it serve the test routes.
	p := clienttest.Paths(t)
	start(t, options(t, p))
	for _, path := range []string{"/v1/test/chores/status", "/v1/test/chores/config", "/v1/test/run"} {
		err = client.New(p.Socket, client.WithBuild("b-test")).Do(context.Background(), 5*time.Second, http.MethodPost, path, nil, nil)
		if err == nil || !strings.Contains(err.Error(), "404") && !strings.Contains(err.Error(), "not_found") {
			t.Errorf("POST %s = %v, want 404", path, err)
		}
	}
}
