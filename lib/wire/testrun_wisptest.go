//go:build wisptest

package wire

// PathTestRun starts test/steps, in a test build only: POST TestRun,
// Started.
const PathTestRun = "/v1/test/run"

// TestRun is POST PathTestRun's body: test/steps on the lock key
// test:<Task>, writing its files in Dir, with the client's environment
// and -v.
type TestRun struct {
	RunCommand
	Task string `json:"task"`
	Dir  string `json:"dir"`
}
