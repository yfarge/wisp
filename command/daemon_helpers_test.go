package command

import (
	"context"
	"fmt"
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

// daemonEnvProblems says what in env would let a test's wispd reach a
// real Claude or the desktop, or change things on a timer behind the
// test's back: the claude first on its PATH isn't one a test wrote (under
// the temporary folders), its notifier isn't a log or off, or its chores
// aren't manual. Every wispd a test starts is checked (launchDaemon).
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

// checkDaemonEnv fails the test when env has a daemonEnvProblems.
func checkDaemonEnv(t *testing.T, env []string) {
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

// A wispd a test starts finds a failing claude first on its PATH, writes
// its notes to a log, and runs no chore on a timer: no test reaches a real
// Claude or the desktop. The checker itself refuses an environment that
// has none of the three.
func TestATestsWispdReachesNeitherClaudeNorTheDesktop(t *testing.T) {
	if p := daemonEnvProblems(wispdEnv(t.TempDir(), t.TempDir())); len(p) > 0 {
		t.Errorf("wispdEnv: %q", p)
	}
	s := newSandbox(t, "").withoutDaemon()
	if p := daemonEnvProblems(s.daemonEnv()); len(p) > 0 {
		t.Errorf("the sandbox's wispd: %q", p)
	}
	if p := daemonEnvProblems([]string{"PATH=" + t.TempDir()}); len(p) != 3 {
		t.Errorf("an environment with none of the three: problems %q, want 3", p)
	}
}
