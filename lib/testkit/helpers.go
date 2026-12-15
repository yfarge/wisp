package testkit

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"testing"
	"time"

	"wisp/lib/common/errs"
	"wisp/lib/wire"
)

// Exists reports whether there is a file or folder at path.
func Exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// Refused reports whether err is wispd's answer refusing the request, not
// a miss: no wispd, no answer in time, or wispd's own failure.
func Refused(err error) bool {
	var we *wire.Error
	return errors.As(err, &we) && we.Code != string(errs.Internal)
}

// RunSelf is the test binary again, with args, for a test that must run in
// a process of its own. It is stopped at the test's deadline, or after a
// minute.
func RunSelf(t *testing.T, args ...string) *exec.Cmd {
	t.Helper()
	ctx := context.Background()
	if deadline, ok := t.Deadline(); ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, deadline)
		t.Cleanup(cancel)
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	t.Cleanup(cancel)
	return exec.CommandContext(ctx, os.Args[0], args...)
}

// Command is exec.Command, for the tests of a package that runs no
// commands itself.
func Command(t *testing.T, name string, args ...string) *exec.Cmd {
	t.Helper()
	return exec.Command(name, args...)
}

// SkipWithoutTmux skips the test when there is no tmux on PATH.
func SkipWithoutTmux(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("no tmux")
	}
}

// WispWith runs wisp with extra environment variables.
func (s *Sandbox) WispWith(env []string, dir string, args ...string) (string, error) {
	saved := s.Env
	s.Env = append(append([]string{}, saved...), env...)
	defer func() { s.Env = saved }()
	return s.Wisp(dir, args...)
}
