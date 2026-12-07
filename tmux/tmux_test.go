// tmux/tmux_test.go
package tmux

import (
	"os"
	"strings"
	"testing"
	"time"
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

// privateServer points this package at a throwaway tmux server and kills
// it when the test ends, so tests never touch your real sessions.
func privateServer(t *testing.T) {
	t.Helper()
	sock := "ws-test-" + t.Name()
	t.Setenv("WS_TMUX_SOCKET", sock)
	t.Cleanup(func() { command("kill-server").Run() })
}

func TestSessionOptionRoundTrip(t *testing.T) {
	privateServer(t)
	if err := CreateSession("backend/x", t.TempDir()); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if err := SetSessionOption("backend/x", "@ws_session", "abcd2345"); err != nil {
		t.Fatalf("SetSessionOption: %v", err)
	}
	if got := SessionOption("backend/x", "@ws_session"); got != "abcd2345" {
		t.Errorf("SessionOption = %q, want abcd2345", got)
	}
}

func TestSessionOptionUnsetIsEmpty(t *testing.T) {
	privateServer(t)
	if err := CreateSession("backend/y", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if got := SessionOption("backend/y", "@ws_session"); got != "" {
		t.Errorf("SessionOption = %q, want empty", got)
	}
}

func TestRunInWindowClosesWhenTheCommandExits(t *testing.T) {
	privateServer(t)
	dir := t.TempDir()
	if err := CreateSession("backend/w", dir); err != nil {
		t.Fatal(err)
	}
	marker := dir + "/ran"
	err := RunInWindow("backend/w", "setup", dir, "echo $WS_PASSED > "+marker+"; sleep 0.3", map[string]string{"WS_PASSED": "yes"})
	if err != nil {
		t.Fatalf("RunInWindow: %v", err)
	}
	if !WindowExists("backend/w", "setup") {
		t.Fatal("setup window missing while its command runs")
	}
	deadline := time.Now().Add(5 * time.Second)
	for WindowExists("backend/w", "setup") {
		if time.Now().After(deadline) {
			t.Fatal("setup window still open after its command exited")
		}
		time.Sleep(50 * time.Millisecond)
	}
	got, _ := os.ReadFile(marker)
	if strings.TrimSpace(string(got)) != "yes" {
		t.Errorf("window env: marker = %q, want yes", got)
	}
}

func TestWindowExistsIsFalseForAnotherName(t *testing.T) {
	privateServer(t)
	if err := CreateSession("backend/v", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if WindowExists("backend/v", "setup") {
		t.Error("WindowExists = true for a window that was never made")
	}
}
