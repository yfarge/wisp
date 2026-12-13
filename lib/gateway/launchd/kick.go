package launchd

import (
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// ErrNotInstalled is a kick's error when launchd has no such job: launchctl
// exits 113.
var ErrNotInstalled = errors.New("wispd's launch agent isn't loaded")

// Kickstart runs launchctl kickstart gui/<uid>/<label> and waits for it. It
// starts a loaded agent that isn't running, at once, and leaves a running
// one alone. Exit 113 is ErrNotInstalled; no launchctl is ErrNoLaunchctl.
func Kickstart(uid int, label string) error {
	return kick("kickstart", target(uid, label))
}

// Restart runs launchctl kickstart -k gui/<uid>/<label> and waits for it:
// launchd stops the running agent and starts it again. Its errors are
// Kickstart's.
func Restart(uid int, label string) error {
	return kick("kickstart", "-k", target(uid, label))
}

// KickDetached starts the command Kickstart runs and doesn't wait for it,
// so it can't know how it ends. Its only error is that launchctl couldn't
// start: ErrNoLaunchctl when it isn't on PATH.
func KickDetached(uid int, label string) error {
	path, err := exec.LookPath("launchctl")
	if err != nil {
		return ErrNoLaunchctl
	}
	cmd := exec.Command(path, "kickstart", target(uid, label))
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start launchctl kickstart: %w", err)
	}
	go func() { _ = cmd.Wait() }() // reaps it when this process lives on
	return nil
}

func kick(args ...string) error {
	out, code, err := run(args...)
	switch {
	case err != nil:
		return err
	case code == notLoadedExit:
		return ErrNotInstalled
	case code != 0:
		return fmt.Errorf("launchctl %s: exit %d: %s", strings.Join(args, " "), code, strings.TrimSpace(string(out)))
	}
	return nil
}
