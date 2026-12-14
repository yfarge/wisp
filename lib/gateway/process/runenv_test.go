package process

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wisp/lib/common/stdio"
)

// A process a run spawns starts with the run's environment.
func TestSpawnDetachedUsesTheRunsEnvironment(t *testing.T) {
	t.Setenv("X_ONLY_HERE", "wispd")
	got := filepath.Join(t.TempDir(), "env")
	ctx := stdio.WithEnv(context.Background(), []string{"PATH=" + os.Getenv("PATH"), "X_FROM_SHELL=1"})
	if err := SpawnDetached(ctx, []string{"sh", "-c", `echo "shell=$X_FROM_SHELL here=$X_ONLY_HERE" > ` + got + ".tmp; mv " + got + ".tmp " + got}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		b, err := os.ReadFile(got)
		if err == nil {
			if s := strings.TrimSpace(string(b)); s != "shell=1 here=" {
				t.Errorf("the child saw %q, want the run's environment only", s)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the detached child never wrote its environment")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
