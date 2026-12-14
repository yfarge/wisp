//go:build wisptest

package wispd

import (
	"context"
	"net/http"
	"testing"
	"time"

	"wisp/lib/client"
	"wisp/lib/client/clienttest"
	"wisp/lib/wire"
)

// In a test build, manual chores turn the task watch's timer off, unless
// WISP_TEST_WATCH_TASK_EVERY sets it (F1); without manual chores it is
// 2 s.
func TestATestBuildTimesTheTaskWatchAsTheTestSays(t *testing.T) {
	for _, c := range []struct {
		chores, every string
		want          time.Duration
	}{
		{"", "", 2 * time.Second},
		{"manual", "", 0},
		{"manual", "2s", 2 * time.Second},
		{"", "100ms", 100 * time.Millisecond},
	} {
		t.Setenv("HOME", t.TempDir())
		t.Setenv("XDG_STATE_HOME", t.TempDir())
		t.Setenv("WISP_TEST_CHORES", c.chores)
		t.Setenv("WISP_TEST_WATCH_TASK_EVERY", c.every)
		opts, err := DefaultOptions()
		if err != nil {
			t.Fatal(err)
		}
		if opts.WatchTaskEvery != c.want {
			t.Errorf("WISP_TEST_CHORES=%q WISP_TEST_WATCH_TASK_EVERY=%q: WatchTaskEvery = %v, want %v", c.chores, c.every, opts.WatchTaskEvery, c.want)
		}
	}
}

// POST /v1/test/chores/config runs the config chore once in a wispd of
// manual chores: a config.toml that doesn't decode reaches the watch (F3).
func TestTheConfigTestRouteReachesTheWatch(t *testing.T) {
	p := clienttest.Paths(t)
	opts := options(t, p)
	opts.ManualChores = true
	opts.ConfigEvery = tick // manual chores turn it off
	start(t, opts)
	fs := clienttest.WatchFrames(t, p.Socket, "b-test")
	snapshotOf(t, fs)

	writeConfig(t, opts.ConfigPath, "tasks_dir = [\n")
	if err := client.New(p.Socket, client.WithBuild("b-test")).Do(context.Background(), 5*time.Second, http.MethodPost, pathTestConfig, nil, nil); err != nil {
		t.Fatal(err)
	}
	frameThat(t, fs, "a change with the config's error", func(f wire.WatchFrame) bool {
		return f.Change != nil && f.Change.Config != nil && *f.Change.Config != ""
	})
}
