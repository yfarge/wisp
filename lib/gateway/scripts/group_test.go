package scripts

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// unreaped reports whether pid is a process that hasn't been reaped: one
// that runs, or a zombie.
func unreaped(pid int) bool {
	out, err := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
	return err == nil && strings.TrimSpace(string(out)) != ""
}

// watchSignals has signalGroup check, before each signal, that the
// group's leader isn't reaped yet; a reaped leader's id could belong to
// another process. It returns the groups signalled and the ones signalled
// too late, which it doesn't pass on.
func watchSignals(t *testing.T) (signalled, late func() []int) {
	t.Helper()
	var mu sync.Mutex
	var all, bad []int
	real := signalGroup
	signalGroup = func(pgid int) {
		mu.Lock()
		defer mu.Unlock()
		all = append(all, pgid)
		if !unreaped(pgid) {
			bad = append(bad, pgid) // and not passed on: that id may be another process's now
			return
		}
		real(pgid)
	}
	t.Cleanup(func() { signalGroup = real })
	get := func(s *[]int) func() []int {
		return func() []int { mu.Lock(); defer mu.Unlock(); return append([]int(nil), *s...) }
	}
	return get(&all), get(&bad)
}

// A command that ends by itself just as its deadline comes: wisp never
// signals its group once its leader is reaped.
func TestAGroupIsNeverSignalledAfterItsLeaderIsReaped(t *testing.T) {
	signalled, late := watchSignals(t)
	for i := range 40 {
		ctx, cancel := context.WithTimeout(context.Background(), time.Duration(i%8)*time.Millisecond)
		_ = RunContext(ctx, "teardown", []string{"exit 0"}, nil, t.TempDir(), Env{})
		cancel()
		RunHook(Hook{Command: "exit 0", Dir: t.TempDir(), Timeout: time.Duration(i%8+1) * time.Millisecond})
	}
	if bad := late(); len(bad) > 0 {
		t.Errorf("signalled groups %v after their leaders were reaped", bad)
	}
	t.Logf("%d groups signalled", len(signalled()))
}

// A hook past its timeout: its whole group goes, a process it left in the
// background holding its output included.
func TestRunHookEndsItsGroupAtTheTimeout(t *testing.T) {
	signalled, late := watchSignals(t)
	for _, c := range []struct{ name, script string }{
		{"still running", `sleep 30 & echo $! > bg; echo $$ > sh; wait`},
		{"its leader gone", `sleep 30 & echo $! > bg; echo $$ > sh; echo started`},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			start := time.Now()
			code, _, stderr := RunHook(Hook{Command: c.script, Dir: dir, Timeout: 200 * time.Millisecond})
			if code != 1 || !strings.Contains(string(stderr), "timed out after 200ms") {
				t.Errorf("got %d, %q; want 1 and timed out after 200ms", code, stderr)
			}
			if took := time.Since(start); took > 5*time.Second {
				t.Errorf("RunHook took %v; want it to end at its timeout", took)
			}
			for _, name := range []string{"sh", "bg"} {
				b, err := os.ReadFile(filepath.Join(dir, name))
				if err != nil {
					t.Fatalf("the hook didn't write %s: %v", name, err)
				}
				pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
				if !gone(t, pid) {
					t.Errorf("%s (pid %d) still runs after the timeout", name, pid)
				}
			}
		})
	}
	if len(signalled()) != 2 || len(late()) != 0 {
		t.Errorf("signalled %v (late %v); want each hook's group once, before its leader was reaped", signalled(), late())
	}
}

// A hook whose leader exits while a process it left in the background
// still holds its output returns a second later, as exec's WaitDelay
// did, and leaves that process alone. (It ends by itself.)
func TestRunHookLeavesABackgroundProcessAfterAGrace(t *testing.T) {
	signalled, _ := watchSignals(t)
	start := time.Now()
	code, stdout, stderr := RunHook(Hook{Command: `sleep 2 & echo started`, Dir: t.TempDir(), Timeout: 10 * time.Second})
	took := time.Since(start)
	if code != 1 || string(stdout) != "started\n" || !strings.Contains(string(stderr), exec.ErrWaitDelay.Error()) {
		t.Errorf("got %d, %q, %q; want 1, its output, and the WaitDelay error", code, stdout, stderr)
	}
	if took < drainGrace || took > drainGrace+time.Second/2 {
		t.Errorf("RunHook took %v; want about %v", took, drainGrace)
	}
	if len(signalled()) != 0 {
		t.Errorf("signalled %v; want nothing", signalled())
	}
}

