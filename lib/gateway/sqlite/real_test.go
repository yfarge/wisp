package sqlite

import (
	"database/sql"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRealDatabaseMigrates migrates a copy of a real database: WISP_TEST_DB
// names a file made with sqlite3's .backup, from before migration 14. The
// named file is only read; the test opens a copy of it in a temporary
// folder. It reads each worktree's task_id before migrating, and checks
// after that task_member holds the same pairs and no rows were lost, that
// worktree no longer has task_id, and that setup_run and task_member refer
// to worktree and task as migration 15 leaves them.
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

	if n, _ := schemaOf(t, p); n >= 14 {
		t.Fatalf("the copy is at migration %d, want one from before 14", n)
	}
	old := readOldWorktrees(t, p)
	t.Logf("before: %d tasks, %d worktrees, %d setup runs", old.tasks, len(old.taskOf), old.setupRuns)

	st, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	counts := []struct{ name, query string }{
		{"members", "SELECT COUNT(*) FROM task_member"},
		{"tasks", "SELECT COUNT(*) FROM task"},
		{"worktrees", "SELECT COUNT(*) FROM worktree"},
		{"setup runs", "SELECT COUNT(*) FROM setup_run"},
		{"tasks with no member", "SELECT COUNT(*) FROM task t WHERE NOT EXISTS (SELECT 1 FROM task_member m WHERE m.task_id = t.id)"},
		{"foreign_key_check violations", "SELECT COUNT(*) FROM pragma_foreign_key_check"},
	}
	got := map[string]int{}
	for _, c := range counts {
		var n int
		if err := st.DB.QueryRow(c.query).Scan(&n); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		got[c.name] = n
		t.Logf("%s: %d", c.name, n)
	}
	for name, want := range map[string]int{
		"tasks":      old.tasks,
		"worktrees":  len(old.taskOf),
		"setup runs": old.setupRuns,
	} {
		if got[name] != want {
			t.Errorf("%s = %d, want %d, as before migrating", name, got[name], want)
		}
	}
	for _, name := range []string{"tasks with no member", "foreign_key_check violations"} {
		if got[name] != 0 {
			t.Errorf("%s = %d, want 0", name, got[name])
		}
	}

	members := readPairs(t, st.DB, "SELECT worktree_id, task_id FROM task_member")
	if !maps.Equal(members, old.taskOf) {
		t.Errorf("task_member = %v, want each worktree's old task_id, %v", members, old.taskOf)
	}
	if got := strings.Join(columnsOf(t, st, "worktree"), ","); got != worktreeColumns {
		t.Errorf("worktree's columns = %s, want %s", got, worktreeColumns)
	}
	wantWorktreeReferences(t, st.DB)
}

// oldWorktrees is what a database from before migration 14 holds: each
// worktree's task_id, and how many tasks and setup runs there are.
type oldWorktrees struct {
	taskOf    map[string]string
	tasks     int
	setupRuns int
}

// readOldWorktrees reads the database at p, read-only, without migrating it.
func readOldWorktrees(t *testing.T, p string) oldWorktrees {
	t.Helper()
	db, err := sql.Open("sqlite", fileURI(p, "mode=ro"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	old := oldWorktrees{taskOf: readPairs(t, db, "SELECT id, task_id FROM worktree")}
	if err := db.QueryRow("SELECT COUNT(*) FROM task").Scan(&old.tasks); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM setup_run").Scan(&old.setupRuns); err != nil {
		t.Fatal(err)
	}
	return old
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
