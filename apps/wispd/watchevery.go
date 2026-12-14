//go:build !wisptest

package wispd

import "time"

// watchEvery is DefaultOptions' WatchEvery: 10 s. This build ignores
// WISP_TEST_WATCH_EVERY.
func watchEvery() time.Duration { return defaultWatchEvery }
