package launchd

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// ErrNoLaunchctl is returned when launchctl isn't on PATH, as on Linux.
var ErrNoLaunchctl = errors.New("launchctl not found on PATH")

// notLoadedExit is launchctl print's exit status for a job that isn't loaded.
const notLoadedExit = 113

// Command is launchctl's arguments.
type Command []string

func domain(uid int) string { return "gui/" + strconv.Itoa(uid) }

func target(uid int, label string) string { return domain(uid) + "/" + label }

// InstallCommands is what Install runs after print, for --dry-run: bootout
// first only when the agent is loaded.
func InstallCommands(uid int, label, plistPath string, loaded bool) []Command {
	var cmds []Command
	if loaded {
		cmds = append(cmds, Command{"bootout", target(uid, label)})
	}
	return append(cmds, Command{"bootstrap", domain(uid), plistPath})
}

// run runs launchctl and returns its combined output and exit status. The
// error is set only when launchctl couldn't run at all.
func run(args ...string) ([]byte, int, error) {
	path, err := exec.LookPath("launchctl")
	if err != nil {
		return nil, 0, ErrNoLaunchctl
	}
	cmd := exec.Command(path, args...)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err = cmd.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return out.Bytes(), ee.ExitCode(), nil
	}
	return out.Bytes(), 0, err
}

// runOK runs launchctl and turns a nonzero exit into an error carrying its output.
func runOK(args ...string) error {
	out, code, err := run(args...)
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("launchctl %s: exit %d: %s", strings.Join(args, " "), code, strings.TrimSpace(string(out)))
	}
	return nil
}

// Status runs launchctl print gui/<uid>/<label>. Exit 113 means not loaded.
func Status(uid int, label string) (State, error) {
	out, code, err := run("print", target(uid, label))
	if err != nil {
		return State{}, err
	}
	switch code {
	case 0:
		return ParsePrint(out), nil
	case notLoadedExit:
		return State{}, nil
	}
	return State{}, fmt.Errorf("launchctl print %s: exit %d: %s", target(uid, label), code, strings.TrimSpace(string(out)))
}

// Install writes plist to plistPath (0644, through a temp file and a rename,
// making LaunchAgents/), then boots out a loaded agent and bootstraps the new one.
func Install(uid int, label, plistPath string, plist []byte) error {
	if _, err := exec.LookPath("launchctl"); err != nil {
		return ErrNoLaunchctl
	}
	if err := writeFile(plistPath, plist); err != nil {
		return err
	}
	st, err := Status(uid, label)
	if err != nil {
		return err
	}
	for _, c := range InstallCommands(uid, label, plistPath, st.Loaded) {
		if err := runOK(c...); err != nil {
			return err
		}
	}
	return nil
}

// Uninstall boots the agent out when loaded and removes the plist. Nothing
// installed is fine.
func Uninstall(uid int, label, plistPath string) error {
	st, err := Status(uid, label)
	if err != nil {
		return err
	}
	if st.Loaded {
		if err := runOK("bootout", target(uid, label)); err != nil {
			return err
		}
	}
	if err := os.Remove(plistPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func writeFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".wisp-plist-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp, 0o644)
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}
