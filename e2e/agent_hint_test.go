package e2e

import (
	"strings"
	"testing"

	"wisp/lib/testkit"
)

// A terminal opened by an app that an agent started carries AI_AGENT, so
// wisp resume typed in it is refused as an agent's: it says why, and how
// to clear it, and does as it says once cleared.
func TestARefusalInATerminalSaysHowToClearAnAgentsVariables(t *testing.T) {
	s := newSandbox(t, "")
	s.Repo("backend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "feat", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	s.Tmux("resize-window", "-t", "=keep:", "-x", "300", "-y", "50")
	screen := func() string { return s.Tmux("capture-pane", "-p", "-t", "=keep:") }
	s.TypeIn("=keep:", "export "+testkit.AgentEnv+"; "+s.Bin+" resume feat --no-attach; echo first=$?")
	s.WaitFor("the refusal", func() bool { return strings.Contains(screen(), "first=1") })
	if got := screen(); !strings.Contains(got, "agents can't resume a task") || !strings.Contains(got, "run: unset AI_AGENT") {
		t.Errorf("the refusal doesn't say how to clear AI_AGENT:\n%s", got)
	}
	s.TypeIn("=keep:", "unset AI_AGENT; "+s.Bin+" resume feat --no-attach; echo second=$?")
	s.WaitFor("the second resume", func() bool { return strings.Contains(screen(), "second=0") })
}
