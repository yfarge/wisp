package e2e

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"wisp/lib/client"
	"wisp/lib/domain-orchestration/addtest"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/testkit"
)

// These tests run the test-built wisp as `wisp _daemon`, with a HOME and
// XDG_STATE_HOME of their own. They signal only the daemons they started,
// by pid.

func TestDaemonServesAndStopsOnSIGTERM(t *testing.T) {
	state, p := testkit.DaemonState(t)
	socket := p.Socket
	d := testkit.StartDaemon(t, testkit.WispdEnv(t.TempDir(), state))
	testkit.WaitHealthy(t, socket)

	d.Signal(t, syscall.SIGTERM)
	if code := d.ExitCode(t); code != 0 {
		t.Errorf("exit code = %d, want 0", code)
	}
	if _, err := os.Lstat(socket); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the socket file is still there: %v", err)
	}
	log := d.Log()
	if !strings.Contains(log, "wispd started") || !strings.Contains(log, "wispd stopped") {
		t.Errorf("stderr lacks a start and a stop line:\n%s", log)
	}
}

// A wispd that has logged its stop line can still be closing its store,
// whose last checkpoint a busy disk can hold up for seconds (here, a test
// build's wait stands in for it). Stop waits for it as launchd does, and
// doesn't call it stuck.
func TestStopWaitsForAWispdStillClosingItsStore(t *testing.T) {
	state, p := testkit.DaemonState(t)
	d := testkit.LaunchDaemon(t, append(testkit.WispdEnv(t.TempDir(), state), "WISP_TEST_STORE_CLOSE_WAIT=6s"))
	testkit.WaitHealthy(t, p.Socket)

	d.Stop(t) // fails the test if it gives up on the daemon
	if !strings.Contains(d.Log(), "wispd stopped") {
		t.Errorf("stderr lacks the stop line:\n%s", d.Log())
	}
}

func TestDaemonAfterKill9ServesAgain(t *testing.T) {
	state, p := testkit.DaemonState(t)
	socket := p.Socket
	home := t.TempDir()
	first := testkit.StartDaemon(t, testkit.WispdEnv(home, state))
	testkit.WaitHealthy(t, socket)
	first.Signal(t, syscall.SIGKILL)
	first.ExitCode(t)
	if _, err := os.Lstat(socket); err != nil {
		t.Fatalf("kill -9 should leave the socket file: %v", err)
	}
	if testkit.Healthy(socket) {
		t.Fatal("a killed daemon answered health")
	}

	second := testkit.StartDaemon(t, testkit.WispdEnv(home, state))
	testkit.WaitHealthy(t, socket)
	second.Signal(t, syscall.SIGTERM)
	if code := second.ExitCode(t); code != 0 {
		t.Errorf("exit code = %d, want 0", code)
	}
}

func TestTwoDaemonsStartedAtOnceLeaveOneServing(t *testing.T) {
	state, p := testkit.DaemonState(t)
	socket := p.Socket
	home := t.TempDir()
	a := testkit.StartDaemon(t, testkit.WispdEnv(home, state))
	b := testkit.StartDaemon(t, testkit.WispdEnv(home, state))

	var loser, winner *testkit.DaemonProc
	deadline := time.Now().Add(10 * time.Second)
	for loser == nil {
		switch {
		case a.Exited():
			loser, winner = a, b
		case b.Exited():
			loser, winner = b, a
		case time.Now().After(deadline):
			t.Fatal("neither daemon exited within 10 s")
		default:
			time.Sleep(10 * time.Millisecond)
		}
	}
	if code := loser.ExitCode(t); code != 0 {
		t.Errorf("the second daemon's exit code = %d, want 0", code)
	}
	if log := loser.Log(); !strings.Contains(log, "another wispd holds the lock") {
		t.Errorf("the second daemon didn't say another holds the lock:\n%s", log)
	}
	testkit.WaitHealthy(t, socket)
	if winner.Exited() {
		t.Fatal("the daemon holding the lock exited")
	}
	winner.Signal(t, syscall.SIGTERM)
	if code := winner.ExitCode(t); code != 0 {
		t.Errorf("exit code = %d, want 0", code)
	}
}

// testkit.Daemon's wispd asks only the test's tmux server, the one
// WISP_TMUX_SOCKET names, never the default one. A tmux first on PATH
// records each call and fails, so nothing reaches a real server.
func TestTestDaemonsWispdAsksOnlyTheTestsTmuxServer(t *testing.T) {
	bin := t.TempDir()
	calls := filepath.Join(bin, "calls")
	shim := "#!/bin/sh\necho \"args=$* WISP_TMUX_SOCKET=${WISP_TMUX_SOCKET-<unset>}\" >> " + calls + "\nexit 1\n"
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte(shim), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	w := testkit.Daemon(t)
	st, err := sqlite.OpenCurrent(w.DB)
	if err != nil {
		t.Fatal(err)
	}
	addtest.Worktree(t, st, "backend", "a")
	st.Close()
	if _, err := client.New(w.Socket).Tasks(context.Background(), 5*time.Second); err != nil {
		t.Fatal(err)
	}

	b, err := os.ReadFile(calls)
	if err != nil {
		t.Fatalf("wispd's read ran no tmux: %v", err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if !strings.Contains(line, "-L "+os.Getenv("WISP_TMUX_SOCKET")+" ") {
			t.Errorf("wispd ran tmux without the test's socket: %s", line)
		}
	}
}

// The test binary and the wisp it builds both report build devel (R1), so
// a command run by a test finds the test's wispd already on its build.
func TestTheTestBuildAndTheBuiltWispdSeeNoSkew(t *testing.T) {
	testkit.Wisp(t) // before HOME moves: go build keeps its caches under HOME
	home := t.TempDir()
	state, p := testkit.DaemonState(t)
	testkit.StartDaemon(t, testkit.WispdEnv(home, state))
	testkit.WaitHealthy(t, p.Socket)

	var kicks, restarts atomic.Int32
	r := client.Reach{
		Paths: p,
		Launcher: client.Launcher{
			Kick:    func() error { kicks.Add(1); return nil },
			Restart: func() error { restarts.Add(1); return nil },
			Program: func() (string, error) { return "/opt/wisp/bin/wisp", nil },
			Self:    "/opt/wisp/bin/wisp",
		},
		Wait: 200 * time.Millisecond,
	}
	if _, err := r.Daemon(context.Background()); err != nil {
		t.Fatalf("Daemon = %v, want the test's wispd", err)
	}
	if kicks.Load() != 0 || restarts.Load() != 0 {
		t.Errorf("kicks %d, restarts %d; want none: the builds differ", kicks.Load(), restarts.Load())
	}
}
