package command

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"wisp/lib/client"
)

// These tests run the test-built wisp as `wisp _daemon`, with a HOME and
// XDG_STATE_HOME of their own. They signal only the daemons they started,
// by pid.

// daemonState returns an XDG_STATE_HOME of the test's own and the paths
// wispd keeps in it. When t.TempDir() is too deep for the socket path, it
// uses a short folder under /tmp, removed when the test ends.
// clienttest.Paths can't serve here: its folder is the state folder itself,
// and wisp _daemon finds that folder as $XDG_STATE_HOME/wisp.
func daemonState(t *testing.T) (state string, p client.Paths) {
	t.Helper()
	state = t.TempDir()
	if p = client.PathsIn(filepath.Join(state, "wisp")); p.Check() == nil {
		return state, p
	}
	dir, err := os.MkdirTemp("/tmp", "wd-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir, client.PathsIn(filepath.Join(dir, "wisp"))
}

// daemonProc is a `wisp _daemon` the test started.
type daemonProc struct {
	cmd    *exec.Cmd
	stderr *lockedBuffer
	done   chan struct{}
}

// lockedBuffer is stderr, read while the daemon writes it.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func startDaemon(t *testing.T, home, state string) *daemonProc {
	t.Helper()
	cmd := exec.Command(builtWisp(t), "_daemon")
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "XDG_STATE_HOME=" + state}
	d := &daemonProc{cmd: cmd, stderr: &lockedBuffer{}, done: make(chan struct{})}
	cmd.Stderr = d.stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() {
		_ = cmd.Wait()
		close(d.done)
	}()
	t.Cleanup(func() {
		select {
		case <-d.done:
		default:
			_ = cmd.Process.Signal(syscall.SIGKILL) // only the pid this test started
			<-d.done
		}
		if t.Failed() {
			t.Logf("wisp _daemon (pid %d) stderr:\n%s", cmd.Process.Pid, d.stderr)
		}
	})
	return d
}

func (d *daemonProc) signal(t *testing.T, sig os.Signal) {
	t.Helper()
	if err := d.cmd.Process.Signal(sig); err != nil {
		t.Fatal(err)
	}
}

// exitCode waits for the daemon to exit and returns its code (-1 for a signal).
func (d *daemonProc) exitCode(t *testing.T) int {
	t.Helper()
	select {
	case <-d.done:
		return d.cmd.ProcessState.ExitCode()
	case <-time.After(10 * time.Second):
		t.Fatalf("wisp _daemon (pid %d) didn't exit within 10 s", d.cmd.Process.Pid)
		return 0
	}
}

func (d *daemonProc) exited() bool {
	select {
	case <-d.done:
		return true
	default:
		return false
	}
}

// healthy reports whether a daemon answers health on socket.
func healthy(socket string) bool {
	return client.New(socket).Up(context.Background(), client.ProbeBudget)
}

// waitHealthy fails the test unless a daemon answers health within 2 s.
func waitHealthy(t *testing.T, socket string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !healthy(socket) {
		if time.Now().After(deadline) {
			t.Fatal("wispd didn't answer health within 2 s")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestDaemonServesAndStopsOnSIGTERM(t *testing.T) {
	state, p := daemonState(t)
	socket := p.Socket
	d := startDaemon(t, t.TempDir(), state)
	waitHealthy(t, socket)

	d.signal(t, syscall.SIGTERM)
	if code := d.exitCode(t); code != 0 {
		t.Errorf("exit code = %d, want 0", code)
	}
	if _, err := os.Lstat(socket); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the socket file is still there: %v", err)
	}
	log := d.stderr.String()
	if !strings.Contains(log, "wispd started") || !strings.Contains(log, "wispd stopped") {
		t.Errorf("stderr lacks a start and a stop line:\n%s", log)
	}
}

func TestDaemonAfterKill9ServesAgain(t *testing.T) {
	state, p := daemonState(t)
	socket := p.Socket
	home := t.TempDir()
	first := startDaemon(t, home, state)
	waitHealthy(t, socket)
	first.signal(t, syscall.SIGKILL)
	first.exitCode(t)
	if _, err := os.Lstat(socket); err != nil {
		t.Fatalf("kill -9 should leave the socket file: %v", err)
	}
	if healthy(socket) {
		t.Fatal("a killed daemon answered health")
	}

	second := startDaemon(t, home, state)
	waitHealthy(t, socket)
	second.signal(t, syscall.SIGTERM)
	if code := second.exitCode(t); code != 0 {
		t.Errorf("exit code = %d, want 0", code)
	}
}

func TestTwoDaemonsStartedAtOnceLeaveOneServing(t *testing.T) {
	state, p := daemonState(t)
	socket := p.Socket
	home := t.TempDir()
	a := startDaemon(t, home, state)
	b := startDaemon(t, home, state)

	var loser, winner *daemonProc
	deadline := time.Now().Add(10 * time.Second)
	for loser == nil {
		switch {
		case a.exited():
			loser, winner = a, b
		case b.exited():
			loser, winner = b, a
		case time.Now().After(deadline):
			t.Fatal("neither daemon exited within 10 s")
		default:
			time.Sleep(10 * time.Millisecond)
		}
	}
	if code := loser.exitCode(t); code != 0 {
		t.Errorf("the second daemon's exit code = %d, want 0", code)
	}
	if log := loser.stderr.String(); !strings.Contains(log, "another wispd holds the lock") {
		t.Errorf("the second daemon didn't say another holds the lock:\n%s", log)
	}
	waitHealthy(t, socket)
	if winner.exited() {
		t.Fatal("the daemon holding the lock exited")
	}
	winner.signal(t, syscall.SIGTERM)
	if code := winner.exitCode(t); code != 0 {
		t.Errorf("exit code = %d, want 0", code)
	}
}
