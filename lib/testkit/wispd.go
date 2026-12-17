package testkit

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"wisp/lib/client"
	"wisp/lib/gateway/launchd/launchdtest"
)

// These run the test-built wisp as `wisp _daemon`, with a HOME and
// XDG_STATE_HOME of the test's own. They signal only the daemons they
// started, by pid.

// Wispd is a wispd a test started, and the fake launchctl its commands
// kick.
type Wispd struct {
	client.Paths
	Fake *launchdtest.Fake
	Home string // the HOME it runs with, which the test has too
	proc *DaemonProc
}

// Stop stops the wispd, by SIGTERM to its pid, and waits for it.
func (w Wispd) Stop(t *testing.T) { t.Helper(); w.proc.Stop(t) }

// Log is what the wispd has logged so far.
func (w Wispd) Log() string { return w.proc.Log() }

// Daemon sets HOME, XDG_STATE_HOME and a fake launchctl for this test,
// starts wispd there, and waits for health. A command the test runs, in
// this process or a wisp it starts with this environment, finds it
// answering with its own build. env is added to wispd's environment
// (WISP_TEST_NOW stops its clock).
func Daemon(t *testing.T, env ...string) Wispd {
	t.Helper()
	return DaemonIn(t, t.TempDir(), env...)
}

// DaemonIn is Daemon with HOME at home, where the test may have written
// config.toml before wispd starts.
func DaemonIn(t *testing.T, home string, env ...string) Wispd {
	t.Helper()
	Wisp(t) // before HOME moves: go build keeps its caches under HOME
	state, p := DaemonState(t)
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", state)
	f := launchdtest.NewFake(t)
	f.Answer("print", "", 113) // not loaded: nothing launchd runs
	d := StartDaemon(t, append(WispdEnv(home, state), env...))
	WaitHealthy(t, p.Socket)
	return Wispd{Paths: p, Fake: f, Home: home, proc: d}
}

// IsolatedState gives a test that runs a command in this process a HOME
// and a state folder of its own, with a wispd there (DaemonIn) that made
// the store. HOME holds .config/wisp/config.toml, whose tasks_dir is
// $HOME/tasks, followed by any toml given. Claude Code's config is under
// that HOME too, never CLAUDE_CONFIG_DIR. It clears WISP_STATE_DIR, so
// the state folder is XDG_STATE_HOME's, and TMUX_PANE, so deciding who
// is calling asks no tmux. It returns the wispd, with HOME as its Home.
func IsolatedState(t *testing.T, toml ...string) Wispd {
	t.Helper()
	home := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	dir := filepath.Join(home, ".config", "wisp")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	config := fmt.Sprintf("tasks_dir = %q\n", filepath.Join(home, "tasks")) + strings.Join(toml, "\n")
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	w := DaemonIn(t, home)
	t.Setenv("WISP_STATE_DIR", "")
	t.Setenv("TMUX_PANE", "")
	return w
}

// daemonEnvProblems says what in env would let a test's wispd reach a
// real Claude or the desktop, or change things on a timer behind the
// test's back: the claude first on its PATH isn't one a test wrote (under
// the temporary folders), its notifier isn't a log or off, or its chores
// aren't manual. Every wispd a test starts is checked (LaunchDaemon).
func daemonEnvProblems(env []string) []string {
	vars := map[string]string{}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		vars[k] = v // the last one wins, as exec's
	}
	var problems []string
	switch claude := lookPathIn(vars["PATH"], "claude"); {
	case claude == "":
		problems = append(problems, "no claude on PATH: put a failing one first")
	case !underTestFolders(claude):
		problems = append(problems, "claude on PATH is "+claude+", not a test's")
	}
	if n := vars["WISP_NOTIFIER"]; n != "off" && !strings.HasPrefix(n, "log:") {
		problems = append(problems, fmt.Sprintf("WISP_NOTIFIER is %q, not off or log:<file>", n))
	}
	if c := vars["WISP_TEST_CHORES"]; c != "manual" {
		problems = append(problems, fmt.Sprintf("WISP_TEST_CHORES is %q, not manual", c))
	}
	return problems
}

// CheckDaemonEnv fails the test when env would let a test's wispd reach a
// real Claude or the desktop, or run chores on a timer.
func CheckDaemonEnv(t *testing.T, env []string) {
	t.Helper()
	if p := daemonEnvProblems(env); len(p) > 0 {
		t.Fatalf("a test's wispd would reach a real Claude or the desktop: %s", strings.Join(p, "; "))
	}
}

