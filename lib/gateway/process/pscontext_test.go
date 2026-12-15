package process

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

// A hung ps, run with a context, is killed once the context ends: it
// neither holds the status chore nor outlives wispd.
func TestAHungPsIsKilledWhenItsContextEnds(t *testing.T) {
	calls := map[string]func(ctx context.Context) error{
		"TableWithArgsContext": func(ctx context.Context) error { _, err := TableWithArgsContext(ctx); return err },
		"StartTimesContext":    func(ctx context.Context) error { _, err := StartTimesContext(ctx, []string{"1"}); return err },
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			pidFile := filepath.Join(dir, "pid")
			script := "#!/bin/sh\necho $$ > '" + pidFile + "'\nexec sleep 5\n"
			if err := os.WriteFile(filepath.Join(dir, "ps"), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- call(ctx) }()
			pid := 0
			for deadline := time.Now().Add(5 * time.Second); pid == 0; time.Sleep(5 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("the fake ps didn't start")
				}
				if b, err := os.ReadFile(pidFile); err == nil && strings.HasSuffix(string(b), "\n") {
					pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
				}
			}
			cancel()
			select {
			case err := <-done:
				if err == nil {
					t.Error("a killed ps gave no error")
				}
			case <-time.After(2 * time.Second):
				t.Fatal("the call didn't return once its context ended")
			}
			if err := syscall.Kill(pid, 0); err == nil {
				t.Errorf("the fake ps, pid %d, still runs", pid)
			}
		})
	}
}
