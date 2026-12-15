package scripts

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"wisp/lib/common/errs"
)

// RunLogged runs the commands with no store: the setup window's process
// runs it, and writes the log wispd named.
func TestRunLoggedWritesTheLogItIsGiven(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "logs", "setup.log")
	var out bytes.Buffer
	code, err := RunLogged(context.Background(), []string{"echo one", "exit 4", "echo never"}, Env{WorktreePath: dir}, log, &out)
	if err != nil || code != 4 {
		t.Fatalf("RunLogged = %d, %v; want 4", code, err)
	}
	got, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != out.String() || !strings.Contains(out.String(), "one\n") || strings.Contains(out.String(), "never") {
		t.Errorf("out %q, log %q; want the same, and the run stopped at exit 4", out.String(), got)
	}
}

func TestErrRunningIsAConflict(t *testing.T) {
	path := filepath.Join(t.TempDir(), "logs", "setup-x.lock")
	release, err := HoldLock(path)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	_, err = HoldLock(path)
	if !errors.Is(err, ErrRunning) {
		t.Fatalf("a second HoldLock: %v, want ErrRunning", err)
	}
	if got := errs.CodeOf(err); got != errs.Conflict {
		t.Errorf("CodeOf = %q, want conflict", got)
	}
}
