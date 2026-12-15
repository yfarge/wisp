package testkit

import (
	"context"
	"errors"
	"os"
	"strings"
	"syscall"
	"testing"

	"wisp/lib/client"
)

func TestMain(m *testing.M) { os.Exit(Main(m)) }

// A sandbox's commands never see the developer's Claude Code config
// folder, so install-hooks and trust can't write to it.
func TestSandboxDropsClaudeConfigDir(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	s := NewSandbox(t, "")
	for _, kv := range s.Env {
		if strings.HasPrefix(kv, "CLAUDE_CONFIG_DIR=") {
			t.Errorf("the sandbox's environment has %s", kv)
		}
	}
}

// A sandbox's commands reach a wispd of its own, which it stops when the
// test ends.
func TestSandboxHasItsOwnWispd(t *testing.T) {
	var pid int
	// Registered before the sandbox's, so it runs after them.
	t.Cleanup(func() {
		if pid == 0 {
			return
		}
		if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
			t.Errorf("the sandbox's wispd, pid %d, is still running after its cleanup (%v)", pid, err)
		}
	})
	s := NewSandbox(t, "")
	if _, err := os.Stat(s.Socket()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("wispd started before any wisp command: %v", err)
	}
	if out, err := s.Wisp(s.Home, "list"); err != nil {
		t.Fatalf("wisp list: %v\n%s", err, out)
	}
	if !client.New(s.Socket()).Up(context.Background(), client.ProbeBudget) {
		t.Fatal("the sandbox's wispd doesn't answer")
	}
	pid = s.Wispd.Pid()
	if n := s.Launchctl.Kicked(); n != 0 {
		t.Errorf("launchctl kickstart ran %d times, want none: wispd was up", n)
	}
}
