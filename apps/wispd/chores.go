//go:build !wisptest

package wispd

// manualChores is DefaultOptions' ManualChores. This build's timers are
// always on: it ignores WISP_TEST_CHORES.
func manualChores() bool { return false }
