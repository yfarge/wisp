//go:build !wisptest

package runs

// testWindowEnv adds nothing: only a test build of wisp gives a setup
// window variables of its own.
func testWindowEnv(map[string]string) {}
