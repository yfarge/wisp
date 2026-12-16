package command

import (
	"os"
	"testing"

	"wisp/lib/testkit"
)

// These tests run the real wisp binary against a sandbox (testkit): a fake
// HOME, its own state folder and a private tmux server. They never touch
// your tmux, config, state or worktrees.

func TestMain(m *testing.M) { os.Exit(testkit.Main(m)) }

// sandbox is testkit's, with the methods this package's tests add.
type sandbox struct{ *testkit.Sandbox }

// newSandbox is testkit.NewSandbox, for this package's sandbox methods.
func newSandbox(t *testing.T, config string) *sandbox {
	t.Helper()
	return &sandbox{testkit.NewSandbox(t, config)}
}

// WithoutDaemon is testkit's, giving this package's sandbox back.
func (s *sandbox) WithoutDaemon() *sandbox {
	s.Sandbox.WithoutDaemon()
	return s
}

// inThisProcess points this process at the sandbox: a command the test
// runs here (RunList, RunInfo) reaches the sandbox's wispd and reads its
// HOME, with no tmux lookups for the actor.
func (s *sandbox) inThisProcess() {
	s.T.Helper()
	s.T.Setenv("HOME", s.Home)
	s.T.Setenv("XDG_STATE_HOME", s.Path("state"))
	s.T.Setenv("CLAUDE_CONFIG_DIR", "")
	s.T.Setenv("WISP_STATE_DIR", "")
	s.T.Setenv("TMUX_PANE", "")
}

// addedA is a sandbox with task a, added from backend, its session
// running.
func addedA(t *testing.T) *sandbox {
	t.Helper()
	s := newSandbox(t, "")
	s.Repo("backend")
	if out, err := s.Wisp(s.Path("src/backend"), "add", "a", "--no-attach"); err != nil {
		t.Fatalf("wisp add: %v\n%s", err, out)
	}
	return s
}
