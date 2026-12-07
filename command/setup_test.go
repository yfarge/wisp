package command

import (
	"os/exec"
	"strings"
	"testing"

	"ws/config"
	"ws/workspace"
)

func TestSessionWindowsHoldWaitForSetupWindowsUntilSetupSucceeds(t *testing.T) {
	cfg := &config.Config{
		Windows: []config.Window{
			{Name: "claude", Command: "claude"},
			{Name: "server", Command: "pnpm dev", WaitForSetup: true},
			{Name: "shell", WaitForSetup: true},
		},
	}
	w := &workspace.Workspace{Name: "feat", RepoName: "backend"}

	got := sessionWindows(cfg, w, "/bin/ws", true)

	if got[0].Command != "claude" {
		t.Errorf("claude window = %q, want it to start at once", got[0].Command)
	}
	want := "'/bin/ws' setup --wait 'backend/feat' && pnpm dev"
	if got[1].Command != want {
		t.Errorf("server window = %q, want %q", got[1].Command, want)
	}
	if got[2].Command != "" {
		t.Errorf("a window with no command got %q", got[2].Command)
	}

	plain := sessionWindows(cfg, w, "/bin/ws", false)
	if plain[1].Command != "pnpm dev" {
		t.Errorf("with no setup configured, server window = %q, want pnpm dev", plain[1].Command)
	}
}

func TestShellQuoteSurvivesTheShell(t *testing.T) {
	for _, s := range []string{"plain", "with space", "it's", `a"b$c`} {
		out, err := exec.Command("sh", "-c", "printf %s "+shellQuote(s)).Output()
		if err != nil {
			t.Fatal(err)
		}
		if string(out) != s {
			t.Errorf("shellQuote(%q) came back as %q", s, out)
		}
	}
	if !strings.HasPrefix(shellQuote("x"), "'") {
		t.Error("not single-quoted")
	}
}

func TestTmuxInitReplacesAPickerSessionNotRunningWsPick(t *testing.T) {
	t.Setenv("WS_TMUX_SOCKET", "ws-test-pickinit")
	t.Cleanup(func() { exec.Command("tmux", "-L", "ws-test-pickinit", "kill-server").Run() })
	if err := exec.Command("tmux", "-L", "ws-test-pickinit", "new-session", "-d", "-s", "_ws", "sleep 60").Run(); err != nil {
		t.Fatal(err)
	}
	replaceForeignPicker()
	if exec.Command("tmux", "-L", "ws-test-pickinit", "has-session", "-t", "=_ws").Run() == nil {
		t.Error("a _ws session running something else is still there")
	}
}
