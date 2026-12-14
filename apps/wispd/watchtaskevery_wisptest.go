//go:build wisptest

package wispd

import (
	"os"
	"time"
)

// watchTaskEvery is DefaultOptions' WatchTaskEvery. In a test build,
// manual chores (WISP_TEST_CHORES=manual) turn the task watch's timer
// off, so only a poke delivers a change, unless WISP_TEST_WATCH_TASK_EVERY
// (a duration, such as 2s) sets it: the one test of the timer keeps the
// status chore off and the timer on.
func watchTaskEvery(manual bool) time.Duration {
	if d, err := time.ParseDuration(os.Getenv("WISP_TEST_WATCH_TASK_EVERY")); err == nil && d > 0 {
		return d
	}
	if manual {
		return 0
	}
	return defaultWatchTaskEvery
}
