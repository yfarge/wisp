// tmux/tmux_test.go
package tmux

import (
	"os"
	"testing"
)

func TestCurrentSessionOutsideTmux(t *testing.T) {
	orig := os.Getenv("TMUX")
	os.Unsetenv("TMUX")
	defer func() {
		if orig != "" {
			os.Setenv("TMUX", orig)
		}
	}()

	got := CurrentSession()
	if got != "" {
		t.Errorf("CurrentSession() = %q, want empty outside tmux", got)
	}
}

func TestSessionExistsNonexistent(t *testing.T) {
	// A random session name should not exist
	if SessionExists("ws-test-nonexistent-session-12345") {
		t.Error("SessionExists() = true for nonexistent session")
	}
}
