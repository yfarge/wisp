package client_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"wisp/lib/client"
	"wisp/lib/client/clienttest"
	"wisp/lib/common/errs"
	"wisp/lib/gateway/launchd"
	"wisp/lib/gateway/launchd/launchdtest"
	"wisp/lib/gateway/process"
	"wisp/lib/wire"
)

// kicks counts the calls to a kick or restart these tests hand to reach.
type kicks struct {
	mu  sync.Mutex
	n   int
	err error
}

func (k *kicks) kick() error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.n++
	return k.err
}

func (k *kicks) count() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.n
}

// testSelf is the wisp these tests' commands are.
const testSelf = "/opt/wisp/bin/wisp"

// testReach is Reach for a wispd in p, with kick and restart counted, and
// launchd running testSelf.
func testReach(p client.Paths, kick, restart *kicks) client.Reach {
	return client.Reach{
		Paths: p,
		Launcher: client.Launcher{
			Kick:    kick.kick,
			Restart: restart.kick,
			Program: func() (string, error) { return testSelf, nil },
			Self:    testSelf,
		},
		Wait: 200 * time.Millisecond,
	}
}

// daemonState returns an XDG_STATE_HOME of the test's own and the paths
// wispd keeps in it, as testkit.DaemonState does: client's tests can't
// import testkit, which imports client. When t.TempDir() is too deep for
// the socket path, it uses a short folder under /tmp, removed when the
// test ends.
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

// oldWispd answers version with build old, and counts POST /v1/restart,
// after which it answers with newBuild ("" keeps it on old).
type oldWispd struct {
	mu       sync.Mutex
	build    string
	newBuild string
	restarts int
}

func (o *oldWispd) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	o.mu.Lock()
	defer o.mu.Unlock()
	switch {
	case r.URL.Path == wire.PathVersion:
		_ = json.NewEncoder(w).Encode(wire.Version{Build: o.build, API: wire.API, MinAPI: wire.MinAPI, PID: 7})
	case r.Method == http.MethodPost && r.URL.Path == wire.PathRestart:
		o.restarts++
		if o.newBuild != "" {
			o.build = o.newBuild
		}
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte("{}\n"))
	default:
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(wire.Error{Code: wire.CodeNotFound, Message: "no route"})
	}
}

func (o *oldWispd) restarted() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.restarts
}

// reachThroughFakeLaunchd is testReach, but what launchd runs comes from the
// fake launchctl's print, as DefaultReach reads it.
func reachThroughFakeLaunchd(t *testing.T, p client.Paths, kick, restart *kicks, program string) (client.Reach, *launchdtest.Fake) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	f := launchdtest.NewFake(t)
	f.Answer("print", loadedPrint(program, 99), 0)
	def, err := client.DefaultReach()
	if err != nil {
		t.Fatal(err)
	}
	r := testReach(p, kick, restart)
	r.Launcher.Program = def.Launcher.Program
	return r, f
}

// loadedPrint is launchctl print's output for a loaded agent running program.
func loadedPrint(program string, pid int) string {
	return fmt.Sprintf("gui/501/dev.wisp.daemon = {\n\tstate = running\n\tprogram = %s\n\tpid = %d\n\tlast exit code = (never exited)\n}\n", program, pid)
}

// A wispd of another build that launchd runs from another wisp would come
// back on the same build: the command fails at once, as daemon status says.
func TestDaemonOfAnotherBuildRunFromAnotherWispFailsAtOnce(t *testing.T) {
	old := &oldWispd{build: "old", newBuild: wire.ThisBuild()}
	p := clienttest.Stub(t, old)
	var kick, restart kicks
	r, f := reachThroughFakeLaunchd(t, p, &kick, &restart, "/elsewhere/wisp")

	_, err := r.Daemon(context.Background())
	skew := &client.SkewError{ClientBuild: wire.ThisBuild(), DaemonBuild: "old", ClientAPI: wire.API, DaemonMinAPI: wire.MinAPI, DaemonAPI: wire.API}
	want := skew.Summary() + "; " + client.SkewAdvice("/elsewhere/wisp", testSelf)
	if errs.CodeOf(err) != errs.Internal || err == nil || err.Error() != want {
		t.Fatalf("err = %v (code %q), want internal %q", err, errs.CodeOf(err), want)
	}
	if old.restarted() != 0 || restart.count() != 0 || kick.count() != 0 || f.Kicked() != 0 {
		t.Errorf("restart requests %d, launchctl restarts %d, kicks %d, kickstarts %d; want none",
			old.restarted(), restart.count(), kick.count(), f.Kicked())
	}
}

