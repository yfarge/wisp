//go:build !wisptest

package command

import "time"

// setupFinishRetry is how long a setup run's process tries to post the
// run's end before it spools it: 10 seconds. This build ignores
// WISP_TEST_SETUP_FINISH_RETRY.
func setupFinishRetry() time.Duration { return 10 * time.Second }
