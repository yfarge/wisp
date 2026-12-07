package store

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// MoveState moves the state folder from oldDir (ws's, before it was
// renamed wisp) to newDir, once. The database is copied with VACUUM INTO
// rather than moved: other processes may have it open, and moving its
// -wal and -shm files under them would corrupt it. Logs and backups move
// once the copy is in place, the backups renamed wisp-<date>.db. A newDir
// that exists is left alone, and so is oldDir then.
//
// It fails without losing anything: the copy is made in newDir.moving,
// which holds nothing else, and oldDir goes only once all of it moved.
func MoveState(oldDir, newDir string) error {
	if exists(newDir) || !exists(oldDir) {
		return nil
	}
	// One process moves it; the others wait, then find it moved.
	lock, err := os.OpenFile(filepath.Join(filepath.Dir(newDir), ".wisp-move.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		lock.Close()
		os.Remove(lock.Name())
	}()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	if exists(newDir) || !exists(oldDir) {
		return nil
	}

	tmp := newDir + ".moving" // only ever the database copy: safe to delete
	os.RemoveAll(tmp)
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		return err
	}
	if db := filepath.Join(oldDir, "ws.db"); exists(db) {
		if err := vacuumInto(db, filepath.Join(tmp, "wisp.db")); err != nil {
			os.RemoveAll(tmp)
			return err
		}
	}
	if err := os.Rename(tmp, newDir); err != nil {
		os.RemoveAll(tmp)
		return err
	}

	if logs := filepath.Join(oldDir, "logs"); exists(logs) {
		if err := os.Rename(logs, filepath.Join(newDir, "logs")); err != nil {
			return err
		}
	}
	if entries, err := os.ReadDir(filepath.Join(oldDir, "backups")); err == nil {
		if err := os.MkdirAll(filepath.Join(newDir, "backups"), 0o700); err != nil {
			return err
		}
		for _, e := range entries {
			name := e.Name()
			if rest, ok := strings.CutPrefix(name, "ws-"); ok {
				name = "wisp-" + rest
			}
			if err := os.Rename(filepath.Join(oldDir, "backups", e.Name()), filepath.Join(newDir, "backups", name)); err != nil {
				return err
			}
		}
	}
	return os.RemoveAll(oldDir)
}

func vacuumInto(from, to string) error {
	db, err := sql.Open("sqlite", "file:"+from+"?_pragma=busy_timeout(5000)")
	if err != nil {
		return err
	}
	defer db.Close()
	_, err = db.Exec("VACUUM INTO ?", to)
	return err
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
