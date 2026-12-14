// Package tmuxtest gives tests terminals and servers of tmux: a terminal
// attached to a session of the test's own server (WISP_TMUX_SOCKET), and
// another server beside it, each ended when the test ends.
package tmuxtest

import (
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"wisp/lib/gateway/tmux"
)

// withoutTmux is this process's environment less TMUX and TMUX_PANE, so a
// tmux it runs reaches only the server it names.
func withoutTmux() []string {
	return slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, "TMUX=") || strings.HasPrefix(kv, "TMUX_PANE=")
	})
}

// Attach attaches a terminal to the session name in the test's tmux
// server (WISP_TMUX_SOCKET), as script gives tmux one, until the test
// ends, and gives the client's name.
func Attach(t *testing.T, name string) string {
	t.Helper()
	label := os.Getenv("WISP_TMUX_SOCKET")
	if label == "" {
		t.Fatal("tmuxtest.Attach without WISP_TMUX_SOCKET, which names the test's own server")
	}
	before := clients()
	// BSD script takes the command after the log file; util-linux's takes
	// it as one -c string.
	cmd := exec.Command("script", "-q", "/dev/null", "tmux", "-L", label, "attach", "-t", "="+name)
	if runtime.GOOS == "linux" {
		cmd = exec.Command("script", "-qfc", "tmux -L "+label+" attach -t ="+name, "/dev/null")
	}
	cmd.Env = append(withoutTmux(), "TERM=xterm-256color")
	stdin, err := cmd.StdinPipe() // script ends at its stdin's end
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stdin.Close(); _ = cmd.Process.Kill(); _ = cmd.Wait() })
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		for _, c := range clients() {
			if !slices.Contains(before, c) {
				return c
			}
		}
	}
	t.Fatalf("no terminal attached to %s", name)
	return ""
}

// Showing is the session the terminal client shows: "" for none.
func Showing(client string) string {
	out, err := tmux.ListClients("", "#{client_name}\t#{client_session}")
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(out, "\n") {
		if name, s, _ := strings.Cut(line, "\t"); name == client {
			return s
		}
	}
	return ""
}

func clients() []string {
	out, err := tmux.ListClients("", "#{client_name}")
	if err != nil {
		return nil
	}
	return strings.Fields(out)
}

// OtherServerWithPane starts a tmux server beside the test's, of its own
// (tmux -L <the test's>-other), with a pane whose id is pane, ends it when
// the test ends, and gives its socket: pane ids repeat across servers.
func OtherServerWithPane(t *testing.T, pane string) string {
	t.Helper()
	label := os.Getenv("WISP_TMUX_SOCKET")
	if label == "" {
		t.Fatal("tmuxtest.OtherServerWithPane without WISP_TMUX_SOCKET")
	}
	label += "-other"
	other := func(args ...string) string {
		cmd := exec.Command("tmux", append([]string{"-L", label}, args...)...)
		cmd.Env = withoutTmux()
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("tmux -L %s %v: %v\n%s", label, args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	got := other("new-session", "-d", "-s", "Y", "-P", "-F", "#{pane_id}")
	socket := other("display-message", "-p", "-t", got, "#{socket_path}")
	t.Cleanup(func() {
		_ = exec.Command("tmux", "-L", label, "kill-server").Run()
		_ = os.Remove(socket) // tmux leaves it
	})
	for i := 0; got != pane; i++ {
		if i > 20 {
			t.Fatalf("the other server's panes passed %s", pane)
		}
		got = other("new-window", "-t", "=Y:", "-P", "-F", "#{pane_id}")
	}
	return socket
}
