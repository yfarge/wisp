package command

import (
	"testing"

	"wisp/lib/client"
	"wisp/lib/gateway/launchd/launchdtest"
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
// answering with its own build.
func testDaemon(t *testing.T) testWispd {
	t.Helper()
	return testDaemonIn(t, t.TempDir())
}

// testDaemonIn is testDaemon with HOME at home, where the test may have
// written config.toml before wispd starts.
func testDaemonIn(t *testing.T, home string) testWispd {
	t.Helper()
	builtWisp(t) // before HOME moves: go build keeps its caches under HOME
	state, p := daemonState(t)
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", state)
	f := launchdtest.NewFake(t)
	f.Answer("print", "", 113) // not loaded: nothing launchd runs
	d := startDaemon(t, wispdEnv(home, state))
	waitHealthy(t, p.Socket)
	return testWispd{Paths: p, Fake: f, proc: d}
}
