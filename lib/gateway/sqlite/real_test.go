package sqlite

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

// TestRealDatabaseMigrates migrates a copy of a real database: WISP_TEST_DB
// names a file made with sqlite3's .backup, from before migration 13. The
// named file is only read; the test opens a copy of it in a temporary
// folder. It reads the task columns migrations 12 and 13 move before
// migrating, and checks each moved value after.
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

	old := readOldTasks(t, p)
	t.Logf("before: %d tasks, %d with a snapshot, %d with a number, %d panes",
		len(old.names), old.snapshots, len(old.numbers), old.panes)

	st, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	counts := []struct{ name, query string }{
		{"tasks", "SELECT COUNT(*) FROM task"},
		{"sessions", "SELECT COUNT(*) FROM session"},
		{"tasks without a session", "SELECT COUNT(*) FROM task t WHERE NOT EXISTS (SELECT 1 FROM session s WHERE s.id = t.id AND s.key = t.id)"},
		{"tasks named unlike their session", "SELECT COUNT(*) FROM task t JOIN session s ON s.key = t.id WHERE t.name <> s.tmux_name"},
		{"snapshots", "SELECT COUNT(*) FROM snapshot"},
		{"port blocks", "SELECT COUNT(*) FROM port_block"},
		{"panes", "SELECT COUNT(*) FROM pane"},
		{"panes with no session", "SELECT COUNT(*) FROM pane p WHERE NOT EXISTS (SELECT 1 FROM session s WHERE s.id = p.session_id)"},
		{"sessions with no task", "SELECT COUNT(*) FROM session s WHERE NOT EXISTS (SELECT 1 FROM task t WHERE t.id = s.key)"},
		{"port blocks with no task", "SELECT COUNT(*) FROM port_block b WHERE NOT EXISTS (SELECT 1 FROM task t WHERE t.id = b.task_id)"},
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
		"tasks":       len(old.names),
		"sessions":    len(old.names),
		"snapshots":   old.snapshots,
		"port blocks": len(old.numbers),
		"panes":       old.panes,
	} {
		if got[name] != want {
			t.Errorf("%s = %d, want %d, as before migrating", name, got[name], want)
		}
	}
	for _, name := range []string{"tasks without a session", "tasks named unlike their session", "panes with no session",
		"sessions with no task", "port blocks with no task", "foreign_key_check violations"} {
		if got[name] != 0 {
			t.Errorf("%s = %d, want 0", name, got[name])
		}
	}

	rows, err := st.DB.Query(`SELECT t.id, t.name, t.created_at, COALESCE(b.number, 0)
		FROM task t LEFT JOIN port_block b ON b.task_id = t.id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, name, created string
		var number int
		if err := rows.Scan(&id, &name, &created, &number); err != nil {
			t.Fatal(err)
		}
		if name != old.names[id] {
			t.Errorf("task %s's name = %q, want its tmux_name %q", id, name, old.names[id])
		}
		if number != old.numbers[id] {
			t.Errorf("task %s's number = %d, want %d", id, number, old.numbers[id])
		}
		if oldest, ok := old.oldest[id]; ok && created != oldest {
			t.Errorf("task %s's created_at = %s, want its oldest worktree's, %s", id, created, oldest)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}

	var parent, onDelete string
	if err := st.DB.QueryRow(`SELECT "table", on_delete FROM pragma_foreign_key_list('worktree') WHERE "from" = 'task_id'`).Scan(&parent, &onDelete); err != nil ||
		parent != "task" || onDelete != "NO ACTION" {
		t.Errorf("worktree.task_id references %q on delete %q, %v; want task, NO ACTION", parent, onDelete, err)
	}
}

// oldTasks is what a database from before migration 13 holds in the task
// columns that move: each task's tmux_name and number, how many tasks have
// a snapshot, each task's oldest worktree's created_at, and the panes.
type oldTasks struct {
	names     map[string]string
	numbers   map[string]int
	oldest    map[string]string
	snapshots int
	panes     int
}

// readOldTasks reads the database at p, read-only, without migrating it.
func readOldTasks(t *testing.T, p string) oldTasks {
	t.Helper()
	db, err := sql.Open("sqlite", fileURI(p, "mode=ro"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	old := oldTasks{names: map[string]string{}, numbers: map[string]int{}, oldest: map[string]string{}}
	rows, err := db.Query(`SELECT id, tmux_name, COALESCE(number, 0), snapshot IS NOT NULL,
		(SELECT MIN(created_at) FROM worktree WHERE worktree.task_id = task.id) FROM task`)
	if err != nil {
		t.Fatalf("reading the task columns migration 13 drops (is the copy from before it?): %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, name string
		var number int
		var snapshot bool
		var oldest sql.NullString
		if err := rows.Scan(&id, &name, &number, &snapshot, &oldest); err != nil {
			t.Fatal(err)
		}
		old.names[id] = name
		if number != 0 {
			old.numbers[id] = number
		}
		if snapshot {
			old.snapshots++
		}
		if oldest.Valid {
			old.oldest[id] = oldest.String
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM pane").Scan(&old.panes); err != nil {
		t.Fatal(err)
	}
	return old
}
