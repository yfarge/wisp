//go:build wisptest

package wispd

import (
	"testing"
	"time"
)

// In a test build WISP_TEST_WATCH_EVERY replaces the 10 s between looks
// at the executable, so an end-to-end test of an upgrade doesn't wait.
func TestATestBuildWatchesAsOftenAsTheTestSays(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("WISP_TEST_WATCH_EVERY", "100ms")
	opts, err := DefaultOptions()
	if err != nil {
		t.Fatal(err)
	}
	if opts.WatchEvery != 100*time.Millisecond {
		t.Errorf("WatchEvery = %v, want 100ms", opts.WatchEvery)
	}
}
