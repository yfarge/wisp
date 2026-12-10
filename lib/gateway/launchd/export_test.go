package launchd

import (
	"testing"
	"time"
)

// ShortenWaits makes Install wait and retry briefly for the test, and puts
// the real waits back after it.
func ShortenWaits(t testing.TB) {
	old := waits
	waits = installWaits{unload: 300 * time.Millisecond, poll: 10 * time.Millisecond, bootstrapTries: 3, bootstrapRetry: 10 * time.Millisecond}
	t.Cleanup(func() { waits = old })
}

// BootstrapTries is how many times Install runs bootstrap before it gives up.
func BootstrapTries() int { return waits.bootstrapTries }
