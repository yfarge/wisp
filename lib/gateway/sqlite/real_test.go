package sqlite

import (
	"os"
	"path/filepath"
	"testing"
)

// TestRealDatabaseMigrates migrates a copy of a real database: WISP_TEST_DB
// names a file made with sqlite3's .backup. The named file is only read; the
// test opens a copy of it in a temporary folder.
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
	st, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	counts := []struct{ name, query string }{
		{"tasks", "SELECT COUNT(*) FROM task"},
		{"sessions", "SELECT COUNT(*) FROM session"},
		{"tasks without a session", "SELECT COUNT(*) FROM task t WHERE NOT EXISTS (SELECT 1 FROM session s WHERE s.id = t.id AND s.key = t.id)"},
		{"tasks with a snapshot", "SELECT COUNT(*) FROM task WHERE snapshot IS NOT NULL"},
		{"snapshots", "SELECT COUNT(*) FROM snapshot"},
		{"tasks with a number", "SELECT COUNT(*) FROM task WHERE number IS NOT NULL"},
		{"port blocks", "SELECT COUNT(*) FROM port_block"},
		{"numbers that differ", "SELECT COUNT(*) FROM task t LEFT JOIN port_block b ON b.task_id = t.id WHERE t.number IS NOT b.number"},
		{"panes", "SELECT COUNT(*) FROM pane"},
		{"panes with no session", "SELECT COUNT(*) FROM pane p WHERE NOT EXISTS (SELECT 1 FROM session s WHERE s.id = p.session_id)"},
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

	for _, pair := range [][2]string{{"sessions", "tasks"}, {"snapshots", "tasks with a snapshot"}, {"port blocks", "tasks with a number"}} {
		if got[pair[0]] != got[pair[1]] {
			t.Errorf("%s = %d, want %d, as many as %s", pair[0], got[pair[0]], got[pair[1]], pair[1])
		}
	}
	for _, name := range []string{"tasks without a session", "numbers that differ", "panes with no session", "foreign_key_check violations"} {
		if got[name] != 0 {
			t.Errorf("%s = %d, want 0", name, got[name])
		}
	}
}
