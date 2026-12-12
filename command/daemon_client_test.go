package command

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"wisp/lib/client"
	"wisp/lib/common/errs"
	"wisp/lib/gateway/launchd"
	"wisp/lib/gateway/launchd/launchdtest"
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

// testReach is reach for a wispd in p, with kick and restart counted.
func testReach(p client.Paths, kick, restart *kicks) reach {
	return reach{paths: p, kick: kick.kick, restart: restart.kick, wait: 200 * time.Millisecond}
}

// The test binary and the wisp it builds both report build devel (R1), so
// a command run by a test finds the test's wispd already on its build.
func TestTheTestBuildAndTheBuiltWispdSeeNoSkew(t *testing.T) {
	builtWisp(t) // before HOME moves: go build keeps its caches under HOME
	home := t.TempDir()
	state, p := daemonState(t)
	startDaemon(t, home, state)
	waitHealthy(t, p.Socket)

	var kick, restart kicks
	if _, err := testReach(p, &kick, &restart).daemon(context.Background()); err != nil {
		t.Fatalf("daemon = %v, want the test's wispd", err)
	}
	if kick.count() != 0 || restart.count() != 0 {
		t.Errorf("kicks %d, restarts %d; want none: the builds differ", kick.count(), restart.count())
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
	_, err := testReach(p, &kick, &restart).daemon(context.Background())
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

	_, err := daemon(context.Background())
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
	_, err := testReach(p, &kick, &restart).daemon(context.Background())
	if errs.CodeOf(err) != errs.Internal || err.Error() != "wispd isn't running: start it with wisp _daemon" {
		t.Fatalf("err = %q (code %q)", err, errs.CodeOf(err))
	}
}

func TestKickQuietlyKicksOncePerTwoSeconds(t *testing.T) {
	_, p := daemonState(t)
	var k kicks
	t0 := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	for _, at := range []time.Duration{0, 50 * time.Millisecond, 100 * time.Millisecond} {
		kickQuietly(p, k.kick, t0.Add(at))
	}
	if k.count() != 1 {
		t.Fatalf("three calls in 100 ms kicked %d times, want 1", k.count())
	}
	kickQuietly(p, k.kick, t0.Add(2*time.Second))
	if k.count() != 2 {
		t.Fatalf("a call 2 s on kicked %d times in all, want 2", k.count())
	}
	if _, err := os.Stat(filepath.Join(p.Spool, "kicked")); err != nil {
		t.Errorf("no spool/kicked: %v", err)
	}
}

func TestKickQuietlyLogsItsErrorToHookLog(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	state, p := daemonState(t)
	t.Setenv("XDG_STATE_HOME", state)
	k := kicks{err: errors.New("launchctl broke")}
	kickQuietly(p, k.kick, time.Now())
	b, err := os.ReadFile(hookLog())
	if err != nil || !strings.Contains(string(b), "launchctl broke") {
		t.Fatalf("hook.log = %q (%v), want the kick's error", b, err)
	}
}

func TestDetachedKickRunsLaunchctlKickstart(t *testing.T) {
	f := launchdtest.NewFake(t)
	if err := detachedKick(); err != nil {
		t.Fatal(err)
	}
	f.WaitCalls(1)
	if f.Kicked() != 1 {
		t.Errorf("Kicked = %d, want 1", f.Kicked())
	}
}
