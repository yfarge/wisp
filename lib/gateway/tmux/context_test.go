package tmux

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// hungTmux puts a tmux on PATH that never answers: it writes its pid to
// the file it returns, then sleeps for 5 s.
func hungTmux(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pid")
	script := "#!/bin/sh\necho $$ > '" + pidFile + "'\nexec sleep 5\n"
	if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return pidFile
}

// startedPid waits for the fake tmux to write its pid.
func startedPid(t *testing.T, pidFile string) int {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(pidFile); err == nil && strings.HasSuffix(string(b), "\n") {
			pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
			if err != nil {
				t.Fatal(err)
			}
			return pid
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the fake tmux didn't start")
	return 0
}

// Each call the status chore and the task watch make with a context kills
// its tmux once the context ends: a hung tmux neither holds the call nor
// outlives wispd.
func TestAHungTmuxIsKilledWhenItsContextEnds(t *testing.T) {
	calls := map[string]func(ctx context.Context) error{
		"ListPanesContext": func(ctx context.Context) error { _, err := ListPanesContext(ctx); return err },
		"ListAllPanesContext": func(ctx context.Context) error {
			_, err := ListAllPanesContext(ctx, "#{pane_id}")
			return err
		},
		"ListAllWindowsContext": func(ctx context.Context) error {
			_, err := ListAllWindowsContext(ctx, "#{window_id}")
			return err
		},
		"DisplayMessageContext": func(ctx context.Context) error {
			_, err := DisplayMessageContext(ctx, "", "#{start_time}")
			return err
		},
		"FocusedSessionsContext": func(ctx context.Context) error { FocusedSessionsContext(ctx); return nil },
		"SetPaneOptionContext":   func(ctx context.Context) error { return SetPaneOptionContext(ctx, "%1", "@k", "v") },
		"ClaimPaneOptionContext": func(ctx context.Context) error {
			_, err := ClaimPaneOptionContext(ctx, "%1", "@k", "v")
			return err
		},
		"SetWindowOptionContext": func(ctx context.Context) error { return SetWindowOptionContext(ctx, "@1", "@k", "v") },
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			pidFile := hungTmux(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan struct{})
			go func() {
				_ = call(ctx)
				close(done)
			}()
			pid := startedPid(t, pidFile)
			cancel()
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("the call didn't return once its context ended")
			}
			if err := syscall.Kill(pid, 0); err == nil {
				t.Errorf("the fake tmux, pid %d, still runs", pid)
			}
		})
	}
}
