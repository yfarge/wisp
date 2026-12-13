//go:build wisptest

package wispd

import "os"

// manualChores is DefaultOptions' ManualChores. In a test build,
// WISP_TEST_CHORES=manual turns wispd's timed work off, so a sandbox
// test's wispd changes nothing on a timer behind the test's back: the
// dispatcher passes only when a write wakes it (F5).
func manualChores() bool { return os.Getenv("WISP_TEST_CHORES") == "manual" }
