package command

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wisp/lib/client"
	"wisp/lib/gateway/launchd/launchdtest"
	"wisp/lib/gateway/sqlite"
)

// testWispd is a wispd a test started, and the fake launchctl its commands
// kick.
type testWispd struct {
	client.Paths
	Fake *launchdtest.Fake
	proc *daemonProc
}

// stop stops the wispd, by SIGTERM to its pid, and waits for it.
func (w testWispd) stop(t *testing.T) { t.Helper(); w.proc.stop(t) }

// log is what the wispd has logged so far.
func (w testWispd) log() string { return w.proc.stderr.String() }

// testDaemon sets HOME, XDG_STATE_HOME and a fake launchctl for this
// test, starts wispd there, and waits for health. A command the test runs,
// in this process or a wisp it starts with this environment, finds it
// answering with its own build. env is added to wispd's environment
// (WISP_TEST_NOW stops its clock).
func testDaemon(t *testing.T, env ...string) testWispd {
	t.Helper()
	return testDaemonIn(t, t.TempDir(), env...)
}

// testDaemonIn is testDaemon with HOME at home, where the test may have
// written config.toml before wispd starts.
func testDaemonIn(t *testing.T, home string, env ...string) testWispd {
	t.Helper()
	builtWisp(t) // before HOME moves: go build keeps its caches under HOME
	state, p := daemonState(t)
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", state)
	f := launchdtest.NewFake(t)
	f.Answer("print", "", 113) // not loaded: nothing launchd runs
	d := startDaemon(t, append(wispdEnv(home, state), env...))
	waitHealthy(t, p.Socket)
	return testWispd{Paths: p, Fake: f, proc: d}
}

// testDaemon's wispd asks only the test's tmux server, the one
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

	w := testDaemon(t)
	st, err := sqlite.OpenCurrent(w.DB)
	if err != nil {
		t.Fatal(err)
	}
	addTaskWorktree(t, st, "backend", "a")
	st.Close()
	if _, _, err := client.New(w.Socket).Tasks(context.Background(), 5*time.Second); err != nil {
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
