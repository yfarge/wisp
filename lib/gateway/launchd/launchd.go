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
	"time"
)

// ErrNoLaunchctl is returned when launchctl isn't on PATH, as on Linux.
var ErrNoLaunchctl = errors.New("launchctl not found on PATH")

const (
	// notLoadedExit is launchctl print's exit status for a job that isn't loaded.
	notLoadedExit = 113
	// bootstrapIOExit is bootstrap's "Input/output error", which a retry can clear.
	bootstrapIOExit = 5
)

// installWaits is how Install waits for launchd.
type installWaits struct {
	unload         time.Duration // the longest it waits for a booted-out agent to leave launchd
	poll           time.Duration // how often it asks launchd meanwhile
	bootstrapTries int           // bootstrap's attempts while it fails with exit 5
	bootstrapRetry time.Duration // the wait before each new attempt
}

var waits = installWaits{unload: 10 * time.Second, poll: 100 * time.Millisecond, bootstrapTries: 5, bootstrapRetry: 500 * time.Millisecond}

// Command is launchctl's arguments.
type Command []string

func domain(uid int) string { return "gui/" + strconv.Itoa(uid) }

func target(uid int, label string) string { return domain(uid) + "/" + label }

// InstallCommands is what Install runs besides print, for --dry-run: bootout
// first only when the agent is loaded. After a bootout, Install asks print
// until launchd has unloaded the agent, and only then bootstraps.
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
// making LaunchAgents/), then boots out a loaded agent, waits for launchd to
// unload it, and bootstraps the new one. When a launchctl step fails it puts
// the previous plist back, or removes the one it wrote, so the agent it
// couldn't load doesn't load at the next login either.
func Install(uid int, label, plistPath string, plist []byte) (err error) {
	if _, err := exec.LookPath("launchctl"); err != nil {
		return ErrNoLaunchctl
	}
	prev, err := os.ReadFile(plistPath)
	hadPrev := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read the installed plist: %w", err)
	}
	if err := writeFile(plistPath, plist); err != nil {
		return err
	}
	defer func() {
		if err == nil {
			return
		}
		var undo error
		if hadPrev {
			undo = writeFile(plistPath, prev)
		} else if rmErr := os.Remove(plistPath); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			undo = rmErr
		}
		if undo != nil {
			err = errors.Join(err, fmt.Errorf("undo the plist %s: %w", plistPath, undo))
		}
	}()

	st, err := Status(uid, label)
	if err != nil {
		return err
	}
	if st.Loaded {
		if err := runOK("bootout", target(uid, label)); err != nil {
			return err
		}
		if err := waitUnloaded(uid, label); err != nil {
			return err
		}
	}
	return bootstrap(uid, plistPath)
}

// waitUnloaded asks print until launchd no longer has the agent loaded:
// bootout can return while the agent's process is still stopping.
func waitUnloaded(uid int, label string) error {
	deadline := time.Now().Add(waits.unload)
	for {
		st, err := Status(uid, label)
		if err != nil {
			return err
		}
		if !st.Loaded {
			return nil
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("launchd: %s is still loaded %s after bootout", target(uid, label), waits.unload)
		}
		time.Sleep(waits.poll)
	}
}

// bootstrap loads the plist, trying again while launchd answers exit 5
// ("Input/output error"), which it can do just after an agent is unloaded.
func bootstrap(uid int, plistPath string) error {
	args := []string{"bootstrap", domain(uid), plistPath}
	for try := 1; ; try++ {
		out, code, err := run(args...)
		if err != nil {
			return err
		}
		if code == 0 {
			return nil
		}
		if code != bootstrapIOExit || try >= waits.bootstrapTries {
			return fmt.Errorf("launchctl %s: exit %d: %s", strings.Join(args, " "), code, strings.TrimSpace(string(out)))
		}
		time.Sleep(waits.bootstrapRetry)
	}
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
