package store

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func day(n int) time.Time { return time.Date(2026, 12, n, 9, 0, 0, 0, time.Local) }

func TestBackupWritesOneCopyPerDay(t *testing.T) {
	st, err := Open(testPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	first, err := st.Backup(day(7))
	if err != nil {
		t.Fatalf("Backup: %v", err)
	}
	if want := filepath.Join(BackupDir(st.Path), "wisp-2026-12-07.db"); first != want {
		t.Errorf("Backup wrote %q, want %q", first, want)
	}
	again, err := st.Backup(day(7))
	if err != nil {
		t.Fatal(err)
	}
	if again != "" {
		t.Errorf("second Backup the same day wrote %q, want nothing", again)
	}

	copy, err := Open(first)
	if err != nil {
		t.Fatalf("the backup doesn't open as a ws database: %v", err)
	}
	copy.Close()
}

func TestBackupKeepsTheNewestSeven(t *testing.T) {
	st, err := Open(testPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for d := 1; d <= 9; d++ {
		if _, err := st.Backup(day(d)); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(BackupDir(st.Path))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if len(names) != 7 || names[0] != "wisp-2026-12-03.db" || names[6] != "wisp-2026-12-09.db" {
		t.Errorf("backups = %v, want 2026-12-03 to 2026-12-09", names)
	}
}

func TestRestorePutsBackBackedUpRows(t *testing.T) {
	p := testPath(t)
	st, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec("INSERT INTO sessions (id, tmux_name, folder) VALUES ('s1', 'backend/x', '/tmp/x')"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Backup(day(7)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec("DELETE FROM sessions"); err != nil {
		t.Fatal(err)
	}
	st.Close()

	backup, err := LatestBackup(p)
	if err != nil {
		t.Fatalf("LatestBackup: %v", err)
	}
	replaced, err := Restore(p, backup)
	if err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if _, err := os.Stat(replaced); err != nil {
		t.Errorf("the replaced database wasn't kept at %q: %v", replaced, err)
	}

	st, err = Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var n int
	if err := st.DB.QueryRow("SELECT COUNT(*) FROM sessions").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("sessions after restore = %d, want 1", n)
	}
}

func TestLatestBackupPicksTheNewest(t *testing.T) {
	st, err := Open(testPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, d := range []int{3, 5, 4} {
		if _, err := st.Backup(day(d)); err != nil {
			t.Fatal(err)
		}
	}
	got, err := LatestBackup(st.Path)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(got) != "wisp-2026-12-05.db" {
		t.Errorf("LatestBackup = %q, want wisp-2026-12-05.db", got)
	}
}

func TestLatestBackupWithNoneIsAnError(t *testing.T) {
	if _, err := LatestBackup(testPath(t)); err == nil {
		t.Error("LatestBackup succeeded with no backups")
	}
}
