package command

import (
	"testing"

	"wisp/lib/testkit"
)

// asAgent is env with testkit.AgentEnv added, for a wisp run as an agent's.
func asAgent(env []string) []string {
	return append(append([]string{}, env...), testkit.AgentEnv)
}

// actAsAgent makes this test process an agent's for the rest of the test.
func actAsAgent(t *testing.T) {
	t.Helper()
	t.Setenv("AI_AGENT", "claude-code")
	forgetActor()
	t.Cleanup(forgetActor)
}
