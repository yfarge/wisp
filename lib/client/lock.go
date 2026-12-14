package client

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// ErrLockHeld means another process holds wispd's lock: a wispd, or a
// wisp db restore.
var ErrLockHeld = errors.New("another process holds wispd's lock")

// Lock is wispd's lock file (Paths.Lock), held. wispd holds it for its
// whole life, and wisp db restore while it restores with wispd down, so
// no wispd starts on the database it replaces (7b-5 F14).
type Lock struct{ f *os.File }

// HoldLock opens (creating, 0600) and flocks the lock file at path;
// ErrLockHeld when another holds it. flock is per open file, so a second
// HoldLock in the same process is refused too.
func HoldLock(path string) (*Lock, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open wispd's lock file: %w", err)
	}
	for {
		err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if !errors.Is(err, unix.EINTR) {
			break
		}
	}
	if err != nil {
		_ = f.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, ErrLockHeld
		}
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}
	return &Lock{f: f}, nil
}

// Release closes the lock file, which frees the lock. It never deletes it:
// a third process could then lock a new file while a second held the old
// one.
func (l *Lock) Release() error {
	if err := l.f.Close(); err != nil {
		return fmt.Errorf("release wispd's lock: %w", err)
	}
	return nil
}
