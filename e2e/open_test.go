package e2e

import (
	"os/exec"
	"runtime"
	"strings"
	"testing"
)

// clientSessions are the sessions the sandbox's terminals show.
func clientSessions(s *sandbox) string {
	out, _ := s.Try(s.Home, "tmux", "-L", s.Sock, "list-clients", "-F", "#{client_session}")
	return strings.TrimSpace(out)
}

// pickerDrawn reports whether the picker reads keys: its shell has started
// it and it has drawn.
func pickerDrawn(s *sandbox) bool {
	out, err := s.Try(s.Home, "tmux", "-L", s.Sock, "capture-pane", "-p", "-t", "=_wisp:")
	return err == nil && strings.TrimSpace(out) != ""
}

// wisp typed in a terminal outside tmux attaches it to the picker, starting
// it the first time, and Esc goes back to that shell, though tmux has
// another session. With no tmux server, wisp starts one.
func TestWispOutsideTmuxOpensThePicker(t *testing.T) {
	s := newSandbox(t, "")
	s.StartWispd()
	for _, state := range []string{"not running", "running", "no tmux server"} {
		if state == "no tmux server" { // as after a reboot
			s.Tmux("kill-server")
		}
		cmd := exec.Command("script", "-q", "/dev/null", s.Bin)
		if runtime.GOOS == "linux" {
			cmd = exec.Command("script", "-qfc", s.Bin, "/dev/null")
		}
		cmd.Dir = s.Home
		cmd.Env = append(append([]string{}, s.Env...), "TERM=xterm-256color")
		stdin, err := cmd.StdinPipe() // script ends at its stdin's end
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = stdin.Close(); _ = cmd.Process.Kill() })
		s.WaitFor("the picker shown, "+state+" before", func() bool { return clientSessions(s) == "_wisp" && pickerDrawn(s) })
		s.Tmux("send-keys", "-t", "=_wisp:", "Escape")
		s.WaitFor("the terminal back at its shell", func() bool { return clientSessions(s) == "" })
		_ = stdin.Close()
		_ = cmd.Wait()
		if !s.HasSession("_wisp") {
			t.Fatal("Esc ended the picker; it stays running")
		}
	}
}

// wisp typed in a tmux pane switches that terminal to the picker, and Esc
// goes back to the pane's session.
func TestWispInsideTmuxOpensThePicker(t *testing.T) {
	s := newSandbox(t, "")
	s.Tmux("new-session", "-d", "-s", "other")
	s.Attach("keep")
	s.TypeIn("=keep:", s.Bin)
	s.WaitFor("the picker shown", func() bool { return clientSessions(s) == "_wisp" && pickerDrawn(s) })
	s.Tmux("send-keys", "-t", "=_wisp:", "Escape")
	s.WaitFor("the terminal back on keep", func() bool { return clientSessions(s) == "keep" })
}
