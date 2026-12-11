package sqlite

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"wisp/lib/common/qid"
)

// idColumns16 is every column migration 16 rewrites, as table.column, with
// the entity whose id it holds.
var idColumns16 = []struct{ table, column, entity string }{
	{"task", "id", "task"},
	{"worktree", "id", "worktree"},
	{"pane", "id", "pane"},
	{"agent", "id", "agent"},
	{"agent", "task_id", "task"},
	{"agent", "pane_id", "pane"},
	{"pane", "session_id", "task"},
	{"task_member", "task_id", "task"},
	{"task_member", "worktree_id", "worktree"},
	{"conversation", "agent_id", "agent"},
	{"status", "agent_id", "agent"},
	{"setup_run", "worktree_id", "worktree"},
	{"setup_run", "pane_id", "pane"},
	{"session", "id", "task"},
	{"session", "key", "task"},
	{"snapshot", "session_id", "task"},
	{"port_block", "task_id", "task"},
	{"status_history", "agent_id", "agent"},
	{"status_history", "pane_id", "pane"},
	{"event", "task_id", "task"},
	{"event", "actor_pane", "pane"},
}

// The time column of each entity's own rows, which its qid is made from.
var timeColumn16 = map[string]string{"task": "created_at", "worktree": "created_at", "pane": "created_at", "agent": "started_at"}

// snapshotPanes16 lists each snapshot's pane ids in order, one row per
// snapshot, by the snapshot's rowid.
const snapshotPanes16 = `SELECT s.rowid, COALESCE((SELECT json_group_array(p.value ->> 'id') FROM json_each(s.layout, '$.windows') w,
	json_each(w.value, '$.panes') p WHERE json_type(w.value, '$.panes') = 'array'), '[]') FROM snapshot s`