// lookPathIn is the first executable named name in path's folders, "" for
// none.
func lookPathIn(path, name string) string {
	for _, dir := range filepath.SplitList(path) {
		p := filepath.Join(dir, name)
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
			return p
		}
	}
	return ""
}

// underTestFolders reports whether p is under the temporary folders tests
// write to: os.TempDir() or /tmp, links resolved.
func underTestFolders(p string) bool {
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return false
	}
	for _, dir := range []string{os.TempDir(), "/tmp"} {
		d, err := filepath.EvalSymlinks(dir)
		if err == nil && strings.HasPrefix(real, d+string(os.PathSeparator)) {
			return true
		}
	}
	return false
}

// DaemonState returns an XDG_STATE_HOME of the test's own and the paths
// wispd keeps in it. When t.TempDir() is too deep for the socket path, it
// uses a short folder under /tmp, removed when the test ends.
// clienttest.Paths can't serve here: its folder is the state folder itself,
// and wisp _daemon finds that folder as $XDG_STATE_HOME/wisp.
func DaemonState(t *testing.T) (state string, p client.Paths) {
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

// DaemonProc is a `wisp _daemon` the test started.
type DaemonProc struct {
	cmd    *exec.Cmd
	stderr *LockedBuffer
	done   chan struct{}
	logged bool // Stop logged stderr
}

// LockedBuffer is a buffer one goroutine reads while another writes it, as
// a test reads a daemon's stderr.
type LockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *LockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *LockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// WispdEnv is the environment of a wisp _daemon whose HOME and
// XDG_STATE_HOME are the test's: this PATH, whose first claude is Main's
// failing one; this WISP_TMUX_SOCKET (Main's, where no server runs,
// unless the test names its own); no wait after a failed start; notes
// written to notes.log in state, not posted; and no chore on a timer (a
// test runs one through its test route).
func WispdEnv(home, state string) []string {
	return []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "XDG_STATE_HOME=" + state,
		"WISP_TMUX_SOCKET=" + os.Getenv("WISP_TMUX_SOCKET"), "WISP_FAILED_START_WAIT=0s",
		"WISP_NOTIFIER=log:" + filepath.Join(state, "notes.log"), "WISP_TEST_CHORES=manual"}
}

// stopWait is how long a daemon has to exit after SIGTERM: launchd's
// default ExitTimeOut, which it gets outside the tests (wisp's plist sets
// none). Its stop can take seconds: up to ReleaseWait (5 s) for its runs,
// then its store's close, whose last checkpoint a busy disk can hold up.
const stopWait = 20 * time.Second

// StartDaemon runs the test-built wisp _daemon with env; it stops it by
// SIGTERM to its pid in Cleanup, then SIGKILL after stopWait.
func StartDaemon(t *testing.T, env []string) *DaemonProc {
	t.Helper()
	d := LaunchDaemon(t, env)
	t.Cleanup(func() { d.Stop(t) })
	return d
}

// LaunchDaemon runs the test-built wisp _daemon with env. The caller stops
// it, with Stop. It refuses an env that would let wispd reach a real
// Claude or the desktop (CheckDaemonEnv).
func LaunchDaemon(t *testing.T, env []string) *DaemonProc {
	t.Helper()
	return LaunchDaemonFrom(t, Wisp(t), env)
}

// LaunchDaemonFrom is LaunchDaemon, running the wisp at exe: a copy of the
// test build a test may replace, as an upgrade does.
func LaunchDaemonFrom(t *testing.T, exe string, env []string) *DaemonProc {
	t.Helper()
	CheckDaemonEnv(t, env)
	cmd := exec.Command(exe, "_daemon")
	cmd.Env = env
	d := &DaemonProc{cmd: cmd, stderr: &LockedBuffer{}, done: make(chan struct{})}
	cmd.Stderr = d.stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() {
		_ = cmd.Wait()
		close(d.done)
	}()
	return d
}

// Stop ends the daemon, unless it has ended: SIGTERM to its pid, then
// SIGKILL after stopWait. When the test failed, it logs the daemon's stderr.
func (d *DaemonProc) Stop(t *testing.T) {
	t.Helper()
	defer func() {
		if t.Failed() && !d.logged {
			d.logged = true
			t.Logf("wisp _daemon (pid %d) stderr:\n%s", d.cmd.Process.Pid, d.stderr)
		}
	}()
	if d.Exited() {
		return
	}
	_ = d.cmd.Process.Signal(syscall.SIGTERM) // only the pid this test started; it may have just exited
	select {
	case <-d.done:
	case <-time.After(stopWait):
		pid := d.cmd.Process.Pid
		t.Errorf("wisp _daemon (pid %d) didn't stop within %s of SIGTERM; killing it", pid, stopWait)
		d.explainStuck(t)
		_ = d.cmd.Process.Signal(syscall.SIGKILL)
		select {
		case <-d.done:
		case <-time.After(5 * time.Second):
			t.Errorf("wisp _daemon (pid %d): its stderr is still open 5 s after SIGKILL; a process it started holds it", pid)
		}
	}
}

