//go:build wisptest

package cli

import (
	"os"
	"time"
)

// setupFinishRetry is how long a setup run's process tries to post the
// run's end before it spools it: 10 seconds. In a test build,
// WISP_TEST_SETUP_FINISH_RETRY (a duration) shortens it, so a test of the
// spool doesn't wait the 10 seconds.
func setupFinishRetry() time.Duration {
	if d, err := time.ParseDuration(os.Getenv("WISP_TEST_SETUP_FINISH_RETRY")); err == nil && d > 0 && d < 10*time.Second {
		return d
	}
	return 10 * time.Second
}

// setupDiedAfter is how long wisp setup --wait waits on a setup that
// ended without finishing before it fails: 10 seconds, for a new run's
// window to open. In a test build, WISP_TEST_SETUP_DIED_AFTER (a
// duration) shortens it.
func setupDiedAfter() time.Duration {
	if d, err := time.ParseDuration(os.Getenv("WISP_TEST_SETUP_DIED_AFTER")); err == nil && d > 0 && d < 10*time.Second {
		return d
	}
	return 10 * time.Second
}
