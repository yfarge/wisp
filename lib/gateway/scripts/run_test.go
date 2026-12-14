package scripts

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRunHookSendsStdinAndSetsProjectDir(t *testing.T) {
	dir := t.TempDir()
	code, stdout, stderr := RunHook(Hook{Command: `cat; pwd; echo "[$CLAUDE_PROJECT_DIR]" >&2`, Dir: dir, Stdin: []byte("the call\n"), Timeout: 10 * time.Second})
	if code != 0 {
		t.Fatalf("code = %d, stderr = %q", code, stderr)
	}
	want, _ := filepath.EvalSymlinks(dir)
	if got := string(stdout); !strings.HasPrefix(got, "the call\n") || !strings.Contains(got, want) {
		t.Errorf("stdout = %q, want stdin echoed, then the folder %s", got, want)
	}
	if got := string(stderr); got != "["+dir+"]\n" {
		t.Errorf("stderr = %q, want CLAUDE_PROJECT_DIR set to the folder", got)
	}
}

func TestRunHookReturnsExitCodeAndStderr(t *testing.T) {
	code, stdout, stderr := RunHook(Hook{Command: "echo out; echo blocked >&2; exit 2", Dir: t.TempDir(), Timeout: 10 * time.Second})
	if code != 2 || string(stdout) != "out\n" || string(stderr) != "blocked\n" {
		t.Errorf("got %d, %q, %q, want 2, out, blocked", code, stdout, stderr)
	}
}

func TestRunHookArgvFormHasNoShell(t *testing.T) {
	// With args the command is the program itself: "$0" isn't expanded and
	// a shell metacharacter is just an argument.
	_, stdout, _ := RunHook(Hook{Command: "echo", Args: []string{"$0", "a;b"}, Dir: t.TempDir(), Timeout: 10 * time.Second})
	if string(stdout) != "$0 a;b\n" {
		t.Errorf("stdout = %q, want the arguments untouched", stdout)
	}
	// An empty, non-nil args is still the argv form.
	if code, _, stderr := RunHook(Hook{Command: "true", Args: []string{}, Dir: t.TempDir(), Timeout: 10 * time.Second}); code != 0 {
		t.Errorf("code = %d, stderr = %q", code, stderr)
	}
}

func TestRunHookShellFormUsesSh(t *testing.T) {
	_, stdout, _ := RunHook(Hook{Command: "echo $0 a", Dir: t.TempDir(), Timeout: 10 * time.Second})
	if string(stdout) != "sh a\n" {
		t.Errorf("stdout = %q, want it run through sh -c", stdout)
	}
}

func TestRunHookCannotStart(t *testing.T) {
	code, _, stderr := RunHook(Hook{Command: "/no/such/program", Args: []string{}, Dir: t.TempDir(), Timeout: 10 * time.Second})
	if code != 1 || !strings.Contains(string(stderr), "no such file") {
		t.Errorf("got %d, %q, want 1 and the start error", code, stderr)
	}
}

// The hook sleeps past its timeout; RunHook's own kill of the hook's
// process group ends it.
func TestRunHookTimesOut(t *testing.T) {
	start := time.Now()
	code, _, stderr := RunHook(Hook{Command: "sleep 30", Dir: t.TempDir(), Timeout: 200 * time.Millisecond})
	if code != 1 || !strings.Contains(string(stderr), "timed out after 200ms") {
		t.Errorf("got %d, %q, want 1 and timed out after 200ms", code, stderr)
	}
	if time.Since(start) > 10*time.Second {
		t.Error("the timeout didn't stop the hook")
	}
}

func TestRunCommandWritesOutputAndReturnsExitError(t *testing.T) {
	dir := t.TempDir()
	var out bytes.Buffer
	t.Setenv("WISP_NUMBER", "3") // dropped, like for every hook command
	err := RunCommand(context.Background(), `echo "out $WISP_NAME [$WISP_NUMBER] $X"; pwd; echo err >&2; cat; exit 4`, dir, Env{Name: "w", Exec: "env X=1"}, &out)
	if c, ok := ExitCode(err); !ok || c != 4 {
		t.Fatalf("ExitCode = %d, %v (err %v), want 4", c, ok, err)
	}
	want, _ := filepath.EvalSymlinks(dir)
	got := out.String()
	if !strings.Contains(got, "out w [] 1\n") || !strings.Contains(got, want) || !strings.Contains(got, "err\n") {
		t.Errorf("output = %q, want stdout and stderr in one stream, run in the folder, behind the exec prefix", got)
	}
}
