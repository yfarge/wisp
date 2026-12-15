package command

import (
	"testing"
)

// actAsAgent makes this test process an agent's for the rest of the test.
func actAsAgent(t *testing.T) {
	t.Helper()
	t.Setenv("AI_AGENT", "claude-code")
	forgetActor()
	t.Cleanup(forgetActor)
}
