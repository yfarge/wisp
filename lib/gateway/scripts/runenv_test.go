package scripts

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"wisp/lib/common/stdio"
)

// runCtx is a run's context in wispd: the caller's environment, and its
// output going to the run's watchers, not to this process's.
func runCtx(env []string) (context.Context, *bytes.Buffer, *bytes.Buffer) {
	var out, errOut bytes.Buffer
	return stdio.WithOutput(stdio.WithEnv(context.Background(), env), &out, &errOut), &out, &errOut
}

// A workflow's script sees the run's environment, not this process's,
// and writes to the run's output, each stream to its own.
func TestRunContextUsesTheRunsEnvironmentAndOutput(t *testing.T) {
	t.Setenv("X_ONLY_HERE", "wispd")
	env := []string{"PATH=" + os.Getenv("PATH"), "X_FROM_SHELL=1", "WISP_NUMBER=9"}
	for _, c := range []struct {
		name string
		ctx  func(context.Context) context.Context
	}{
		{"in its own group", func(ctx context.Context) context.Context { return ctx }},
		{"in the foreground", InForeground},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx, out, errOut := runCtx(env)
			script := `echo "shell=$X_FROM_SHELL here=$X_ONLY_HERE number=$WISP_NUMBER name=$WISP_NAME"; echo oops >&2`
			if err := RunContext(c.ctx(ctx), "teardown", []string{script}, nil, t.TempDir(), Env{Name: "feat-x"}); err != nil {
				t.Fatal(err)
			}
			if got, want := out.String(), "shell=1 here= number= name=feat-x\n"; got != want {
				t.Errorf("stdout = %q, want %q", got, want)
			}
			if got := errOut.String(); got != "oops\n" {
				t.Errorf("stderr = %q, want oops", got)
			}
		})
	}
}

// A script that leaves a process in the background holding its output
// still returns, and succeeds: its later output has nowhere to go.
func TestRunContextReturnsWhenABackgroundProcessHoldsTheRunsOutput(t *testing.T) {
	ctx, out, _ := runCtx(os.Environ())
	pidFile := filepath.Join(t.TempDir(), "pid")
	// The test stops the sleep it left, which holds the output, by its pid.
	t.Cleanup(func() {
		b, err := os.ReadFile(pidFile)
		if pid, perr := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && perr == nil && pid > 1 {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})
	began := time.Now()
	if err := RunContext(ctx, "teardown", []string{"echo up; sleep 30 & echo $! > " + pidFile}, nil, t.TempDir(), Env{}); err != nil {
		t.Fatalf("RunContext = %v, want nil", err)
	}
	if took := time.Since(began); took > 10*time.Second {
		t.Errorf("RunContext took %s, waiting on the background process", took)
	}
	if !strings.HasPrefix(out.String(), "up\n") {
		t.Errorf("stdout = %q, want up", out.String())
	}
}

func TestRunCommandUsesTheRunsEnvironment(t *testing.T) {
	t.Setenv("X_ONLY_HERE", "wispd")
	ctx, _, _ := runCtx([]string{"PATH=" + os.Getenv("PATH"), "X_FROM_SHELL=1"})
	var out bytes.Buffer
	if err := RunCommand(ctx, `echo "shell=$X_FROM_SHELL here=$X_ONLY_HERE"`, t.TempDir(), Env{}, &out); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != "shell=1 here=\n" {
		t.Errorf("output = %q, want the run's environment only", got)
	}
}
