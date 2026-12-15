package command

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"wisp/lib/client"
	"wisp/lib/common/actor"
	agentcaller "wisp/lib/domain-agent/caller"
)

// The helpers return their errors; none exits the process, so this test
// binary lives to check them.

func TestLoadConfigSaysWhatFailed(t *testing.T) {
	// Not isolatedState: its wispd wouldn't start on this config.
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.MkdirAll(filepath.Join(home, ".config", "wisp"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".config", "wisp", "config.toml"), []byte("this isn't toml"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := loadConfig()
	if err == nil {
		t.Fatal("loadConfig() of a config that isn't TOML: no error, want one")
	}
	if !strings.HasPrefix(err.Error(), "failed to load config: ") {
		t.Errorf("error %q, want it to start failed to load config: ", err)
	}
	if errors.Unwrap(err) == nil {
		t.Errorf("error %q doesn't wrap the config's own error", err)
	}
}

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
