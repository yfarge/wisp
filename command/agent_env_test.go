package command

import "testing"

// agentEnv is what makes a wisp an agent's in these tests: AI_AGENT, as
// Claude Code sets it in the commands it runs. CLAUDECODE alone is no
// agent (caller.Decide), and a test's own processes have no harness
// between them and a pane.
const agentEnv = "AI_AGENT=claude-code"

// asAgent is env with agentEnv added, for a wisp run as an agent's.
func asAgent(env []string) []string {
	return append(append([]string{}, env...), agentEnv)
}

// actAsAgent makes this test process an agent's for the rest of the test.
func actAsAgent(t *testing.T) {
	t.Helper()
	t.Setenv("AI_AGENT", "claude-code")
	forgetActor()
	t.Cleanup(forgetActor)
}
