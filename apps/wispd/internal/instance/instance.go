// Package instance keeps wispd to one per user: it holds the lock file for
// the daemon's whole life, and only then takes the socket's path.
package instance

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"syscall"

	"wisp/lib/client"
)

// ErrRunning means another wispd holds the lock, or a wisp db restore.
var ErrRunning = errors.New("another wispd holds the lock")

// Instance is the lock file, held.
type Instance struct{ lock *client.Lock }

// Acquire holds the lock file (client.HoldLock, which wisp db restore
// holds too); ErrRunning when it's held. flock is per open file, so a
// second Acquire in the same process is refused too.
func Acquire(lockPath string) (*Instance, error) {
	l, err := client.HoldLock(lockPath)
	if errors.Is(err, client.ErrLockHeld) {
		return nil, ErrRunning
	}
	if err != nil {
		return nil, err
	}
	return &Instance{lock: l}, nil
}

// Listen removes a socket file left at path (only a socket; anything else is
// an error naming it), listens, and makes the socket 0600. The folder must be
// 0700 and the caller's own.
func (i *Instance) Listen(path string) (*net.UnixListener, error) {
	if n := len(path); n > client.MaxSocketPath {
		return nil, fmt.Errorf("socket path %s is %d bytes; the limit is %d", path, n, client.MaxSocketPath)
	}
	if err := checkFolder(filepath.Dir(path)); err != nil {
		return nil, err
	}
	fi, err := os.Lstat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, fmt.Errorf("check the socket path: %w", err)
	case fi.Mode()&os.ModeSocket == 0:
		return nil, fmt.Errorf("%s is not a socket; wispd won't remove it. Move it away and start wispd again", path)
	default:
		// A daemon that died without cleaning up left it. We hold the lock, so it isn't in use.
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("remove the stale socket %s: %w", path, err)
		}
	}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, fmt.Errorf("listen on %s: %w", path, err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = ln.Close()
		return nil, fmt.Errorf("make the socket owner-only: %w", err)
	}
	return ln, nil
}

// checkFolder refuses a folder that isn't 0700 or isn't the caller's own.
func checkFolder(dir string) error {
	fi, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("check the socket's folder: %w", err)
	}
	if !fi.IsDir() {
		return fmt.Errorf("the socket's folder %s is not a folder", dir)
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != os.Getuid() {
		return fmt.Errorf("the socket's folder %s is owned by another user", dir)
	}
	if perm := fi.Mode().Perm(); perm != 0o700 {
		return fmt.Errorf("the socket's folder %s is mode %04o; it must be 0700", dir, perm)
	}
	return nil
}

// Release closes the lock file, which frees the lock. It never deletes it:
// a third daemon could then lock a new file while a second held the old one.
func (i *Instance) Release() error { return i.lock.Release() }
