package chores

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"wisp/lib/gateway/sqlite"
)

// backupsIn lists the backups folder's names.
func backupsIn(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// The backup chore runs at wispd's start and hourly, and takes the day's
// backup once: the first run of each day writes wisp-<date>.db, and the
// rest that day write nothing. It keeps the newest seven daily backups,
// and never touches the backups taken before a migration, nor a backup
// still being written.
func TestTheDailyBackupIsTakenOncePerDay(t *testing.T) {
	if BackupEvery != time.Hour {
		t.Errorf("BackupEvery = %v, want 1h", BackupEvery)
	}
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	dir := sqlite.BackupDir(st.Path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, keep := range []string{"wisp-before-23.db", ".wisp-backup-1234.db"} {
		if err := os.WriteFile(filepath.Join(dir, keep), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f, l := newFakeTimers(time.Date(2026, 12, 1, 0, 30, 0, 0, time.UTC)), &logged{}
	b := &Backup{Store: st, Now: f.Now, Logf: l.logf}
	c := b.Chore()
	if c.Name != "backup" || c.Every != BackupEvery || !c.AtStart {
		t.Errorf("the backup chore = %q every %v, at start %v; want backup, hourly, at start", c.Name, c.Every, c.AtStart)
	}
	r := newRuns()
	run := c.Run
	c.Run = func(ctx context.Context) error { err := run(ctx); _ = r.run(ctx); return err }
	scheduled(t, f, l, c)
	r.wait(t, "at the start")
	daily := func() []string {
		return slices.DeleteFunc(backupsIn(t, dir), func(n string) bool { return n == "wisp-before-23.db" || n == ".wisp-backup-1234.db" })
	}
	if got, want := daily(), []string{"wisp-2026-12-01.db"}; !slices.Equal(got, want) {
		t.Fatalf("after the start: %q, want %q", got, want)
	}
	made := 1
	for hour := 1; hour < 24*9; hour++ {
		f.waitMade(t, made)
		f.advance(time.Hour)
		r.wait(t, "hourly")
		made++
	}
	want := []string{"wisp-2026-12-03.db", "wisp-2026-12-04.db", "wisp-2026-12-05.db", "wisp-2026-12-06.db",
		"wisp-2026-12-07.db", "wisp-2026-12-08.db", "wisp-2026-12-09.db"}
	if got := daily(); !slices.Equal(got, want) {
		t.Errorf("after nine days: %q, want %q", got, want)
	}
	for _, keep := range []string{"wisp-before-23.db", ".wisp-backup-1234.db"} {
		if _, err := os.Stat(filepath.Join(dir, keep)); err != nil {
			t.Errorf("%s: %v; want it kept", keep, err)
		}
	}
	var took int
	for _, line := range l.all() {
		if filepath.Ext(line) == ".db" {
			took++
		}
	}
	if took != 9 {
		t.Errorf("logged %d backups taken, want one a day: %q", took, l.all())
	}
}

// As wispd stops, the backup in flight is waited for 10 s: VACUUM INTO
// takes no context, and a big database takes a while to copy.
func TestWispdWaitsTenSecondsForTheBackup(t *testing.T) {
	if BackupStopWait != 10*time.Second {
		t.Errorf("BackupStopWait = %v, want 10s", BackupStopWait)
	}
	if c := (&Backup{}).Chore(); c.StopWait != BackupStopWait {
		t.Errorf("the backup chore's StopWait = %v, want BackupStopWait", c.StopWait)
	}
}
