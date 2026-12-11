//go:build !wisptest

package run

// envFail is the failpoint a test build reads from WISP_FAIL_ACTIVITY.
// This build has none.
func envFail(stateDir string) func(r Run, activity string) error { return nil }
