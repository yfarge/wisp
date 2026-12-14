//go:build !wisptest

package wispd

import "time"

// watchTaskEvery is DefaultOptions' WatchTaskEvery: 2 s. This build's
// chores are never manual, and it ignores WISP_TEST_WATCH_TASK_EVERY.
func watchTaskEvery(bool) time.Duration { return defaultWatchTaskEvery }