// TestRealDatabaseMigrates migrates a copy of a real database: WISP_TEST_DB
// names a file made with sqlite3's .backup, from before migration 16. The
// named file is only read; the test opens a copy of it in a temporary
// folder. It reads each table's count, each entity row's old id and time,
// and each snapshot's pane ids before migrating. After, it checks that no
// row was lost, that each row's id is the qid of its old id and time with
// the old id as its display id, that no column holds an 8-character id,
// that each snapshot names the same panes in the same order and is
// otherwise unchanged, and that no reference is broken.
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

	if n, _ := schemaOf(t, p); n >= 16 {
		t.Fatalf("the copy is at migration %d, want one from before 16", n)
	}
	old := readOld16(t, p)
	for _, table := range tables16 {
		t.Logf("before: %s: %d rows", table, old.counts[table])
	}

	st, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	for _, table := range tables16 {
		if got := count(t, st, table); got != old.counts[table] {
			t.Errorf("%s has %d rows, want %d, as before migrating", table, got, old.counts[table])
		}
	}

	for entity, rows := range old.rows {
		q, err := st.DB.Query("SELECT rowid, id, display_id FROM " + entity)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for q.Next() {
			var rowid int64
			var id, display string
			if err := q.Scan(&rowid, &id, &display); err != nil {
				t.Fatal(err)
			}
			n++
			was, ok := rows[rowid]
			if !ok {
				t.Errorf("%s row %d is new", entity, rowid)
				continue
			}
			if parsed, err := qid.Parse(id); err != nil || parsed.Entity() != entity {
				t.Errorf("%s row %d's id %q isn't a %s qid: %v", entity, rowid, id, entity, err)
			}
			at, err := time.Parse(time.RFC3339Nano, was.at)
			if err != nil {
				t.Fatalf("%s %s's %s: %v", entity, was.id, timeColumn16[entity], err)
			}
			if want, err := qid.FromLegacy(entity, was.id, at); err != nil || id != string(want) {
				t.Errorf("%s %s's id = %q, want %q (%v)", entity, was.id, id, want, err)
			}
			if display != was.id {
				t.Errorf("%s row %d's display_id = %q, want its old id %q", entity, rowid, display, was.id)
			}
		}
		if err := q.Err(); err != nil {
			t.Fatal(err)
		}
		q.Close()
		t.Logf("after: %d %s rows, each with its qid and its old id as display_id", n, entity)
	}

	for _, c := range idColumns16 {
		var short, notQid int
		if err := st.DB.QueryRow("SELECT COUNT(*) FROM " + c.table + " WHERE length(" + c.column + ") = 8").Scan(&short); err != nil {
			t.Fatal(err)
		}
		if err := st.DB.QueryRow("SELECT COUNT(*) FROM "+c.table+" WHERE "+c.column+" IS NOT NULL AND "+c.column+" NOT GLOB ?",
			"qid::"+c.entity+":*").Scan(&notQid); err != nil {
			t.Fatal(err)
		}
		if short != 0 || notQid != 0 {
			t.Errorf("%s.%s: %d 8-character ids and %d that aren't %s qids, want none", c.table, c.column, short, notQid, c.entity)
		}
	}

	after := readPairs(t, st.DB, snapshotPanes16)
	var short int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM snapshot s, json_each(s.layout, '$.windows') w, json_each(w.value, '$.panes') p
		WHERE json_type(w.value, '$.panes') = 'array' AND length(p.value ->> 'id') = 8`).Scan(&short); err != nil || short != 0 {
		t.Errorf("snapshot pane ids of 8 characters = %d, %v; want none", short, err)
	}
	panes := 0
	for rowid, was := range old.snapshotPanes {
		var oldIDs, newIDs []string
		mustUnmarshal(t, was, &oldIDs)
		mustUnmarshal(t, after[rowid], &newIDs)
		var displays []string
		for _, id := range newIDs {
			if _, err := qid.ParseOf[qid.Pane](id); err != nil {
				t.Errorf("snapshot %s names pane %q: %v", rowid, id, err)
			}
			displays = append(displays, qid.Qid(id).DisplayID())
		}
		if !slices.Equal(displays, oldIDs) {
			t.Errorf("snapshot %s's panes' display ids = %v, want its old pane ids in order, %v", rowid, displays, oldIDs)
		}
		panes += len(newIDs)
	}
	t.Logf("after: %d snapshots naming %d panes, each a pane qid of its old id, in order", len(after), panes)

	// Each layout, its pane ids read back as display ids, is the old one.
	for rowid, layout := range readPairs(t, st.DB, "SELECT rowid, layout FROM snapshot") {
		var got, want any
		mustUnmarshal(t, layout, &got)
		mustUnmarshal(t, old.layouts[rowid], &want)
		windows, _ := got.(map[string]any)["windows"].([]any)
		for _, w := range windows {
			panes, _ := w.(map[string]any)["panes"].([]any)
			for _, p := range panes {
				pane := p.(map[string]any)
				pane["id"] = qid.Qid(pane["id"].(string)).DisplayID()
			}
		}
		g, _ := json.Marshal(got)
		w, _ := json.Marshal(want)
		if string(g) != string(w) {
			t.Errorf("snapshot %s's layout, with display ids, =\n%s\nwant as before\n%s", rowid, g, w)
		}
	}

	violations := count(t, st, "pragma_foreign_key_check")
	if violations != 0 {
		t.Errorf("foreign_key_check reports %d violations, want none", violations)
	}
	t.Logf("after: foreign_key_check reports %d violations", violations)
	wantSchema16(t, st.DB)
}

// old16 is what a database from before migration 16 holds: each table's
// count, each entity row's old id and time by rowid, and each snapshot's
// pane ids as a JSON array and its layout, by the snapshot's rowid.
type old16 struct {
	counts        map[string]int
	rows          map[string]map[int64]oldRow
	snapshotPanes map[string]string
	layouts       map[string]string
}

type oldRow struct{ id, at string }

// readOld16 reads the database at p, read-only, without migrating it.
func readOld16(t *testing.T, p string) old16 {
	t.Helper()
	db, err := sql.Open("sqlite", fileURI(p, "mode=ro"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	old := old16{counts: map[string]int{}, rows: map[string]map[int64]oldRow{}}
	for _, table := range tables16 {
		var n int
		if err := db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n); err != nil {
			t.Fatal(err)
		}
		old.counts[table] = n
	}
	for entity, column := range timeColumn16 {
		rows, err := db.Query("SELECT rowid, id, " + column + " FROM " + entity)
		if err != nil {
			t.Fatal(err)
		}
		old.rows[entity] = map[int64]oldRow{}
		for rows.Next() {
			var rowid int64
			var r oldRow
			if err := rows.Scan(&rowid, &r.id, &r.at); err != nil {
				t.Fatal(err)
			}
			old.rows[entity][rowid] = r
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		rows.Close()
	}
	old.snapshotPanes = readPairs(t, db, snapshotPanes16)
	old.layouts = readPairs(t, db, "SELECT rowid, layout FROM snapshot")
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

func mustUnmarshal(t *testing.T, s string, v any) {
	t.Helper()
	if err := json.Unmarshal([]byte(s), v); err != nil {
		t.Fatalf("%s: %v", s, err)
	}
}
