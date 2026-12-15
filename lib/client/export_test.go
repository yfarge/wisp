package client

import (
	"testing"
	"time"

	"wisp/lib/gateway/process"
)

// SelfAtStart is this wisp's executable as the package read it at start,
// and whether it could.
func SelfAtStart() (process.FileID, bool) { return selfAtStart, selfReadAtStart }

// SetWatchHeartbeat lowers the heartbeat WatchTasks expects until the
// test ends, so silence comes after three of d.
func SetWatchHeartbeat(t testing.TB, d time.Duration) {
	old := watchHeartbeat
	watchHeartbeat = d
	t.Cleanup(func() { watchHeartbeat = old })
}
