package sqlite

import (
	"database/sql"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// TestRealDatabaseMigrates migrates a copy of a real database: WISP_TEST_DB
// names a file made with sqlite3's .backup, at migration 19. The named file
// is only read; the test opens a copy of it in a temporary folder. Before
// migrating it reads each table's count, and how many tasks have migrate
// progress. After, it checks that no row was lost or added but migration
// 20's own: one parked migrate run per such task, with its seven
// activities and its lock (Decision 21), and that the progress columns
// are gone, no reference is broken, and the database is whole. It logs
// counts only, never a task's name.
func TestRealDatabaseMigrates(t *testing.T) {
	src := os.Getenv("WISP_TEST_DB")
	if src == "" {
		t.Skip("WISP_TEST_DB names no database")
	}
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "wisp.db")
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}

	if n, _ := schemaOf(t, p); n != 19 {
		t.Fatalf("the copy is at migration %d, want 19", n)
	}
	counts := readCounts(t, p)
	tables := slices.Sorted(maps.Keys(counts))
	for _, table := range tables {
		t.Logf("before: %s: %d rows", table, counts[table])
	}
	progress, held, events := readProgress(t, p)
	t.Logf("before: tasks with migrate progress: %d, of which an unfinished run holds %d", progress, held)
	t.Logf("before: events naming a run: %d", events)

	st, err := openAtPath(p, 20)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	if _, err := os.Stat(filepath.Join(BackupDir(p), "wisp-before-20.db")); err != nil {
		t.Errorf("no wisp-before-20.db: %v", err)
	}
	// Every task with progress gets a migrate run with seven activities;
	// one another run holds gets an ended one, a trace, and no lock.
	converted := progress - held
	added := map[string]int{"migration": 1, "workflow_run": progress, "workflow_activity": 7 * progress, "workflow_lock": converted}
	for _, table := range tables {
		want := counts[table] + added[table]
		got := count(t, st, table)
		if got != want {
			t.Errorf("%s has %d rows, want %d", table, got, want)
		}
		if added[table] > 0 {
			t.Logf("after: %s: %d rows", table, got)
		}
	}
	var parked int
	if err := st.DB.QueryRow(`SELECT count(*) FROM workflow_run WHERE workflow = 'migrate' AND state = 'parked'
		AND reason = 'converted from a wisp migrate that was cut short'`).Scan(&parked); err != nil || parked != converted {
		t.Errorf("%d converted migrate runs (%v), want %d", parked, err, converted)
	}
	t.Logf("after: converted migrate runs: %d", parked)
	var traces int
	if err := st.DB.QueryRow(`SELECT count(*) FROM workflow_run WHERE workflow = 'migrate' AND state = 'cancelled'
		AND reason LIKE 'not converted: %'`).Scan(&traces); err != nil || traces != held {
		t.Errorf("%d traces of dropped progress (%v), want %d", traces, err, held)
	}
	t.Logf("after: traces of dropped progress: %d", traces)
	shapes := readPairs(t, st.DB, `SELECT shape, count(*) FROM (
		SELECT r.parked_seq || ':' || group_concat(a.state, ',') AS shape
		FROM workflow_run r JOIN (SELECT * FROM workflow_activity ORDER BY seq) a ON a.run_id = r.id
		WHERE r.reason = 'converted from a wisp migrate that was cut short' GROUP BY r.id) GROUP BY shape`)
	for shape, n := range shapes {
		t.Logf("after: converted runs parked at seq %s: %s", shape, n)
	}
	for _, col := range []string{"migrate_rebuild", "migrate_finish", "migrate_name"} {
		if columnExists(st, "task", col) {
			t.Errorf("task still has %s", col)
		}
	}
	var named int
	if err := st.DB.QueryRow("SELECT count(*) FROM event WHERE run_id IS NOT NULL").Scan(&named); err != nil || named != events {
		t.Errorf("%d events name a run (%v), want %d, as before", named, err, events)
	}

	violations := count(t, st, "pragma_foreign_key_check")
	if violations != 0 {
		t.Errorf("foreign_key_check reports %d violations, want none", violations)
	}
	t.Logf("after: foreign_key_check reports %d violations", violations)
	var integrity string
	if err := st.DB.QueryRow("PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
		t.Errorf("integrity_check = %q, %v; want ok", integrity, err)
	}
	t.Logf("after: integrity_check %s", integrity)
}

// readProgress reads, in the database at p, read-only and at 19: how many
// tasks have migrate progress, how many of those another unfinished run
// holds (a run of the task, or its lock), and how many events name a run.
func readProgress(t *testing.T, p string) (progress, held, events int) {
	t.Helper()
	db, err := sql.Open("sqlite", fileURI(p, "mode=ro"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.QueryRow(`SELECT count(*), COALESCE(SUM(EXISTS (SELECT 1 FROM workflow_run r WHERE r.task_id = t.id AND r.ended_at IS NULL)
			OR EXISTS (SELECT 1 FROM workflow_lock l WHERE l.key = t.id)), 0)
		FROM task t WHERE migrate_rebuild OR migrate_finish OR migrate_name IS NOT NULL`).Scan(&progress, &held); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT count(*) FROM event WHERE run_id IS NOT NULL").Scan(&events); err != nil {
		t.Fatal(err)
	}
	return progress, held, events
}

// readCounts reads each table's count in the database at p, read-only,
// without migrating it.
func readCounts(t *testing.T, p string) map[string]int {
	t.Helper()
	db, err := sql.Open("sqlite", fileURI(p, "mode=ro"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	counts := map[string]int{}
	for _, table := range readPairs(t, db, "SELECT name, name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite\\_%' ESCAPE '\\'") {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM "` + table + `"`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		counts[table] = n
	}
	return counts
}

// readPairs maps each row's first column to its second.
func readPairs(t *testing.T, db *sql.DB, query string) map[string]string {
	t.Helper()
	rows, err := db.Query(query)
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	defer rows.Close()
	pairs := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			t.Fatal(err)
		}
		pairs[k] = v
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return pairs
}
