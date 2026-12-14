package api_test

import (
	"os"
	"testing"

	"wisp/lib/common/testenv"
)

// The tests' wispd and clients never see the developer's shell: under
// Claude Code or in tmux, a client would send AI_AGENT or a pane, and the
// edge would take a test's request for an agent's.
func TestTheTestsDontSeeTheDevelopersShell(t *testing.T) {
	for _, name := range testenv.ShellVars {
		if v, ok := os.LookupEnv(name); ok {
			t.Errorf("%s = %q in the test binary, want it unset", name, v)
		}
	}
}
