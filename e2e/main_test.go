package e2e

import (
	"os"
	"testing"

	"wisp/lib/testkit"
)

// These tests run the real wisp binary against a sandbox (testkit): a fake
// HOME, its own state folder and a private tmux server. They never touch
// your tmux, config, state or worktrees.

func TestMain(m *testing.M) { os.Exit(testkit.Main(m)) }
