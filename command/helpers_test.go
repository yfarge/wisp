package command

import (
	"os"
	"strings"
	"testing"

	"wisp/lib/client"
	"wisp/lib/common/actor"
	agentcaller "wisp/lib/domain-agent/caller"
)

// The helpers return their errors; none exits the process, so this test
// binary lives to check them.

// caller writes what failed while deciding who is calling to hook.log, and
// still decides: here tmux can't be run, so there is no pane, and no
// signal makes an agent.
func TestCallerLogsWhatFailedWhileDeciding(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("AI_AGENT", "")
	t.Setenv("PATH", t.TempDir()) // no tmux
	agentcaller.ForgetLocal()
	t.Cleanup(agentcaller.ForgetLocal)
	if got := caller().Kind; got != actor.User {
		t.Errorf("caller().Kind = %s, want you", got)
	}
	b, err := os.ReadFile(client.DefaultLogFile("hook.log"))
	if err != nil || !strings.Contains(string(b), " deciding who is calling: reading the acting pane: tmux list-panes: ") {
		t.Errorf("hook.log = %q (%v), want it to say why tmux failed", b, err)
	}
}
