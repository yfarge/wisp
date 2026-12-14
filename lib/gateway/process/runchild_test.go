package process

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// RunChild waits for its child, and a child that fails is its error,
// naming the command.
func TestRunChildWaitsAndGivesTheExitStatus(t *testing.T) {
	if err := RunChild(context.Background(), []string{"sh", "-c", "exit 0"}); err != nil {
		t.Errorf("a child that succeeds: %v", err)
	}
	err := RunChild(context.Background(), []string{"sh", "-c", "exit 3"})
	var exit *exec.ExitError
	if err == nil || !strings.Contains(err.Error(), "sh -c exit 3: exit status 3") {
		t.Errorf("a child that fails: %v, want its exit status", err)
	} else if !errors.As(err, &exit) || exit.ExitCode() != 3 {
		t.Errorf("a child that fails: %v, want an ExitError", err)
	}
}

// Once its context ends, RunChild stops the child (SIGTERM) and returns.
func TestRunChildStopsItsChildWithItsContext(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	began := time.Now()
	if err := RunChild(ctx, []string{"sleep", "30"}); err == nil {
		t.Error("a child stopped by its context: no error")
	}
	if took := time.Since(began); took > childStopWait {
		t.Errorf("RunChild took %s, want it to stop the child at once", took)
	}
}
