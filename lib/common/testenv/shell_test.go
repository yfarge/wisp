package testenv

import (
	"os"
	"testing"
)

// UnsetShellVars unsets each variable of the developer's shell that would
// make a test act as an agent, reach their tmux, or name their state.
func TestUnsetShellVarsUnsetsEachOne(t *testing.T) {
	for _, name := range ShellVars {
		t.Setenv(name, "junk")
	}
	UnsetShellVars()
	for _, name := range ShellVars {
		if v, ok := os.LookupEnv(name); ok {
			t.Errorf("%s = %q, want it unset", name, v)
		}
	}
	for _, name := range []string{"CLAUDECODE", "AI_AGENT", "WISP_AGENT", "CLAUDE_ENV_FILE", "TMUX", "TMUX_PANE", "XDG_STATE_HOME", "WISP_STATE_DIR"} {
		found := false
		for _, n := range ShellVars {
			found = found || n == name
		}
		if !found {
			t.Errorf("ShellVars lacks %s", name)
		}
	}
}