// A hook that leaves a process in the background holding its stdin, with
// more of it unread than a pipe holds: RunHook still returns by its
// timeout plus the grace. Before the timeout it ends the hook's group,
// the background process included; with a longer timeout it returns
// after the grace and leaves that process, which ends by itself.
func TestRunHookReturnsWhileABackgroundProcessHoldsUnreadStdin(t *testing.T) {
	stdin := bytes.Repeat([]byte("x"), 1<<20)
	hook := `exec 3<&0; sleep 3 >/dev/null 2>&1 & echo $! > bg; exit 0`
	for _, c := range []struct {
		name    string
		timeout time.Duration
		killed  bool
		want    string
		atLeast time.Duration
		atMost  time.Duration
	}{
		{"past its timeout", 300 * time.Millisecond, true, "timed out after 300ms", 300 * time.Millisecond, 300*time.Millisecond + drainGrace},
		{"within its timeout", 10 * time.Second, false, exec.ErrWaitDelay.Error(), drainGrace, 2 * drainGrace},
	} {
		t.Run(c.name, func(t *testing.T) {
			signalled, late := watchSignals(t)
			dir := t.TempDir()
			start := time.Now()
			code, _, stderr := RunHook(Hook{Command: hook, Dir: dir, Stdin: stdin, Timeout: c.timeout})
			took := time.Since(start)
			if code != 1 || !strings.Contains(string(stderr), c.want) {
				t.Errorf("got %d, %q; want 1 and %q", code, stderr, c.want)
			}
			if took < c.atLeast || took > c.atMost {
				t.Errorf("RunHook took %v; want %v to %v", took, c.atLeast, c.atMost)
			}
			if got := len(signalled()); got != map[bool]int{true: 1, false: 0}[c.killed] || len(late()) != 0 {
				t.Errorf("signalled %v (late %v); want the group ended %v", signalled(), late(), c.killed)
			}
			if c.killed {
				b, err := os.ReadFile(filepath.Join(dir, "bg"))
				if err != nil {
					t.Fatal(err)
				}
				pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
				if !gone(t, pid) {
					t.Errorf("the background process (pid %d) outlived the hook's timeout", pid)
				}
			}
		})
	}
}

// RunContext hands exec only files (stdin is /dev/null; output is wisp's
// own), so a process its script leaves in the background never holds up
// its return, and isn't signalled. This one's output goes nowhere, so it
// doesn't hold go test's output open after the test.
func TestRunContextReturnsWhenItsScriptDoes(t *testing.T) {
	signalled, _ := watchSignals(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	start := time.Now()
	err := RunContext(ctx, "teardown", []string{`exec 3<&0; sleep 3 >/dev/null 2>&1 & exit 0`}, nil, t.TempDir(), Env{})
	if err != nil || time.Since(start) > time.Second || len(signalled()) != 0 {
		t.Errorf("RunContext = %v after %v, signalled %v; want nil at once, nothing signalled", err, time.Since(start), signalled())
	}
}

// Where wisp can't wait for a leader's exit without reaping it, it fails
// closed: it never signals the group, and waits for the command to end by
// itself, past its deadline.
func TestAGroupIsNeverSignalledWhenItsExitCantBeWaitedFor(t *testing.T) {
	signalled, _ := watchSignals(t)
	real := waitExited
	waitExited = func(int) error { return errors.ErrUnsupported }
	t.Cleanup(func() { waitExited = real })

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := RunContext(ctx, "teardown", []string{"sleep 0.3"}, nil, t.TempDir(), Env{})
	if err != nil || time.Since(start) < 300*time.Millisecond {
		t.Errorf("RunContext = %v after %s; want the script to finish by itself", err, time.Since(start))
	}
	if code, _, stderr := RunHook(Hook{Command: "sleep 0.3", Dir: t.TempDir(), Timeout: 20 * time.Millisecond}); code != 0 {
		t.Errorf("RunHook = %d (%s); want it finished by itself", code, stderr)
	}
	if s := signalled(); len(s) != 0 {
		t.Errorf("signalled groups %v, want none", s)
	}
}
