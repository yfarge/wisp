//go:build !wisptest

package cli

import "time"

// setupFinishRetry is how long a setup run's process tries to post the
// run's end before it spools it: 10 seconds. This build ignores
// WISP_TEST_SETUP_FINISH_RETRY.
func setupFinishRetry() time.Duration { return 10 * time.Second }

// setupDiedAfter is how long wisp setup --wait waits on a setup that
// ended without finishing before it fails: 10 seconds, for a new run's
// window to open. This build ignores WISP_TEST_SETUP_DIED_AFTER.
func setupDiedAfter() time.Duration { return 10 * time.Second }
