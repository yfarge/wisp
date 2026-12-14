package compose

import (
	"context"
	"sync"
	"testing"

	"wisp/lib/domain-agent/agent"
)

// A watch asked for while, or after, wispd stops its watches starts
// nothing, and Stop waits only for the ones it started: no race between
// a late agents step and wispd's shutdown.
func TestAWatchAfterStopStartsNothing(t *testing.T) {
	w := NewWatches(context.Background())
	watch := w.Watcher(nil, "/bin/wisp", t.Logf)
	var asked sync.WaitGroup
	for range 50 {
		asked.Go(func() { watch(context.Background(), agent.ToStart{TmuxPane: "%999999"}) })
	}
	w.Stop()
	asked.Wait()
	watch(context.Background(), agent.ToStart{TmuxPane: "%999999"})
	w.Stop() // a second stop is a no-op
}
