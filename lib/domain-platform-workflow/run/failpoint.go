//go:build !wisptest

package run

import "wisp/lib/domain-platform-workflow/activity"

// envFail is the failpoint a test build reads from WISP_FAIL_ACTIVITY.
// This build has none.
func envFail(stateDir string, environ []string) func(r Run, name string, kind activity.Kind) error {
	return nil
}
