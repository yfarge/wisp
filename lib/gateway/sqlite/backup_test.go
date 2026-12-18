package sqlite

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"wisp/lib/common/qid"
)

func day(n int) time.Time { return time.Date(2026, 12, n, 9, 0, 0, 0, time.Local) }

func TestBackupWritesOneCopyPerDay(t *testing.T) {
	st, err := Open(testPath(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Error(err)
		}
	})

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
	if err := copy.Close(); err != nil {
		t.Error(err)
	}
}

// Commands started together each find no backup for the day yet: each
// writes one, and none fails on the file another is writing.
func TestBackupsTakenAtOnceAllSucceed(t *testing.T) {
	p := testPath(t)
	first, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	first.Close()
	for round := range 5 {
		var wg sync.WaitGroup
		errs := make(chan error, 4)
		for range 4 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				st, err := Open(p)
				if err != nil {
					errs <- err
					return
				}
				defer st.Close()
				if _, err := st.Backup(day(10 + round)); err != nil {
					errs <- err
				}
			}()
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Errorf("round %d: %v", round, err)
		}
	}
	names, err := backups(BackupDir(p))
	if err != nil || len(names) != 5 {
		t.Errorf("backups = %v (%v), want one a day for 5 days and nothing else", names, err)
	}
	entries, _ := os.ReadDir(BackupDir(p))
	if len(entries) != 5 {
		t.Errorf("the backups folder holds %d files, want 5: no partial copies left", len(entries))
	}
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
	if _, err := st.DB.Exec("INSERT INTO task (id, display_id, name, folder, created_at) VALUES ('qid::task:01a25518-857b-77ed-8d33-7757ed0d3377', 'k7wq2m3x', 'backend/x', '/tmp/x', 'now')"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Backup(day(7)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec("DELETE FROM task"); err != nil {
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
	if err := st.DB.QueryRow("SELECT COUNT(*) FROM task").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("sessions after restore = %d, want 1", n)
	}
}

// Hooks open the database all the time, wisp db restore included: the
// restore still succeeds and leaves the backup's rows in place, never an
// empty database.
func TestRestoreWhileOthersOpenTheDatabase(t *testing.T) {
	for round := 0; round < 20; round++ {
		p := testPath(t)
		st, err := Open(p)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.DB.Exec("INSERT INTO task (id, display_id, name, folder, created_at) VALUES ('qid::task:01a25518-857b-77ed-8d33-7757ed0d3377', 'k7wq2m3x', 'backend/x', '/tmp/x', 'now')"); err != nil {
			t.Fatal(err)
		}
		backup, err := st.Backup(day(7))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.DB.Exec("DELETE FROM task"); err != nil {
			t.Fatal(err)
		}
		st.Close()

		stop := make(chan struct{})
		var wg sync.WaitGroup
		for g := 0; g < 4; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for {
					select {
					case <-stop:
						return
					default:
					}
					if hook, err := Open(p); err == nil {
						id := qid.NewOf[qid.Task](time.Now())
						if _, err := hook.DB.Exec("INSERT INTO task (id, display_id, name, folder, created_at) VALUES (?, ?, ?, '/tmp/h', 'now')",
							id, id.DisplayID(), qid.NewDisplayID()); err != nil {
							t.Error(err)
						}
						hook.Close()
					}
				}
			}()
		}
		time.Sleep(5 * time.Millisecond)
		_, restoreErr := Restore(p, backup)
		close(stop)
		wg.Wait()
		if restoreErr != nil {
			t.Fatalf("round %d: Restore: %v", round, restoreErr)
		}

		st, err = Open(p)
		if err != nil {
			t.Fatalf("round %d: %v", round, err)
		}
		var kept int
		if err := st.DB.QueryRow("SELECT COUNT(*) FROM task WHERE display_id = 'k7wq2m3x'").Scan(&kept); err != nil {
			t.Fatal(err)
		}
		st.Close()
		if kept != 1 {
			t.Fatalf("round %d: the backup's row isn't in the restored database", round)
		}
	}
}

