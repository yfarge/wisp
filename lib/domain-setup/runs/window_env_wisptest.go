//go:build wisptest

package runs

import "os"

// testWindowEnv, in a test build of wisp, gives a setup window
// WISP_FORBID_STORE=1 when its opener, wispd, runs with
// WISP_TEST_WINDOW_FORBID_STORE=1: a test shows the window's wisp _setup
// never opens the store itself. wispd can't run with WISP_FORBID_STORE: it
// opens the store.
func testWindowEnv(env map[string]string) {
	if os.Getenv("WISP_TEST_WINDOW_FORBID_STORE") == "1" {
		env["WISP_FORBID_STORE"] = "1"
	}
}
