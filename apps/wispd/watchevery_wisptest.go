//go:build wisptest

package wispd

import (
	"os"
	"time"
)

// watchEvery is DefaultOptions' WatchEvery. In a test build,
// WISP_TEST_WATCH_EVERY (a duration, such as 100ms) replaces the 10 s, so
// an end-to-end test of an upgrade mid-run doesn't wait for wispd to see
// its executable replaced.
func watchEvery() time.Duration {
	if d, err := time.ParseDuration(os.Getenv("WISP_TEST_WATCH_EVERY")); err == nil && d > 0 {
		return d
	}
	return defaultWatchEvery
}
