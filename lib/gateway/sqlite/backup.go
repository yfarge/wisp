package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"modernc.org/sqlite"
)

const keepBackups = 7

// backupTemp is the pattern of the file Backup writes its copy to, and
// staleBackupTemp how old one is before a later Backup removes it: one
// that old was left by a backup cut short (wispd stopped during VACUUM
// INTO), not one another backup is still writing.
const (
	backupTemp      = ".wisp-backup-*.db"
	staleBackupTemp = time.Hour
)

// BackupDir is the backups folder beside the database.
func BackupDir(dbPath string) string { return filepath.Join(filepath.Dir(dbPath), "backups") }

func backupName(t time.Time) string { return "wisp-" + t.Format("2006-01-02") + ".db" }

// beforeName is the name of the backup taken before migrations up to id
// ran. These are kept for good: the daily backups' count leaves them out.
func beforeName(id int) string { return fmt.Sprintf("wisp-before-%d.db", id) }

// Backup writes today's copy of the database with VACUUM INTO, unless one
// exists already, and keeps only the newest seven. It first removes the
// temp files of backups cut short over an hour ago (removeStaleTemps). It
// returns the path it wrote, or "" when today's backup was already there.
func (s *Store) Backup(now time.Time) (string, error) {
	dir := BackupDir(s.Path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if err := removeStaleTemps(dir, time.Now()); err != nil {
		return "", err
	}
	target := filepath.Join(dir, backupName(now))
	if _, err := os.Stat(target); err == nil {
		return "", nil
	}
	// VACUUM INTO writes a clean, consistent copy while others keep writing.
	// It writes to a file of its own, linked into place once whole: two
	// commands started together would otherwise both write target.
	tmp, err := os.CreateTemp(dir, backupTemp) // empty, as VACUUM INTO allows
	if err != nil {
		return "", err
	}
	tmp.Close()
	defer os.Remove(tmp.Name())
	if _, err := s.DB.Exec("VACUUM INTO ?", tmp.Name()); err != nil {
		return "", fmt.Errorf("backup to %s: %w", target, err)
	}
	if err := os.Chmod(tmp.Name(), 0o600); err != nil {
		return "", err
	}
	if err := os.Link(tmp.Name(), target); errors.Is(err, os.ErrExist) {
		return "", nil // another wisp wrote today's meanwhile
	} else if err != nil {
		return "", fmt.Errorf("backup to %s: %w", target, err)
	}
	return target, prune(dir)
}

// removeStaleTemps removes each file in dir named as Backup's temp file
// (backupTemp) and last written over staleBackupTemp before now. It
// removes nothing else: no folder, and no other file however old.
func removeStaleTemps(dir string, now time.Time) error {
	paths, err := filepath.Glob(filepath.Join(dir, backupTemp))
	if err != nil {
		return err
	}
	for _, p := range paths {
		fi, err := os.Lstat(p)
		if err != nil || !fi.Mode().IsRegular() || now.Sub(fi.ModTime()) <= staleBackupTemp {
			continue // gone meanwhile, not a plain file, or perhaps still being written
		}
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("removing the stale backup temp file %s: %w", p, err)
		}
	}
	return nil
}

// Backups lists the backups of the database at dbPath, daily ones and
// those taken before migrating, as paths.
func Backups(dbPath string) ([]string, error) {
	dir := BackupDir(dbPath)
	daily, err := backups(dir)
	if err != nil {
		return nil, err
	}
	before, err := beforeBackups(dir)
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, name := range append(daily, before...) {
		paths = append(paths, filepath.Join(dir, name))
	}
	return paths, nil
}