func TestDaemonOfAnotherBuildRunFromThisWispIsRestarted(t *testing.T) {
	old := &oldWispd{build: "old", newBuild: wire.ThisBuild()}
	p := clienttest.Stub(t, old)
	var kick, restart kicks
	r, _ := reachThroughFakeLaunchd(t, p, &kick, &restart, testSelf)

	if _, err := r.Daemon(context.Background()); err != nil {
		t.Fatalf("daemon = %v, want the restarted wispd", err)
	}
	if old.restarted() != 1 {
		t.Errorf("POST /v1/restart came %d times, want 1", old.restarted())
	}
}

// A restarted wispd still on the old build answers: the error says so, not
// that wispd isn't answering.
func TestDaemonStillOnAnotherBuildAfterTheRestartSaysSo(t *testing.T) {
	old := &oldWispd{build: "old"}
	p := clienttest.Stub(t, old)
	var kick, restart kicks
	_, err := testReach(p, &kick, &restart).Daemon(context.Background())
	skew := &client.SkewError{ClientBuild: wire.ThisBuild(), DaemonBuild: "old", ClientAPI: wire.API, DaemonMinAPI: wire.MinAPI, DaemonAPI: wire.API}
	want := skew.Summary() + "; " + client.SkewAdvice(testSelf, testSelf)
	if errs.CodeOf(err) != errs.Internal || err == nil || err.Error() != want {
		t.Fatalf("err = %v (code %q), want internal %q", err, errs.CodeOf(err), want)
	}
	if old.restarted() != 1 {
		t.Errorf("POST /v1/restart came %d times, want 1", old.restarted())
	}
}

func TestDaemonDownFailsWithTheLogTail(t *testing.T) {
	_, p := daemonState(t)
	if err := os.MkdirAll(filepath.Dir(p.Log), 0o700); err != nil {
		t.Fatal(err)
	}
	var log strings.Builder
	for i := 1; i <= 30; i++ {
		fmt.Fprintf(&log, "line %02d\n", i)
	}
	if err := os.WriteFile(p.Log, []byte(log.String()), 0o600); err != nil {
		t.Fatal(err)
	}

	var kick, restart kicks
	_, err := testReach(p, &kick, &restart).Daemon(context.Background())
	if errs.CodeOf(err) != errs.Internal || !errors.Is(err, client.ErrUnavailable) {
		t.Fatalf("err = %v (code %q), want internal and unavailable", err, errs.CodeOf(err))
	}
	msg := err.Error()
	if want := "wispd isn't answering ("; !strings.HasPrefix(msg, want) {
		t.Errorf("err = %q, want it to start %q", msg, want)
	}
	if want := "); the end of " + p.Log + ":\n"; !strings.Contains(msg, want) {
		t.Errorf("err = %q, want it to name the log: %q", msg, want)
	}
	var tail []string
	for i := 11; i <= 30; i++ {
		tail = append(tail, fmt.Sprintf("  line %02d", i))
	}
	if want := ":\n" + strings.Join(tail, "\n"); !strings.HasSuffix(msg, want) {
		t.Errorf("err = %q, want it to end with the log's last 20 lines", msg)
	}
	if strings.Contains(msg, "line 10") {
		t.Errorf("err holds more than 20 lines: %q", msg)
	}
	if kick.count() != 1 {
		t.Errorf("kicked %d times, want 1", kick.count())
	}
}

