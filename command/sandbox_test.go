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