// explainStuck logs what a daemon that didn't stop after SIGTERM is doing,
// for the next time it happens. When its process has exited, Wait is still
// waiting for its stderr to close: a process it started holds it. When the
// process still runs, it logs each thread's state, then sends SIGQUIT, on
// which the Go runtime writes every goroutine's stack to stderr, which
// Stop logs, and exits.
func (d *DaemonProc) explainStuck(t *testing.T) {
	t.Helper()
	pid := d.cmd.Process.Pid
	// Signal 0 sends nothing. Through Process it fails once Wait has reaped
	// the process, so it never reaches another process given the same pid.
	if err := d.cmd.Process.Signal(syscall.Signal(0)); errors.Is(err, os.ErrProcessDone) {
		t.Logf("wisp _daemon (pid %d) has exited, but a process it started still holds its stderr", pid)
		return
	}
	if threads := threadStates(pid); threads != "" {
		t.Logf("wisp _daemon (pid %d) threads (id, state, kernel wait):\n%s", pid, threads)
	}
	_ = d.cmd.Process.Signal(syscall.SIGQUIT)
	select {
	case <-d.done:
	case <-time.After(2 * time.Second): // a thread stuck in the kernel can't take the signal
	}
}

// threadStates is each thread of process pid as Linux's /proc gives it:
// its id, its state (D: waiting on the disk, S: sleeping, R: running) and
// the kernel function it waits in. It is "" where there is no /proc.
func threadStates(pid int) string {
	dir := fmt.Sprintf("/proc/%d/task", pid)
	tasks, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	var b strings.Builder
	for _, task := range tasks {
		stat, _ := os.ReadFile(filepath.Join(dir, task.Name(), "stat"))
		wchan, _ := os.ReadFile(filepath.Join(dir, task.Name(), "wchan"))
		// stat reads "tid (name) state ...": the state follows the last ")".
		state := "?"
		if i := bytes.LastIndexByte(stat, ')'); i >= 0 {
			if f := strings.Fields(string(stat[i+1:])); len(f) > 0 {
				state = f[0]
			}
		}
		fmt.Fprintf(&b, "%s %s %s\n", task.Name(), state, wchan)
	}
	return b.String()
}

// Signal sends sig to the daemon's pid, and fails the test when it can't.
func (d *DaemonProc) Signal(t *testing.T, sig os.Signal) {
	t.Helper()
	if err := d.cmd.Process.Signal(sig); err != nil {
		t.Fatal(err)
	}
}

// ExitCode waits for the daemon to exit, stopWait at most, and returns its
// code (-1 for a signal).
func (d *DaemonProc) ExitCode(t *testing.T) int {
	t.Helper()
	select {
	case <-d.done:
		return d.cmd.ProcessState.ExitCode()
	case <-time.After(stopWait):
		t.Fatalf("wisp _daemon (pid %d) didn't exit within %s", d.cmd.Process.Pid, stopWait)
		return 0
	}
}

// Exited reports whether the daemon has exited.
func (d *DaemonProc) Exited() bool {
	select {
	case <-d.done:
		return true
	default:
		return false
	}
}

// Pid is the daemon's process id.
func (d *DaemonProc) Pid() int { return d.cmd.Process.Pid }

// Log is what the daemon has written to stderr so far.
func (d *DaemonProc) Log() string { return d.stderr.String() }

// Healthy reports whether a daemon answers health on socket.
func Healthy(socket string) bool {
	return client.New(socket).Up(context.Background(), client.ProbeBudget)
}

// WaitHealthy fails the test unless a daemon answers health within 10 s.
func WaitHealthy(t *testing.T, socket string) {
	t.Helper()
	// 10 s, not 2: a plain go test ./... runs e2e and the apps at once,
	// and a test wispd on a loaded machine can take over 2 s to start.
	deadline := time.Now().Add(10 * time.Second)
	for !Healthy(socket) {
		if time.Now().After(deadline) {
			t.Fatal("wispd didn't answer health within 10 s")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
