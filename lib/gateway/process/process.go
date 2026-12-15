// gateway/process/process.go
package process

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"wisp/lib/common/proc"
)

// TableWithArgs is every process's pid, parent pid, state and arguments.
func TableWithArgs() ([]byte, error) { return TableWithArgsContext(context.Background()) }

// TableWithArgsContext is TableWithArgs, killing ps once ctx ends.
func TableWithArgsContext(ctx context.Context) ([]byte, error) {
	return psContext(ctx, "-A", "-o", "pid=,ppid=,stat=,args=").Output()
}

// StartTimes is the pid and start time of each pid, in UTC and the C locale,
// so the text doesn't change with the time zone or language. pids are
// decimal strings.
func StartTimes(pids []string) ([]byte, error) { return StartTimesContext(context.Background(), pids) }

// StartTimesContext is StartTimes, killing ps once ctx ends.
func StartTimesContext(ctx context.Context, pids []string) ([]byte, error) {
	cmd := psContext(ctx, "-o", "pid=,lstart=", "-p", strings.Join(pids, ","))
	cmd.Env = append(os.Environ(), "TZ=UTC", "LC_ALL=C")
	return cmd.Output()
}

// Procs lists every process with its parent, state and arguments, from
// ps, killing ps once ctx ends.
func Procs(ctx context.Context) ([]proc.Proc, error) {
	out, err := TableWithArgsContext(ctx)
	if err != nil {
		return nil, err
	}
	return proc.Parse(out)
}

// StartTimesOf reads when each process started, in UTC and the C locale,
// so a reused pid isn't mistaken for the agent that had it, and a change
// of time zone or language doesn't make every agent look like another
// process. A process ps doesn't list has none; once ctx ends, killing ps,
// no process has one.
func StartTimesOf(ctx context.Context, pids []int) map[int]string {
	if len(pids) == 0 {
		return map[int]string{}
	}
	ids := make([]string, len(pids))
	for i, p := range pids {
		ids[i] = strconv.Itoa(p)
	}
	out, _ := StartTimesContext(ctx, ids)
	return proc.ParseStartTimes(out)
}

// psKillWait is how long a ps that psContext killed may keep its output
// open before Wait gives up on it.
const psKillWait = time.Second

// psContext is ps with args, killed (SIGKILL) once ctx ends, so a hung ps
// neither holds its caller nor outlives wispd.
func psContext(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "ps", args...)
	cmd.WaitDelay = psKillWait
	return cmd
}

// psUTC is ps with args, in UTC and the C locale.
func psUTC(args ...string) *exec.Cmd {
	cmd := exec.Command("ps", args...)
	cmd.Env = append(os.Environ(), "TZ=UTC", "LC_ALL=C")
	return cmd
}

// Started is a process's start time as ps prints it, in UTC and the C
// locale; "" when none runs. A pid below 1 runs nothing wisp could own. ps
// exits non-zero, saying nothing, when no process has the pid; any other
// failure is an error that keeps what ps said.
func Started(pid int) (string, error) {
	if pid < 1 {
		return "", nil
	}
	out, err := psUTC("-o", "lstart=", "-p", strconv.Itoa(pid)).Output()
	if s := strings.TrimSpace(string(out)); s != "" {
		return s, nil
	}
	var exit *exec.ExitError
	switch {
	case err == nil:
		return "", nil
	case errors.As(err, &exit) && len(bytes.TrimSpace(exit.Stderr)) == 0:
		return "", nil
	case errors.As(err, &exit):
		return "", fmt.Errorf("ps: %w: %s", err, bytes.TrimSpace(exit.Stderr))
	}
	return "", fmt.Errorf("ps: %w", err)
}

// Alive reports whether pid runs and started at started, so a pid the
// system has given to another process doesn't count. lstart has one-second
// resolution, so a pid reused within the owner's start second still
// matches. When ps fails, Alive returns its error: it can't tell, and the
// caller mustn't take the process for stopped.
func Alive(pid int, started string) (bool, error) {
	if started == "" {
		return false, nil
	}
	now, err := Started(pid)
	if err != nil {
		return false, err
	}
	return now == started, nil
}

