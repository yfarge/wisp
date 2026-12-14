package process

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// With WISP_GATEWAY_TEST_SELF set, this test binary stands in for wisp: it
// prints its arguments and working folder instead of running tests.
func TestMain(m *testing.M) {
	if prog := os.Getenv("WISP_GATEWAY_TEST_EXEC"); prog != "" {
		err := Exec([]string{prog, "-c", `printf '%s %s' "$$" "$EXECED"`}, append(os.Environ(), "EXECED=yes"))
		os.Stderr.WriteString("Exec returned: " + err.Error() + "\n")
		os.Exit(3)
	}
	if os.Getenv("WISP_GATEWAY_TEST_SELF") != "" {
		wd, _ := os.Getwd()
		os.Stdout.WriteString("args=" + strings.Join(os.Args[1:], " ") + " wd=" + wd + "\n")
		os.Stderr.WriteString("to stderr\n")
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestRunSelfInRunsInDirWithCombinedOutput(t *testing.T) {
	t.Setenv("WISP_GATEWAY_TEST_SELF", "1")
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	out, err := RunSelfIn(dir, "add", "--no-attach", "t")
	if err != nil {
		t.Fatal(err)
	}
	if got := string(out); got != "args=add --no-attach t wd="+dir+"\nto stderr\n" {
		t.Errorf("output = %q", got)
	}
}

func TestRunSelfInReturnsExitFailure(t *testing.T) {
	// Without the variable the test binary runs as go test would and
	// rejects the unknown flag with exit 2.
	out, err := RunSelfIn(t.TempDir(), "-no-such-flag")
	var ee *exec.ExitError
	if !errors.As(err, &ee) || len(out) == 0 {
		t.Errorf("err = %v, out = %q, want an exit error and its output", err, out)
	}
}
