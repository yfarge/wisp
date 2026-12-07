package store

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const keepBackups = 7

// BackupDir is the backups folder beside the database.
func BackupDir(dbPath string) string { return filepath.Join(filepath.Dir(dbPath), "backups") }

func backupName(t time.Time) string { return "wisp-" + t.Format("2006-01-02") + ".db" }

// Backup writes today's copy of the database with VACUUM INTO, unless one
// exists already, and keeps only the newest seven. It returns the path it
// wrote, or "" when today's backup was already there.
func (s *Store) Backup(now time.Time) (string, error) {
	dir := BackupDir(s.Path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	target := filepath.Join(dir, backupName(now))
	if _, err := os.Stat(target); err == nil {
		return "", nil
	}
	// VACUUM INTO writes a clean, consistent copy while others keep writing.
	if _, err := s.DB.Exec("VACUUM INTO ?", target); err != nil {
		return "", fmt.Errorf("backup to %s: %w", target, err)
	}
	if err := os.Chmod(target, 0o600); err != nil {
		return "", err
	}
	return target, prune(dir)
}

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
		if !e.IsDir() && strings.HasPrefix(e.Name(), "wisp-") && strings.HasSuffix(e.Name(), ".db") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names) // wisp-YYYY-MM-DD.db sorts by date
	return names, nil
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

// Restore replaces the database at dbPath with backup. The database it
// replaces, with its -wal and -shm files, is kept beside it under a
// ".replaced-<time>" suffix, whose path is returned. Nothing may have the
// database open while it runs.
func Restore(dbPath, backup string) (string, error) {
	src, err := os.Open(backup)
	if err != nil {
		return "", err
	}
	defer src.Close()

	replaced := ""
	stamp := time.Now().Format("20060102-150405")
	for _, suffix := range []string{"", "-wal", "-shm"} {
		from := dbPath + suffix
		if _, err := os.Stat(from); err != nil {
			continue
		}
		to := dbPath + ".replaced-" + stamp + suffix
		if err := os.Rename(from, to); err != nil {
			return "", err
		}
		if suffix == "" {
			replaced = to
		}
	}

	dst, err := os.OpenFile(dbPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(dst, src); err != nil {
		dst.Close()
		return "", err
	}
	return replaced, dst.Close()
}
