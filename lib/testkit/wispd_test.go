package testkit

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"wisp/lib/client"
)

// A wispd a test starts finds a failing claude first on its PATH, writes
// its notes to a log, and runs no chore on a timer: no test reaches a real
// Claude or the desktop. The checker itself refuses an environment that
// has none of the three.
func TestATestsWispdReachesNeitherClaudeNorTheDesktop(t *testing.T) {
	if p := daemonEnvProblems(WispdEnv(t.TempDir(), t.TempDir())); len(p) > 0 {
		t.Errorf("WispdEnv: %q", p)
	}
	s := NewSandbox(t, "").WithoutDaemon()
	if p := daemonEnvProblems(s.DaemonEnv()); len(p) > 0 {
		t.Errorf("the sandbox's wispd: %q", p)
	}
	if p := daemonEnvProblems([]string{"PATH=" + t.TempDir()}); len(p) != 3 {
		t.Errorf("an environment with none of the three: problems %q, want 3", p)
	}
}

// IsolatedState gives the test a HOME of its own, whose config.toml has
// tasks_dir $HOME/tasks and then the toml given, and a wispd there that
// answers health. Claude Code's config is under that HOME, and the
// environment names no other state folder and no tmux pane.
func TestIsolatedStateGivesAHomeWithItsOwnWispd(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", "/elsewhere")
	t.Setenv("WISP_STATE_DIR", "/elsewhere")
	t.Setenv("TMUX_PANE", "%1")
	home := IsolatedState(t, "[x]\ny = 1\n").Home
	if got := os.Getenv("HOME"); got != home {
		t.Errorf("HOME = %q, want %q", got, home)
	}
	b, err := os.ReadFile(filepath.Join(home, ".config", "wisp", "config.toml"))
	if want := fmt.Sprintf("tasks_dir = %q\n[x]\ny = 1\n", filepath.Join(home, "tasks")); err != nil || string(b) != want {
		t.Errorf("config.toml = %q (%v), want %q", b, err, want)
	}
	for _, name := range []string{"CLAUDE_CONFIG_DIR", "WISP_STATE_DIR", "TMUX_PANE"} {
		if v := os.Getenv(name); v != "" {
			t.Errorf("%s = %q, want it empty", name, v)
		}
	}
	if !Healthy(client.PathsIn(filepath.Join(os.Getenv("XDG_STATE_HOME"), "wisp")).Socket) {
		t.Error("no wispd answers health in the test's state folder")
	}
}