// A damaged database can't be restored through SQLite; its file is
// replaced, and kept.
func TestRestoreReplacesADamagedDatabase(t *testing.T) {
	p := testPath(t)
	st, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec("INSERT INTO task (id, display_id, name, folder, created_at) VALUES ('qid::task:01a25518-857b-77ed-8d33-7757ed0d3377', 'k7wq2m3x', 'backend/x', '/tmp/x', 'now')"); err != nil {
		t.Fatal(err)
	}
	backup, err := st.Backup(day(7))
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	os.Remove(p + "-wal")
	os.Remove(p + "-shm")
	if err := os.WriteFile(p, []byte("damaged"), 0o600); err != nil {
		t.Fatal(err)
	}

	replaced, err := Restore(p, backup)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(replaced); string(b) != "damaged" {
		t.Errorf("the replaced file holds %q", b)
	}
	st, err = Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var kept int
	if err := st.DB.QueryRow("SELECT COUNT(*) FROM task WHERE display_id = 'k7wq2m3x'").Scan(&kept); err != nil {
		t.Fatal(err)
	}
	if kept != 1 {
		t.Error("the backup's row isn't in the restored database")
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

// schemaOf is the newest migration a database file records and the runner
// table it's in, read without opening it as a store: that would migrate it.
func schemaOf(t *testing.T, path string) (int, string) {
	t.Helper()
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("no database at %s: %v", path, err)
	}
	db, err := sql.Open("sqlite", fileURI(path, "mode=ro"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, table := range []string{"migration", "migrations"} {
		var n int
		if err := db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?", table).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			continue
		}
		if err := db.QueryRow("SELECT MAX(id) FROM " + table).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n, table
	}
	return 0, ""
}

// openAtPath opens path with the list cut to its first n migrations, as a
// build at migration n would.
func openAtPath(path string, n int) (*Store, error) {
	all := migrations
	migrations = all[:n]
	defer func() { migrations = all }()
	return Open(path)
}

// preMigrationBackup is where Open keeps the database at p as it was before
// migrating it to this build's latest migration.
func preMigrationBackup(p string) string {
	return filepath.Join(BackupDir(p), fmt.Sprintf("wisp-before-%d.db", migrations[len(migrations)-1].id))
}

// Opening a database with pending migrations first copies it as it is, at
// its old schema, beside the daily backups.
func TestOpenBacksUpBeforeMigrating(t *testing.T) {
	p := testPath(t)
	st := openAt(t, p, 8)
	execAll(t, st, "INSERT INTO tasks (id, tmux_name, folder) VALUES ('k7wq2m3x', 'backend/a', '/wt/a')")
	st.Close()

	st, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	st.Close()

	before := preMigrationBackup(p)
	fi, err := os.Stat(before)
	if err != nil {
		t.Fatalf("no pre-migration backup: %v", err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("the backup's mode = %v, want 0600", fi.Mode().Perm())
	}
	if n, _ := schemaOf(t, before); n != 8 {
		t.Errorf("the backup is at migration %d, want 8", n)
	}
	entries, _ := os.ReadDir(BackupDir(p))
	if len(entries) != 1 {
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Errorf("backups = %v, want only the pre-migration one", names)
	}
	old, err := openAtPath(before, 8)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	if got := count(t, old, "tasks"); got != 1 {
		t.Errorf("the backup holds %d tasks, want 1", got)
	}
}

// An older wisp reads its history from migrations: the backup keeps that
// name, so the older wisp can open it after a rollback.
func TestThePreMigrationBackupKeepsTheOldRunnerTable(t *testing.T) {
	p := testPath(t)
	st := openAt(t, p, 8)
	execAll(t, st, "ALTER TABLE migration RENAME TO migrations")
	st.Close()

	st, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	st.Close()

	before := preMigrationBackup(p)
	if n, table := schemaOf(t, before); n != 8 || table != "migrations" {
		t.Errorf("the backup is at %d in %q, want 8 in migrations", n, table)
	}
}

// A new database has nothing to back up.
func TestANewDatabaseHasNoPreMigrationBackup(t *testing.T) {
	p := testPath(t)
	st, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	if entries, _ := os.ReadDir(BackupDir(p)); len(entries) != 0 {
		t.Errorf("a new database left %d backups", len(entries))
	}
}

// A pre-migration backup already there is the first one taken: it's left
// as it is.
func TestOpenLeavesAPreMigrationBackupThatExists(t *testing.T) {
	p := testPath(t)
	st := openAt(t, p, 8)
	st.Close()
	before := preMigrationBackup(p)
	if err := os.MkdirAll(BackupDir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(before, []byte("first"), 0o600); err != nil {
		t.Fatal(err)
	}

	st, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	if b, _ := os.ReadFile(before); string(b) != "first" {
		t.Errorf("the pre-migration backup was replaced")
	}
	if entries, _ := os.ReadDir(BackupDir(p)); len(entries) != 1 {
		t.Errorf("%d files in backups, want the one backup and no leftovers", len(entries))
	}
}

// Hooks open the database at the same moment. Each migrates or waits, and
// the backup is whole and at the old schema.
func TestOpensAtOnceLeaveOneWholePreMigrationBackup(t *testing.T) {
	p := testPath(t)
	st := openAt(t, p, 8)
	execAll(t, st, "INSERT INTO tasks (id, tmux_name, folder) VALUES ('k7wq2m3x', 'backend/a', '/wt/a')")
	st.Close()

	var wg sync.WaitGroup
	errs := make([]error, 6)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			st, err := Open(p)
			if err == nil {
				st.Close()
			}
			errs[i] = err
		}()
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatalf("Open = %v", err)
		}
	}
	before := preMigrationBackup(p)
	if n, _ := schemaOf(t, before); n != 8 {
		t.Errorf("the backup is at migration %d, want 8", n)
	}
	if entries, _ := os.ReadDir(BackupDir(p)); len(entries) != 1 {
		t.Errorf("%d files in backups, want the one backup and no leftovers", len(entries))
	}
}

// The daily backups' count leaves pre-migration backups out: they're kept
// for good, and the newest backup is still the newest day's.
func TestPreMigrationBackupsAreKeptAndNotTheLatest(t *testing.T) {
	p := testPath(t)
	st := openAt(t, p, 8)
	st.Close()
	st, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for d := 1; d <= 9; d++ {
		if _, err := st.Backup(day(d)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(preMigrationBackup(p)); err != nil {
		t.Errorf("the pre-migration backup was pruned: %v", err)
	}
	entries, _ := os.ReadDir(BackupDir(p))
	if len(entries) != 8 {
		t.Errorf("%d backups, want 7 days and the pre-migration one", len(entries))
	}
	latest, err := LatestBackup(p)
	if err != nil || filepath.Base(latest) != "wisp-2026-12-09.db" {
		t.Errorf("LatestBackup = %q, %v; want the newest day's", latest, err)
	}
}

// A failed migration's error names the backup to restore.
func TestAFailedMigrationNamesTheBackup(t *testing.T) {
	p := testPath(t)
	st, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	all := migrations
	next := len(all) + 1
	migrations = append(append([]migration{}, all...), migration{next, "fails", "SELECT * FROM no_such_table"})
	_, err = Open(p)
	migrations = all
	before := filepath.Join(BackupDir(p), fmt.Sprintf("wisp-before-%d.db", next))
	if err == nil || !strings.Contains(err.Error(), before) {
		t.Errorf("Open = %v, want it to name %s", err, before)
	}
}

// With no argument, restore puts back the newest daily backup, unless a
// newer wisp migrated the database: then it's the backup taken before that
// migration, which this build can open.
func TestBackupToRestore(t *testing.T) {
	p := testPath(t)
	st := openAt(t, p, 8)
	st.Close()
	st, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Backup(day(9)); err != nil {
		t.Fatal(err)
	}
	st.Close()

	got, err := BackupToRestore(p)
	if err != nil || filepath.Base(got) != "wisp-2026-12-09.db" {
		t.Errorf("BackupToRestore on a database this build knows = %q, %v; want the newest day's", got, err)
	}

	// A newer wisp adds migration 12, backing up first.
	all := migrations
	migrations = append(append([]migration{}, all...), migration{len(all) + 1, "newer", "CREATE TABLE newer (id INTEGER)"})
	st, err = Open(p)
	migrations = all
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Backup(day(10)); err != nil {
		t.Fatal(err)
	}
	st.Close()

	got, err = BackupToRestore(p)
	if err != nil || filepath.Base(got) != fmt.Sprintf("wisp-before-%d.db", len(all)+1) {
		t.Errorf("BackupToRestore on a newer database = %q, %v; want the backup before the newer migration", got, err)
	}
}

// Migrations 14 and 15 ship in one build: opening a database at 13 keeps
// it as it was in wisp-before-15.db, the rollback to the build before.
func TestOpeningAt13BacksUpBefore15(t *testing.T) {
	p := testPath(t)
	st := openAt(t, p, 13)
	execAll(t, st,
		"INSERT INTO task (id, name, folder, created_at) VALUES ('t1', 'cache-tab', '/t/a', 'now')",
		`INSERT INTO worktree (id, task_id, repo, repo_name, name, path, created_at)
			VALUES ('w1', 't1', 'github.com/x/backend', 'backend', 'cache-tab', '/t/a/backend', 'now')`)
	st.Close()

	// Stop at 15: migration 16 refuses ids like t1.
	st, err := openAtPath(p, 15)
	if err != nil {
		t.Fatal(err)
	}
	st.Close()

	before := filepath.Join(BackupDir(p), "wisp-before-15.db")
	if n, _ := schemaOf(t, before); n != 13 {
		t.Errorf("wisp-before-15.db is at migration %d, want 13", n)
	}
	old, err := openAtPath(before, 13)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	var taskID string
	if err := old.DB.QueryRow("SELECT task_id FROM worktree WHERE id = 'w1'").Scan(&taskID); err != nil || taskID != "t1" {
		t.Errorf("the backup's worktree task_id = %q, %v; want t1", taskID, err)
	}
}

// Migrations 12 and 13 ship in one build: opening a database at 11 keeps
// it as it was in wisp-before-13.db, the rollback to the build before.
func TestOpeningAt11BacksUpBefore13(t *testing.T) {
	p := testPath(t)
	st := openAt(t, p, 11)
	execAll(t, st, "INSERT INTO task (id, tmux_name, folder, number) VALUES ('t1', 'cache-tab', '/t/a', 3)")
	st.Close()

	st, err := openAtPath(p, 13)
	if err != nil {
		t.Fatal(err)
	}
	st.Close()

	before := filepath.Join(BackupDir(p), "wisp-before-13.db")
	if n, _ := schemaOf(t, before); n != 11 {
		t.Errorf("wisp-before-13.db is at migration %d, want 11", n)
	}
	old, err := openAtPath(before, 11)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	var number int
	if err := old.DB.QueryRow("SELECT number FROM task WHERE id = 't1'").Scan(&number); err != nil || number != 3 {
		t.Errorf("the backup's task number = %d, %v; want 3", number, err)
	}
}

// Opening a database at 15 keeps it as it was in wisp-before-16.db, the
// rollback to the build before.
func TestOpeningAt15BacksUpBefore16(t *testing.T) {
	p := testPath(t)
	st := openAt(t, p, 15)
	execAll(t, st, "INSERT INTO task (id, name, folder, created_at) VALUES ('k7wq2m3x', 'cache-tab', '/t/a', '2026-12-08T10:00:00.123456789Z')")
	st.Close()

	st, err := openAtPath(p, 16)
	if err != nil {
		t.Fatal(err)
	}
	st.Close()

	before := filepath.Join(BackupDir(p), "wisp-before-16.db")
	if n, _ := schemaOf(t, before); n != 15 {
		t.Errorf("wisp-before-16.db is at migration %d, want 15", n)
	}
	old, err := openAtPath(before, 15)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	var id string
	if err := old.DB.QueryRow("SELECT id FROM task").Scan(&id); err != nil || id != "k7wq2m3x" {
		t.Errorf("the backup's task id = %q, %v; want k7wq2m3x", id, err)
	}
}

// Opening a database at 16 keeps it as it was in wisp-before-17.db, the
// rollback to the build before.
func TestOpeningAt16BacksUpBefore17(t *testing.T) {
	p := testPath(t)
	st := openAt(t, p, 16)
	const task = "qid::task:01a25518-857b-77ed-8d33-7757ed0d3377"
	execAll(t, st, "INSERT INTO task (id, display_id, name, folder, created_at) VALUES ('"+task+"', 'k7wq2m3x', 'cache-tab', '/t/a', '2026-12-08T10:00:00.123456789Z')")
	st.Close()

	st, err := openAtPath(p, 17)
	if err != nil {
		t.Fatal(err)
	}
	st.Close()

	before := filepath.Join(BackupDir(p), "wisp-before-17.db")
	if n, _ := schemaOf(t, before); n != 16 {
		t.Errorf("wisp-before-17.db is at migration %d, want 16", n)
	}
	old, err := openAtPath(before, 16)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	var id string
	if err := old.DB.QueryRow("SELECT id FROM task").Scan(&id); err != nil || id != task {
		t.Errorf("the backup's task id = %q, %v; want %s", id, err, task)
	}
	if columnExists(old, "task", "parent_id") {
		t.Error("the backup's task has parent_id, want the table as it was at 16")
	}
}

// Opening a database at 17 keeps it as it was in wisp-before-18.db, the
// rollback to the build before.
func TestOpeningAt17BacksUpBefore18(t *testing.T) {
	p := testPath(t)
	st := openAt(t, p, 17)
	const task = "qid::task:01a25518-857b-77ed-8d33-7757ed0d3377"
	execAll(t, st, "INSERT INTO task (id, display_id, name, folder, created_at) VALUES ('"+task+"', 'k7wq2m3x', 'cache-tab', '/t/a', '2026-12-08T10:00:00.123456789Z')")
	st.Close()

	st, err := openAtPath(p, 18)
	if err != nil {
		t.Fatal(err)
	}
	if !tableExists(st, "pending_notification") {
		t.Error("the migrated database has no pending_notification, want 18's table")
	}
	st.Close()

	before := filepath.Join(BackupDir(p), "wisp-before-18.db")
	if n, _ := schemaOf(t, before); n != 17 {
		t.Errorf("wisp-before-18.db is at migration %d, want 17", n)
	}
	old, err := openAtPath(before, 17)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	var id string
	if err := old.DB.QueryRow("SELECT id FROM task").Scan(&id); err != nil || id != task {
		t.Errorf("the backup's task id = %q, %v; want %s", id, err, task)
	}
	if tableExists(old, "pending_notification") {
		t.Error("the backup has pending_notification, want the database as it was at 17")
	}
}

// A backup cut short (wispd stopped during VACUUM INTO) leaves its temp
// file. Each backup first removes a .wisp-backup-* temp file over an hour
// old, and nothing else: not a newer one, which another backup may still
// be writing, nor a folder, nor any other file however old.
func TestBackupRemovesStaleTempFiles(t *testing.T) {
	st, err := Open(testPath(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	dir := BackupDir(st.Path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * time.Hour)
	put := func(name string, at time.Time) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
		return path
	}
	stale := put(".wisp-backup-123.db", old)
	fresh := put(".wisp-backup-456.db", time.Now().Add(-10*time.Minute))
	keep := []string{
		fresh,
		put(".wisp-backup-789.txt", old),
		put("wisp-before-3.db.111.tmp", old),
		put("notes.db", old),
	}
	folder := filepath.Join(dir, ".wisp-backup-folder.db")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(folder, old, old); err != nil {
		t.Fatal(err)
	}
	keep = append(keep, folder)

	// Today's backup is there already: the stale file goes all the same.
	if _, err := st.Backup(day(7)); err != nil {
		t.Fatal(err)
	}
	stale2 := put(".wisp-backup-124.db", old)
	if _, err := st.Backup(day(7)); err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{stale, stale2} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Errorf("%s is still there, want it removed", filepath.Base(gone))
		}
	}
	for _, p := range keep {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s: %v, want it kept", filepath.Base(p), err)
		}
	}
}
