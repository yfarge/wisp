package client

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// wispd's lock is held by one process at a time: a second HoldLock, in
// this process or another, is ErrLockHeld until the first is released.
// The file is 0600, and stays when released.
func TestHoldLockRefusesASecondHolder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wispd.lock")
	l, err := HoldLock(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("the lock file: %v (%v), want mode 0600", fi, err)
	}
	if second, err := HoldLock(path); !errors.Is(err, ErrLockHeld) {
		if second != nil {
			_ = second.Release()
		}
		t.Fatalf("a second HoldLock = %v, want ErrLockHeld", err)
	}
	if err := l.Release(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("the lock file after Release: %v, want it kept", err)
	}
	again, err := HoldLock(path)
	if err != nil {
		t.Fatalf("HoldLock once released = %v", err)
	}
	_ = again.Release()
}

// A lock in a folder that isn't there fails, naming the file.
func TestHoldLockInAMissingFolderFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gone", "wispd.lock")
	if l, err := HoldLock(path); err == nil || errors.Is(err, ErrLockHeld) {
		if l != nil {
			_ = l.Release()
		}
		t.Fatalf("HoldLock in a missing folder = %v, want an error that isn't ErrLockHeld", err)
	}
}
