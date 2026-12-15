package command

import (
	"testing"

	agentcaller "wisp/lib/domain-agent/caller"
)

// actAsAgent makes this test process an agent's for the rest of the test.
func actAsAgent(t *testing.T) {
	t.Helper()
	t.Setenv("AI_AGENT", "claude-code")
	agentcaller.ForgetLocal()
	t.Cleanup(agentcaller.ForgetLocal)
}
