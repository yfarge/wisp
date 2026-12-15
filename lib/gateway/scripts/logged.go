package scripts

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"wisp/lib/common/errs"
)

// RunLogged runs cmds in order, each under a heading, in env's worktree,
// with the environment of ctx's run (package stdio), writing to out and to
// the log at logPath, and stops at the first failure. It is setup's
// runner: it touches no store, so the setup window's process and wisp
// setup in a terminal both run it. It gives the exit code, 0 when every
// command succeeded; its error is for wisp's own failures.
func RunLogged(ctx context.Context, cmds []string, env Env, logPath string, out io.Writer) (int, error) {
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		return 0, err
	}
	logf, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return 0, err
	}
	defer logf.Close()
	w := io.MultiWriter(out, logf)

	code := 0
	started := time.Now()
	for _, c := range cmds {
		fmt.Fprintf(w, "\n\033[1m▶ %s\033[0m\n", c)
		code = exitCode(RunCommand(ctx, c, env.WorktreePath, env, w), w)
		if code != 0 {
			fmt.Fprintf(w, "\n\033[31m✗ %s failed (exit %d)\033[0m\n", c, code)
			break
		}
	}
	if code == 0 {
		fmt.Fprintf(w, "\n\033[32m✓ setup done in %s\033[0m\n", time.Since(started).Round(time.Second))
	}
	return code, nil
}

func exitCode(err error, w io.Writer) int {
	if err == nil {
		return 0
	}
	if c, ok := ExitCode(err); ok {
		if c > 0 {
			return c
		}
		return 1 // killed by a signal
	}
	fmt.Fprintf(w, "%v\n", err)
	return 127
}

// ErrRunning is HoldLock's answer when setup is already running.
var ErrRunning = errs.New(errs.Conflict, "setup is already running")

// HoldLock takes the setup lock in the file at path until release is
// called or the process exits (the kernel drops the lock with it):
// ErrRunning when another process holds it.
func HoldLock(path string) (release func(), err error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrRunning
		}
		return nil, err
	}
	return func() { f.Close() }, nil
}
