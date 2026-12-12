//go:build wisptest

package wispd

import (
	"os"
	"time"
)

// failedStartWait is DefaultOptions' FailedStartWait. In a test build,
// WISP_FAILED_START_WAIT (a duration, such as 0s) replaces the 30 s, so
// end-to-end tests of a wispd that can't start don't wait.
func failedStartWait() time.Duration {
	if d, err := time.ParseDuration(os.Getenv("WISP_FAILED_START_WAIT")); err == nil {
		return d
	}
	return 30 * time.Second
}
