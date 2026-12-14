package client

import (
	"testing"
	"time"
)

// SetWatchHeartbeat lowers the heartbeat WatchTasks expects until the
// test ends, so silence comes after three of d.
func SetWatchHeartbeat(t testing.TB, d time.Duration) {
	old := watchHeartbeat
	watchHeartbeat = d
	t.Cleanup(func() { watchHeartbeat = old })
}