func TestDaemonNotInstalledSaysInstallHooks(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	state, _ := daemonState(t)
	t.Setenv("XDG_STATE_HOME", state)
	f := launchdtest.NewFake(t)
	f.Answer("kickstart", "Could not find service \"dev.wisp.daemon\" in domain for user gui: 501\n", 113)

	r, err := client.DefaultReach()
	if err != nil {
		t.Fatal(err)
	}
	_, err = r.Daemon(context.Background())
	if errs.CodeOf(err) != errs.Internal || err.Error() != "wispd isn't installed: wisp install-hooks installs it" {
		t.Fatalf("err = %q (code %q)", err, errs.CodeOf(err))
	}
	if !errors.Is(err, launchd.ErrNotInstalled) {
		t.Errorf("err = %v, want it to wrap ErrNotInstalled", err)
	}
	if f.Kicked() != 1 {
		t.Errorf("launchctl kickstart ran %d times, want 1", f.Kicked())
	}
}

func TestDaemonWithoutLaunchctlSaysStartIt(t *testing.T) {
	_, p := daemonState(t)
	var restart kicks
	kick := kicks{err: launchd.ErrNoLaunchctl}
	_, err := testReach(p, &kick, &restart).Daemon(context.Background())
	if errs.CodeOf(err) != errs.Internal || err.Error() != "wispd isn't running: start it with wisp _daemon" {
		t.Fatalf("err = %q (code %q)", err, errs.CodeOf(err))
	}
}

func TestKickQuietlyKicksOncePerTwoSeconds(t *testing.T) {
	_, p := daemonState(t) // a failure logs to hook.log in p, the test's
	var k kicks
	t0 := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	for _, at := range []time.Duration{0, 50 * time.Millisecond, 100 * time.Millisecond} {
		client.KickQuietly(p, k.kick, t0.Add(at))
	}
	if k.count() != 1 {
		t.Fatalf("three calls in 100 ms kicked %d times, want 1", k.count())
	}
	client.KickQuietly(p, k.kick, t0.Add(2*time.Second))
	if k.count() != 2 {
		t.Fatalf("a call 2 s on kicked %d times in all, want 2", k.count())
	}
	if _, err := os.Stat(filepath.Join(p.Spool, "kicked")); err != nil {
		t.Errorf("no spool/kicked: %v", err)
	}
}

func TestKickQuietlyLogsItsErrorToHookLog(t *testing.T) {
	_, p := daemonState(t)
	k := kicks{err: errors.New("launchctl broke")}
	client.KickQuietly(p, k.kick, time.Now())
	b, err := os.ReadFile(p.LogFile("hook.log"))
	if err != nil || !strings.Contains(string(b), "launchctl broke") {
		t.Fatalf("hook.log = %q (%v), want the kick's error", b, err)
	}
}

func TestDetachedKickRunsLaunchctlKickstart(t *testing.T) {
	f := launchdtest.NewFake(t)
	if err := client.KickDetached(); err != nil {
		t.Fatal(err)
	}
	f.WaitCalls(1)
	if f.Kicked() != 1 {
		t.Errorf("Kicked = %d, want 1", f.Kicked())
	}
}

// This wisp's executable is read as the process starts, before any
// command reaches wispd, and compared as wispd's watch compares it: while
// the file stays, it wasn't replaced.
func TestThisWispIsReadAtStartAndNotReplacedWhileItStays(t *testing.T) {
	id, err := process.FileIDOf(process.Self())
	if err != nil {
		t.Fatal(err)
	}
	if atStart, read := client.SelfAtStart(); !read || atStart != id {
		t.Errorf("selfAtStart = %+v (read %v), want %+v", atStart, read, id)
	}
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	r, err := client.DefaultReach()
	if err != nil {
		t.Fatal(err)
	}
	if r.Launcher.Replaced() {
		t.Error("selfReplaced with the executable as it started")
	}
}
