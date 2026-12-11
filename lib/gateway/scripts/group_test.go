package scripts

import (
	"context"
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
