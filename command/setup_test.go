package command

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"

	"wisp/lib/client"
	"wisp/lib/common/errs"
)

func TestTmuxInitReplacesAPickerSessionNotRunningWispPick(t *testing.T) {
	t.Setenv("WISP_TMUX_SOCKET", "ws-test-pickinit")
	if err := exec.Command("tmux", "-L", "ws-test-pickinit", "-f", "/dev/null", "new-session", "-d", "-s", "_wisp", "sleep 60").Run(); err != nil {
		t.Fatal(err)
	}
	tidyServer(t, "ws-test-pickinit")
	replaceForeignPicker()
	if exec.Command("tmux", "-L", "ws-test-pickinit", "has-session", "-t", "=_wisp").Run() == nil {
		t.Error("a _wisp session running something else is still there")
	}
}

// tidyServer, once the private server labelled sock is running, reads its
// socket's path. When the test ends it kills the server, then removes the
// socket file, which tmux leaves behind.
func tidyServer(t *testing.T, sock string) {
	t.Helper()
	out, err := exec.Command("tmux", "-L", sock, "display-message", "-p", "#{socket_path}").Output()
	t.Cleanup(func() {
		_ = exec.Command("tmux", "-L", sock, "kill-server").Run() // the server may be gone already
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
	if err := exec.Command("tmux", "-L", "ws-test-oldpicker", "-f", "/dev/null", "new-session", "-d", "-s", "keep", "sleep 60").Run(); err != nil {
		t.Fatal(err)
	}
	tidyServer(t, "ws-test-oldpicker")
	if err := exec.Command("tmux", "-L", "ws-test-oldpicker", "-f", "/dev/null", "new-session", "-d", "-s", "_ws", "sleep 60 # ws pick --serve").Run(); err != nil {
		t.Fatal(err)
	}
	removeOldPicker()
	if exec.Command("tmux", "-L", "ws-test-oldpicker", "has-session", "-t", "=_ws").Run() == nil {
		t.Error("the old _ws picker is still there")
	}
	if exec.Command("tmux", "-L", "ws-test-oldpicker", "has-session", "-t", "=keep").Run() != nil {
		t.Error("removed another session")
	}
}

// A wait whose wisp was replaced since it started (an upgrade) runs the
// new build in its place, rather than wait on a wispd it can't talk to.
func TestSetupWaitRunsTheNewBuildOnceReplaced(t *testing.T) {
	realReconnect, realExec := reconnect, execSelf
	t.Cleanup(func() { reconnect, execSelf = realReconnect, realExec })
	reconnect = func(context.Context) (*client.Client, error) {
		return nil, errs.New(errs.Internal, "%w", &client.StaleError{Skew: &client.SkewError{}, Replaced: true})
	}
	ran := errors.New("ran the new build")
	execSelf = func() error { return ran }
	if err := waitForSetup("feat/backend"); !errors.Is(err, ran) {
		t.Errorf("waitForSetup once replaced = %v, want the new build run", err)
	}
}
