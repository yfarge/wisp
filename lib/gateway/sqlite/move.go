package sqlite

import (
	"database/sql"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// MoveState moves the state folder from oldDir (ws's, from before wisp was
// renamed) to newDir, once.
//
// Everything is gathered in newDir.moving, which becomes newDir in one
// rename at the end: newDir exists only once the move is complete, so no
// one opens a new, empty database in a half-moved folder. A move that
// fails part way keeps what it gathered, and the next call carries on.
//
//   - The database is copied with VACUUM INTO rather than moved: other
//     processes may have it open, and moving its -wal and -shm files under
//     them would corrupt it. Its setup runs' log paths are pointed at the
//     moved logs.
//   - A damaged database, which VACUUM INTO can't read, is copied byte for
//     byte instead, and damaged is true. Opening it then gives the
//     damaged-database steps, and `wisp db restore` finds the moved backups.
//   - Logs move as they are, backups renamed wisp-<date>.db, and any other
//     file (such as a ws.db.replaced-* copy from a restore) keeps its name.
//
// oldDir, by then holding only ws's database, is deleted last; an error
// with newDir in place means only that. A newDir that already exists is
// left alone, and so is oldDir then.
func MoveState(oldDir, newDir string) (damaged bool, err error) {
	if exists(newDir) || !exists(oldDir) {
		return false, nil
	}
	// One process moves it; the others wait, then find it moved.
	lock, err := os.OpenFile(filepath.Join(filepath.Dir(newDir), ".wisp-move.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return false, err
	}
	defer func() {
		lock.Close()
		os.Remove(lock.Name())
	}()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return false, err
	}
	if exists(newDir) || !exists(oldDir) {
		return false, nil
	}

	tmp := newDir + ".moving"
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		return false, err
	}
	damaged, err = copyDatabase(oldDir, tmp, newDir)
	if err != nil {
		return false, err
	}
	if err := moveEntries(filepath.Join(oldDir, "logs"), filepath.Join(tmp, "logs"), sameName); err != nil {
		return false, err
	}
	if err := moveEntries(filepath.Join(oldDir, "backups"), filepath.Join(tmp, "backups"), wispBackupName); err != nil {
		return false, err
	}
	if err := moveEntries(oldDir, tmp, notMovedYet); err != nil {
		return false, err
	}
	if err := os.Rename(tmp, newDir); err != nil {
		return false, err
	}
	return damaged, os.RemoveAll(oldDir)
}

// copyDatabase copies oldDir's ws.db to tmp/wisp.db, over any copy an
// earlier, failed move made. Paths in it are written as newDir's.
func copyDatabase(oldDir, tmp, newDir string) (damaged bool, err error) {
	from, to := filepath.Join(oldDir, "ws.db"), filepath.Join(tmp, "wisp.db")
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := os.Remove(to + suffix); err != nil && !os.IsNotExist(err) {
			return false, err
		}
	}
	if !exists(from) {
		return false, nil
	}
	err = vacuumInto(from, to)
	if isDamaged(err) {
		os.Remove(to) // whatever VACUUM INTO started
		// The -shm file is only an index of the -wal, rebuilt on open.
		for _, suffix := range []string{"", "-wal"} {
			if exists(from + suffix) {
				if err := copyFile(from+suffix, to+suffix); err != nil {
					return false, err
				}
			}
		}
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return false, moveLogPaths(to, filepath.Join(oldDir, "logs"), filepath.Join(newDir, "logs"))
}

// moveLogPaths points the setup runs' logs in oldLogs at newLogs.
func moveLogPaths(dbPath, oldLogs, newLogs string) error {
	db, err := sql.Open("sqlite", fileURI(dbPath, ""))
	if err != nil {
		return err
	}
	defer db.Close()
	// The copied database may not be migrated yet: its table is still
	// setup_runs until migration 9 renames it.
	var table string
	err = db.QueryRow("SELECT name FROM sqlite_master WHERE type = 'table' AND name IN ('setup_run', 'setup_runs')").Scan(&table)
	if err == sql.ErrNoRows {
		return nil // an empty database: no runs
	}
	if err != nil {
		return err
	}
	// By rowid: a run's id is an integer before migration 23 and a qid
	// after it.
	rows, err := db.Query("SELECT rowid, log_path FROM " + table)
	if err != nil {
		return err
	}
	moved := map[int64]string{}
	for rows.Next() {
		var id int64
		var path string
		if err := rows.Scan(&id, &path); err != nil {
			rows.Close()
			return err
		}
		if rest, ok := strings.CutPrefix(path, oldLogs+string(filepath.Separator)); ok {
			moved[id] = filepath.Join(newLogs, rest)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for id, path := range moved {
		if _, err := db.Exec("UPDATE "+table+" SET log_path = ? WHERE rowid = ?", path, id); err != nil {
			return err
		}
	}
	return nil
}

// moveEntries moves each entry of from into to, under the name rename
// gives it; "" leaves it where it is. A from that doesn't exist has
// nothing to move.
func moveEntries(from, to string, rename func(string) string) error {
	entries, err := os.ReadDir(from)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := os.MkdirAll(to, 0o700); err != nil {
		return err
	}
	for _, e := range entries {
		name := rename(e.Name())
		if name == "" {
			continue
		}
		if err := os.Rename(filepath.Join(from, e.Name()), filepath.Join(to, name)); err != nil {
			return err
		}
	}
	return nil
}

func sameName(name string) string { return name }

// wispBackupName names a ws backup, ws-<date>.db, as wisp's.
func wispBackupName(name string) string {
	if rest, ok := strings.CutPrefix(name, "ws-"); ok {
		return "wisp-" + rest
	}
	return name
}

// notMovedYet picks, in ws's folder, what isn't the database (copied) or
// the logs and backups folders (moved entry by entry, then emptied).
func notMovedYet(name string) string {
	switch name {
	case "ws.db", "ws.db-wal", "ws.db-shm", "logs", "backups":
		return ""
	}
	return name
}

func vacuumInto(from, to string) error {
	db, err := sql.Open("sqlite", fileURI(from, "_pragma=busy_timeout(5000)"))
	if err != nil {
		return err
	}
	defer db.Close()
	_, err = db.Exec("VACUUM INTO ?", to)
	return err
}

func copyFile(from, to string) error {
	src, err := os.Open(from)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(dst, src); err != nil {
		dst.Close()
		return err
	}
	return dst.Close()
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
