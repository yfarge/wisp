//go:build !wisptest

package wispd

import "time"

// storeCloseWait is how long Run waits, after its stop line, before it
// closes the store: no time in a production build.
func storeCloseWait() time.Duration { return 0 }
