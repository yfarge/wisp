package process

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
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

func TestSelfDetachedCmdWiring(t *testing.T) {
	log, err := os.Create(filepath.Join(t.TempDir(), "log"))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	cmd := selfDetachedCmd([]string{"_notify", "x"}, []string{"A=1"}, log)
	if cmd.Path != Self() || len(cmd.Args) != 3 || cmd.Args[1] != "_notify" || cmd.Args[2] != "x" {
		t.Errorf("Path = %s, Args = %v, want wisp itself with the args", cmd.Path, cmd.Args)
	}
	if len(cmd.Env) != 1 || cmd.Env[0] != "A=1" {
		t.Errorf("Env = %v, want the environment given", cmd.Env)
	}
	if cmd.SysProcAttr == nil || !cmd.SysProcAttr.Setsid {
		t.Errorf("SysProcAttr = %+v, want Setsid", cmd.SysProcAttr)
	}
	if cmd.Stdout != log || cmd.Stderr != log {
		t.Error("stdout and stderr must both be the log file")
	}
}

func TestSpawnSelfDetachedWritesToLog(t *testing.T) {
	t.Setenv("WISP_GATEWAY_TEST_SELF", "1")
	log, err := os.Create(filepath.Join(t.TempDir(), "spawn.log"))
	if err != nil {
		t.Fatal(err)
	}
	if err := SpawnSelfDetached([]string{"_watch", "a"}, nil, log); err != nil {
		t.Fatal(err)
	}
	log.Close() // the caller may close it once SpawnSelfDetached returns
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		b, _ := os.ReadFile(log.Name())
		if strings.Contains(string(b), "to stderr\n") && strings.Contains(string(b), "args=_watch a wd=") {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	b, _ := os.ReadFile(log.Name())
	t.Errorf("log = %q, want the child's stdout and stderr", b)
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

// RunSelfAttached waits for wisp, which writes to this process's own
// stdout and stderr and gets only the environment given.
func TestRunSelfAttachedSharesThisProcesssOutput(t *testing.T) {
	out, err := os.Create(filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	stdout, stderr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = out, out
	err = RunSelfAttached([]string{"_run", "x"}, []string{"WISP_GATEWAY_TEST_SELF=1"})
	os.Stdout, os.Stderr = stdout, stderr
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(out.Name())
	if !strings.Contains(string(b), "args=_run x wd=") || !strings.Contains(string(b), "to stderr\n") {
		t.Errorf("wisp wrote %q, want its arguments and its stderr line", b)
	}
}

// Exec runs a program found on PATH in this process's place, with the
// environment given: the same pid, the new variable.
func TestExecReplacesThisProcess(t *testing.T) {
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), "WISP_GATEWAY_TEST_EXEC=sh")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if want := strconv.Itoa(cmd.Process.Pid) + " yes"; string(out) != want {
		t.Errorf("the program printed %q, want %q: its pid, and the variable Exec set", out, want)
	}
}

// A program that isn't there is Exec's error, and this process goes on.
func TestExecOfAMissingProgramIsAnError(t *testing.T) {
	if err := Exec([]string{"wisp-test-no-such-program"}, nil); err == nil || !strings.Contains(err.Error(), "wisp-test-no-such-program") {
		t.Errorf("Exec = %v, want an error naming the program", err)
	}
}
