package sqlite

import (
	"database/sql"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// mayRemove16 maps each worktree's id to today's decision on whether its
// task's agents may remove it: the newest worktree_added event with its
// member row's task_id and its repo_name is by an agent whose actor_task is
// the event's task. It orders events as eventlog.Find does.
const mayRemove16 = `SELECT w.id, COALESCE((SELECT e.actor = 'agent' AND e.actor_task IS NOT NULL AND e.actor_task = e.task
	FROM task_member m JOIN event e ON e.kind = 'worktree_added' AND e.task_id = m.task_id AND e.repo = w.repo_name
	WHERE m.worktree_id = w.id ORDER BY e.at DESC, e.id DESC LIMIT 1), 0) FROM worktree w`

// mayRemove17 is the same decision read from added_by: an agent's, whose
// task_id is the worktree's task.
const mayRemove17 = `SELECT w.id, COALESCE((SELECT w.added_by ->> '$.kind' = 'agent' AND w.added_by ->> '$.task_id' = m.task_id
	FROM task_member m WHERE m.worktree_id = w.id), 0) FROM worktree w`

// TestRealDatabaseMigrates migrates a copy of a real database: WISP_TEST_DB
// names a file made with sqlite3's .backup, at migration 16. The named file
// is only read; the test opens a copy of it in a temporary folder. Before
// migrating it reads each table's count and, for each worktree, today's
// decision on whether its task's agents may remove it. After, it checks
// that no row was lost or added (but migration 17's own), that added_by
// gives each worktree the same decision, that every parent is older than
// its child and no task is its own ancestor, and that no reference is
// broken.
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

	if n, _ := schemaOf(t, p); n != 16 {
		t.Fatalf("the copy is at migration %d, want 16", n)
	}
	counts, before := readOld17(t, p)
	tables := slices.Sorted(maps.Keys(counts))
	for _, table := range tables {
		t.Logf("before: %s: %d rows", table, counts[table])
	}
	agents := 0
	for _, may := range before {
		if may == "1" {
			agents++
		}
	}
	t.Logf("before: %d of %d worktrees were added by their own task's agent", agents, len(before))

	st, err := openAtPath(p, 17)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	for _, table := range tables {
		want := counts[table]
		if table == "migration" {
			want++ // 17's own row
		}
		if got := count(t, st, table); got != want {
			t.Errorf("%s has %d rows, want %d", table, got, want)
		}
	}

	after := readPairs(t, st.DB, mayRemove17)
	for id, may := range before {
		if after[id] != may {
			t.Errorf("worktree %s: its agents may remove it = %s after migrating, want %s as before", id, after[id], may)
		}
	}

	for kind, n := range readPairs(t, st.DB, `SELECT COALESCE(added_by ->> '$.kind', 'NULL'), COUNT(*) FROM worktree GROUP BY 1`) {
		t.Logf("after: added_by %s: %s worktrees", kind, n)
	}
	for addedBy, w := range readPairs(t, st.DB, `SELECT COALESCE(w.added_by, 'NULL') || ' in ' || t.name, group_concat(w.repo_name, ', ')
		FROM worktree w JOIN task_member m ON m.worktree_id = w.id JOIN task t ON t.id = m.task_id GROUP BY 1`) {
		t.Logf("after: %s: %s", addedBy, w)
	}

	var parents, younger int
	if err := st.DB.QueryRow(`SELECT COUNT(*), COALESCE(SUM(p.created_at >= c.created_at), 0)
		FROM task c JOIN task p ON p.id = c.parent_id`).Scan(&parents, &younger); err != nil {
		t.Fatal(err)
	}
	if younger != 0 {
		t.Errorf("%d tasks have a parent no older than they are, want none", younger)
	}
	t.Logf("after: %d tasks have a parent", parents)
	var cycles int
	if err := st.DB.QueryRow(`WITH RECURSIVE up(child, ancestor, depth) AS (
			SELECT id, parent_id, 1 FROM task WHERE parent_id IS NOT NULL
			UNION ALL
			SELECT up.child, t.parent_id, up.depth + 1 FROM up JOIN task t ON t.id = up.ancestor
			WHERE t.parent_id IS NOT NULL AND up.depth < (SELECT COUNT(*) FROM task))
		SELECT COUNT(*) FROM up WHERE ancestor = child`).Scan(&cycles); err != nil {
		t.Fatal(err)
	}
	if cycles != 0 {
		t.Errorf("%d tasks are their own ancestor, want none", cycles)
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

// readOld17 reads the database at p, read-only, without migrating it: each
// table's count, and mayRemove16 for each worktree.
func readOld17(t *testing.T, p string) (map[string]int, map[string]string) {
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
	return counts, readPairs(t, db, mayRemove16)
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
