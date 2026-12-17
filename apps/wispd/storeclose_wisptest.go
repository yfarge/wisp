//go:build wisptest

package wispd

import (
	"os"
	"time"
)

// storeCloseWait is how long Run waits, after its stop line, before it
// closes the store: WISP_TEST_STORE_CLOSE_WAIT in a test build, so a test
// can stand in for a close that a busy disk holds up. The close's last
// checkpoint writes to wisp.db, and Linux can hold such a write for
// seconds while too much of its page cache waits to be written.
func storeCloseWait() time.Duration {
	d, _ := time.ParseDuration(os.Getenv("WISP_TEST_STORE_CLOSE_WAIT"))
	return d
}
