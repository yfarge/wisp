package picker

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"wisp/lib/testkit"
)

// RunTmuxInit stops at the first step that fails, in order.
func TestTmuxInitStopsAtTheFirstFailingStep(t *testing.T) {
	testkit.IsolatedState(t)
	bin := t.TempDir()
	log := filepath.Join(bin, "calls")
	script := "#!/bin/sh\necho \"$@\" >> " + log + "\nn=0\nwhile read _; do n=$((n+1)); done < " + log + "\n[ $n -ge 3 ] && { echo boom >&2; exit 1; }\nexit 0\n"
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	if err := RunTmuxInit(nil); err == nil {
		t.Fatal("RunTmuxInit with a tmux that fails on its third call: no error")
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(data), "\n"); n != 3 {
		t.Errorf("tmux was called %d times, want 3 (the steps after the failure must not run):\n%s", n, data)
	}
}

func TestTmuxInitReplacesAPickerSessionNotRunningWispPick(t *testing.T) {
	t.Setenv("WISP_TMUX_SOCKET", "ws-test-pickinit")
	if err := testkit.Command(t, "tmux", "-L", "ws-test-pickinit", "-f", "/dev/null", "new-session", "-d", "-s", "_wisp", "sleep 60").Run(); err != nil {
		t.Fatal(err)
	}
	tidyServer(t, "ws-test-pickinit")
	replaceForeignPicker()
	if testkit.Command(t, "tmux", "-L", "ws-test-pickinit", "has-session", "-t", "=_wisp").Run() == nil {
		t.Error("a _wisp session running something else is still there")
	}
}

// tidyServer, once the private server labelled sock is running, reads its
// socket's path. When the test ends it kills the server, then removes the
// socket file, which tmux leaves behind.
func tidyServer(t *testing.T, sock string) {
	t.Helper()
	out, err := testkit.Command(t, "tmux", "-L", sock, "display-message", "-p", "#{socket_path}").Output()
	t.Cleanup(func() {
		_ = testkit.Command(t, "tmux", "-L", sock, "kill-server").Run() // the server may be gone already
		if err == nil {
			_ = os.Remove(strings.TrimSpace(string(out)))
		}
	})
	if err != nil {
		t.Fatalf("reading the socket path of %s: %v", sock, err)
	}
}

// ws's picker, from before the rename, goes: prefix + s opens _wisp now.
func TestTmuxInitRemovesTheOldWsPicker(t *testing.T) {
	t.Setenv("WISP_TMUX_SOCKET", "ws-test-oldpicker")
	if err := testkit.Command(t, "tmux", "-L", "ws-test-oldpicker", "-f", "/dev/null", "new-session", "-d", "-s", "keep", "sleep 60").Run(); err != nil {
		t.Fatal(err)
	}
	tidyServer(t, "ws-test-oldpicker")
	if err := testkit.Command(t, "tmux", "-L", "ws-test-oldpicker", "-f", "/dev/null", "new-session", "-d", "-s", "_ws", "sleep 60 # ws pick --serve").Run(); err != nil {
		t.Fatal(err)
	}
	removeOldPicker()
	if testkit.Command(t, "tmux", "-L", "ws-test-oldpicker", "has-session", "-t", "=_ws").Run() == nil {
		t.Error("the old _ws picker is still there")
	}
	if testkit.Command(t, "tmux", "-L", "ws-test-oldpicker", "has-session", "-t", "=keep").Run() != nil {
		t.Error("removed another session")
	}
}