// Listening is the pids listening on TCP ports base to base+9, one per
// line. It fails when nothing listens. A test build refuses a block a
// real task could hold (guardListening).
func Listening(base int) ([]byte, error) {
	guardListening(base)
	return exec.Command("lsof", "-nP", "-t", fmt.Sprintf("-iTCP:%d-%d", base, base+9), "-sTCP:LISTEN").Output()
}

// Cwds is each pid's working folder, in lsof's -F format. It fails if any
// pid has exited, and still lists the rest. pids are decimal strings.
func Cwds(pids []string) ([]byte, error) {
	return exec.Command("lsof", "-a", "-d", "cwd", "-p", strings.Join(pids, ","), "-Fpn").Output()
}

// ParseCwds reads Cwds's output, lsof's -F fields: a p line names a pid,
// and the n line after it is that pid's working folder.
func ParseCwds(out []byte) map[int]string {
	cwds := map[int]string{}
	pid := 0
	for _, line := range strings.Split(string(out), "\n") {
		switch {
		case strings.HasPrefix(line, "p"):
			pid, _ = strconv.Atoi(line[1:])
		case strings.HasPrefix(line, "n") && pid > 0:
			cwds[pid] = line[1:]
		}
	}
	return cwds
}

// DiskKB is the disk use of path in kilobytes, as du prints it.
func DiskKB(path string) ([]byte, error) {
	return exec.Command("du", "-sk", path).Output()
}

// Stty runs stty on wisp's own terminal and returns its trimmed output.
func Stty(args ...string) (string, error) {
	cmd := exec.Command("stty", args...)
	cmd.Stdin = os.Stdin
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

// LookPath is the path of a program on PATH.
func LookPath(file string) (string, error) {
	return exec.LookPath(file)
}

// Self is this wisp binary, so windows and spawned commands run the same
// build.
func Self() string {
	p, err := os.Executable()
	if err != nil {
		return "wisp"
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

// RunSelf runs wisp itself with args and returns its combined output.
func RunSelf(args ...string) ([]byte, error) {
	return exec.Command(Self(), args...).CombinedOutput()
}

// RunSelfIn runs wisp itself with args in dir and returns its combined
// output.
func RunSelfIn(dir string, args ...string) ([]byte, error) {
	cmd := exec.Command(Self(), args...)
	cmd.Dir = dir
	return cmd.CombinedOutput()
}

// ReplaceSelf runs this wisp binary again in this process's place, with the
// same arguments and environment. It returns only if that fails.
func ReplaceSelf() error {
	return syscall.Exec(Self(), os.Args, os.Environ())
}

// Exec runs argv in this process's place, with env as its environment:
// argv[0] is looked up on PATH. It returns only if that fails.
func Exec(argv, env []string) error {
	if len(argv) == 0 {
		return errors.New("exec: no command")
	}
	path, err := exec.LookPath(argv[0])
	if err != nil {
		return err
	}
	if err := syscall.Exec(path, argv, env); err != nil {
		return fmt.Errorf("exec %s: %w", argv[0], err)
	}
	return nil
}

// childStopWait is how long RunChild waits for a child it asked to stop
// before it kills it.
const childStopWait = 2 * time.Second

// RunChild runs argv as this process's child, with its environment, and
// waits for it to exit; argv[0] is found on PATH. Once ctx ends it sends
// the child SIGTERM, then SIGKILL childStopWait after. Its output is
// dropped: a child that logs writes its own log. A child that fails is
// its exit status.
func RunChild(ctx context.Context, argv []string) error {
	if len(argv) == 0 {
		return errors.New("run: no command")
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = childStopWait
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w", strings.Join(argv, " "), err)
	}
	return nil
}
