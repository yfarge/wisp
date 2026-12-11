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
// names a file made with sqlite3's .backup, at migration 18. The named file
// is only read; the test opens a copy of it in a temporary folder. Before
// migrating it reads each table's count. After, it checks that no row was
// lost or added (but migration 19's own), that the workflow tables are
// empty, that no event names a run, and that no reference is broken.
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

	if n, _ := schemaOf(t, p); n != 18 {
		t.Fatalf("the copy is at migration %d, want 18", n)
	}
	counts := readCounts(t, p)
	tables := slices.Sorted(maps.Keys(counts))
	for _, table := range tables {
		t.Logf("before: %s: %d rows", table, counts[table])
	}

	st, err := openAtPath(p, 19)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	for _, table := range tables {
		want := counts[table]
		if table == "migration" {
			want++ // 19's own row
		}
		if got := count(t, st, table); got != want {
			t.Errorf("%s has %d rows, want %d", table, got, want)
		}
	}
	for _, table := range []string{"workflow_run", "workflow_activity", "workflow_lock"} {
		n := count(t, st, table)
		if n != 0 {
			t.Errorf("%s has %d rows, want none", table, n)
		}
		t.Logf("after: %s: %d rows", table, n)
	}
	var named int
	if err := st.DB.QueryRow("SELECT count(*) FROM event WHERE run_id IS NOT NULL").Scan(&named); err != nil || named != 0 {
		t.Errorf("%d events name a run (%v), want none", named, err)
	}
	t.Logf("after: events naming a run: %d", named)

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