// backups lists the daily backups in dir, oldest first.
func backups(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var names []string
	for _, e := range entries {
		day, ok := strings.CutPrefix(e.Name(), "wisp-")
		day, ok2 := strings.CutSuffix(day, ".db")
		if _, err := time.Parse("2006-01-02", day); !e.IsDir() && ok && ok2 && err == nil {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names) // wisp-YYYY-MM-DD.db sorts by date
	return names, nil
}

// beforeBackups lists the backups in dir taken before migrating, by the
// migration they were taken before, newest first.
func beforeBackups(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	ids := map[string]int{}
	var names []string
	for _, e := range entries {
		var id int
		if _, err := fmt.Sscanf(e.Name(), "wisp-before-%d.db", &id); err == nil && !e.IsDir() && e.Name() == beforeName(id) {
			ids[e.Name()] = id
			names = append(names, e.Name())
		}
	}
	sort.Slice(names, func(i, j int) bool { return ids[names[i]] > ids[names[j]] })
	return names, nil
}

// backupBefore copies the database as it is, before the migrations up to
// id run, unless that copy exists already, and returns its path. Hooks open
// the database at the same moment: each process copies to a name of its
// own and links it in place only if no other got there first, so the
// backup is never half written, nor replaced by a copy taken after another
// process began migrating.
func (s *Store) backupBefore(id int) (string, error) {
	dir := BackupDir(s.Path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	target := filepath.Join(dir, beforeName(id))
	if exists(target) {
		return target, nil
	}
	// A name of its own, unique across processes and goroutines alike.
	// VACUUM INTO writes into an existing file only when it's empty.
	f, err := os.CreateTemp(dir, beforeName(id)+".*.tmp")
	if err != nil {
		return "", err
	}
	tmp := f.Name()
	defer func() { _ = os.Remove(tmp) }() // linked into place or not needed
	if err := f.Close(); err != nil {
		return "", err
	}
	if _, err := s.DB.Exec("VACUUM INTO ?", tmp); err != nil {
		return "", err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		return "", err
	}
	if err := syncFile(tmp); err != nil {
		return "", err
	}
	if err := os.Link(tmp, target); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	return target, nil
}

// syncFile flushes a file to disk.
func syncFile(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close() // the sync error is the one returned
		return err
	}
	return f.Close()
}

func prune(dir string) error {
	names, err := backups(dir)
	if err != nil {
		return err
	}
	for len(names) > keepBackups {
		if err := os.Remove(filepath.Join(dir, names[0])); err != nil {
			return err
		}
		names = names[1:]
	}
	return nil
}

// LatestBackup returns the newest backup of the database at dbPath.
func LatestBackup(dbPath string) (string, error) {
	dir := BackupDir(dbPath)
	names, err := backups(dir)
	if err != nil {
		return "", err
	}
	if len(names) == 0 {
		return "", fmt.Errorf("no backups in %s", dir)
	}
	return filepath.Join(dir, names[len(names)-1]), nil
}

// BackupToRestore is the backup `wisp db restore` puts back when it's given
// none: the newest daily backup. When a newer wisp has migrated the
// database past this build, the daily backups since are at that newer
// schema too, so it's the newest backup taken before migrating that this
// build can open.
func BackupToRestore(dbPath string) (string, error) {
	latest := migrations[len(migrations)-1].id
	if v, err := schemaVersion(dbPath); err == nil && v > latest {
		dir := BackupDir(dbPath)
		names, err := beforeBackups(dir)
		if err != nil {
			return "", err
		}
		for _, name := range names {
			if v, err := schemaVersion(filepath.Join(dir, name)); err == nil && v <= latest {
				return filepath.Join(dir, name), nil
			}
		}
	}
	return LatestBackup(dbPath)
}

// schemaVersion is the newest migration recorded in the database at path,
// read without migrating it.
func schemaVersion(path string) (int, error) {
	if !exists(path) {
		return 0, os.ErrNotExist
	}
	db, err := sql.Open("sqlite", fileURI(path, "mode=ro"))
	if err != nil {
		return 0, err
	}
	defer func() { _ = db.Close() }() // read-only
	table, err := runnerTable(db)
	if err != nil || table == "" {
		return 0, err
	}
	var v int
	err = db.QueryRow("SELECT COALESCE(MAX(id), 0) FROM " + table).Scan(&v)
	return v, err
}

// Restore replaces the database at dbPath with backup. The database it
// replaces is kept beside it under a ".replaced-<time>" suffix, whose path
// is returned ("" when there was none).
//
// Hooks open and write the database at any moment, so a database that
// opens is restored through SQLite (its online backup API): the backup's
// pages are written under SQLite's locks, and every process that has it
// open sees the backup from its next read. One that won't open (damaged,
// or written by another wisp build) is replaced as a file.
func Restore(dbPath, backup string) (replaced string, err error) {
	stamp := time.Now().Format("20060102-150405")
	existed := exists(dbPath)
	st, err := Open(dbPath)
	if err != nil {
		return replaceFile(dbPath, backup, stamp)
	}
	defer func() {
		if cerr := st.Close(); cerr != nil && err == nil {
			err = fmt.Errorf("closing the restored database: %w", cerr)
		}
	}()
	if existed {
		replaced = dbPath + ".replaced-" + stamp
		if _, err := st.DB.Exec("VACUUM INTO ?", replaced); err != nil {
			return "", fmt.Errorf("keeping the database it replaces: %w", err)
		}
	}
	if err := st.restoreFrom(backup); err != nil {
		return "", err
	}
	return replaced, nil
}

// restoreFrom overwrites the database with backup's pages.
func (s *Store) restoreFrom(backup string) (err error) {
	conn, err := s.DB.Conn(context.Background())
	if err != nil {
		return err
	}
	defer func() {
		if cerr := conn.Close(); cerr != nil && err == nil {
			err = cerr
		}
	}()
	return conn.Raw(func(driverConn any) error {
		restorer, ok := driverConn.(interface {
			NewRestore(string) (*sqlite.Backup, error)
		})
		if !ok {
			return fmt.Errorf("the SQLite driver can't restore a backup")
		}
		b, err := restorer.NewRestore(fileURI(backup, "mode=ro"))
		if err != nil {
			return err
		}
		if _, err := b.Step(-1); err != nil {
			_ = b.Finish() // the Step error is the one worth returning
			return err
		}
		return b.Finish()
	})
}

// replaceFile puts backup in place of a database file nothing can use.
// Opening creates the database when it's missing, so the backup is copied
// in full beside it first and then renamed over it in one step: dbPath
// never goes missing or holds half a copy. The old file's -wal and -shm
// are moved aside, so the backup isn't read with them.
func replaceFile(dbPath, backup, stamp string) (string, error) {
	incoming := dbPath + ".restoring-" + stamp
	if err := copySynced(backup, incoming); err != nil {
		_ = os.Remove(incoming) // best-effort: the copy error is the one returned
		return "", err
	}

	replaced := dbPath + ".replaced-" + stamp
	// A second name for the old database keeps it once the rename below
	// takes dbPath, while dbPath itself never goes missing.
	if err := os.Link(dbPath, replaced); errors.Is(err, os.ErrNotExist) {
		replaced = ""
	} else if err != nil {
		_ = os.Remove(incoming) // best-effort cleanup on an error path
		return "", err
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if err := os.Rename(dbPath+suffix, dbPath+".replaced-"+stamp+suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			_ = os.Remove(incoming) // best-effort cleanup on an error path
			return "", err
		}
	}
	if err := os.Rename(incoming, dbPath); err != nil {
		_ = os.Remove(incoming) // best-effort cleanup on an error path
		return "", err
	}
	return replaced, nil
}

// copySynced copies from to a new file to, and flushes it to disk.
func copySynced(from, to string) error {
	src, err := os.Open(from)
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }() // read-only: nothing to lose on close
	dst, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close() // the copy error is the one returned
		return err
	}
	if err := dst.Sync(); err != nil {
		_ = dst.Close() // the sync error is the one returned
		return err
	}
	return dst.Close()
}
