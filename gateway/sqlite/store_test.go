package sqlite

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wisp/common/qid"
)

func testPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "state", "wisp", "wisp.db")
}

func TestOpenCreatesPrivateFolderAndFile(t *testing.T) {
	p := testPath(t)
	st, err := Open(p)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	dir, err := os.Stat(filepath.Dir(p))
	if err != nil {
		t.Fatal(err)
	}
	if got := dir.Mode().Perm(); got != 0o700 {
		t.Errorf("state folder mode = %o, want 700", got)
	}
	file, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if got := file.Mode().Perm(); got != 0o600 {
		t.Errorf("database mode = %o, want 600", got)
	}
}

// The path goes into a file: URI; characters that mean something there
// are still part of the path.
func TestOpenUsesThePathAsItIs(t *testing.T) {
	for _, dir := range []string{"hash#dir", "q?mark", "pct%20dir", "a space"} {
		p := filepath.Join(t.TempDir(), dir, "wisp.db")
		st, err := Open(p)
		if err != nil {
			t.Errorf("%s: %v", dir, err)
			continue
		}
		if _, err := st.DB.Exec("INSERT INTO task (id, tmux_name, folder) VALUES ('s1', 'a', '/a')"); err != nil {
			t.Errorf("%s: %v", dir, err)
		}
		st.Close()
		if fi, err := os.Stat(p); err != nil || fi.Size() == 0 {
			t.Errorf("%s: nothing written to %s", dir, p)
		}
		entries, _ := os.ReadDir(filepath.Dir(filepath.Dir(p)))
		if len(entries) != 1 {
			t.Errorf("%s: files beside the state folder: %v", dir, entries)
		}
	}
}

func TestOpenAppliesSettings(t *testing.T) {
	st, err := Open(testPath(t))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	for pragma, want := range map[string]string{
		"journal_mode":         "wal",
		"busy_timeout":         "5000",
		"foreign_keys":         "1",
		"synchronous":          "1", // NORMAL
		"checkpoint_fullfsync": "1",
		"temp_store":           "2", // MEMORY
	} {
		var got string
		if err := st.DB.QueryRow("PRAGMA " + pragma).Scan(&got); err != nil {
			t.Fatalf("PRAGMA %s: %v", pragma, err)
		}
		if got != want {
			t.Errorf("PRAGMA %s = %q, want %q", pragma, got, want)
		}
	}
}

func TestOpenRecordsEachMigrationOnce(t *testing.T) {
	p := testPath(t)
	for i := 0; i < 2; i++ {
		st, err := Open(p)
		if err != nil {
			t.Fatalf("Open #%d: %v", i+1, err)
		}
		st.Close()
	}
	st, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	var n int
	if err := st.DB.QueryRow("SELECT COUNT(*) FROM migration").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != len(migrations) {
		t.Errorf("migrations recorded = %d, want %d", n, len(migrations))
	}
}

func TestOpenCreatesSchema(t *testing.T) {
	st, err := Open(testPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, table := range []string{"task", "worktree", "pane", "status_events", "setup_run"} {
		var name string
		err := st.DB.QueryRow("SELECT name FROM sqlite_schema WHERE type='table' AND name=?", table).Scan(&name)
		if err != nil {
			t.Errorf("table %s missing: %v", table, err)
		}
	}
}

func TestOpenRefusesDatabaseFromNewerBuild(t *testing.T) {
	p := testPath(t)
	st, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec("INSERT INTO migration (id, name, applied_at) VALUES (999, 'from-the-future', 'x')"); err != nil {
		t.Fatal(err)
	}
	st.Close()

	_, err = Open(p)
	if err == nil {
		t.Fatal("Open succeeded on a database with an unknown migration")
	}
	for _, want := range []string{"999_from-the-future", "nothing was changed"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %q", err, want)
		}
	}
}

func TestOpenRefusesMismatchedMigrationName(t *testing.T) {
	p := testPath(t)
	st, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec("UPDATE migration SET name = 'something-else' WHERE id = 1"); err != nil {
		t.Fatal(err)
	}
	st.Close()

	_, err = Open(p)
	if err == nil {
		t.Fatal("Open succeeded on a database whose history differs from this build")
	}
	if !strings.Contains(err.Error(), "1_something-else") {
		t.Errorf("error %q does not name the differing migration", err)
	}
}

func TestOpenExplainsDamagedDatabase(t *testing.T) {
	p := testPath(t)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(strings.Repeat("not a database ", 400)), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := Open(p)
	if err == nil {
		t.Fatal("Open succeeded on a damaged file")
	}
	for _, want := range []string{"damaged", "-wal", "wisp db restore"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %q", err, want)
		}
	}
}

// Damage away from the pages opening reads (here, the panes table's) is
// found by Check, with the same recovery steps.
func TestCheckExplainsDamageOpenDoesntSee(t *testing.T) {
	p := testPath(t)
	st, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec("INSERT INTO task (id, tmux_name, folder) VALUES ('s1', 'a', '/a')"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 200; i++ {
		if _, err := st.DB.Exec("INSERT INTO pane (id, task_id, title) VALUES (?, 's1', ?)", qid.NewDisplayID(), strings.Repeat("x", 500)); err != nil {
			t.Fatal(err)
		}
	}
	st.Close() // checkpoints the WAL into the file
	f, err := os.OpenFile(p, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	fi, _ := f.Stat()
	if _, err := f.WriteAt([]byte(strings.Repeat("\xff", 4096)), fi.Size()-3*4096); err != nil { // a page near the end: panes
		t.Fatal(err)
	}
	f.Close()

	st, err = Open(p)
	if err != nil {
		t.Fatalf("Open saw the damage already (the test needs damage it doesn't read): %v", err)
	}
	defer st.Close()
	err = st.Check()
	if err == nil {
		t.Fatal("Check found nothing wrong")
	}
	for _, want := range []string{"damaged", "wisp db restore"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %q", err, want)
		}
	}
}

func TestDefaultPathFollowsXDGStateHome(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", "/tmp/xdg-state")
	if got, want := DefaultPath(), "/tmp/xdg-state/wisp/wisp.db"; got != want {
		t.Errorf("DefaultPath() = %q, want %q", got, want)
	}
}

func TestStampsSortAsText(t *testing.T) {
	base := time.Date(2026, 12, 7, 13, 52, 53, 0, time.UTC)
	a := Stamp(base.Add(100 * time.Millisecond)) // .1 would print as ".1Z" in RFC3339Nano
	b := Stamp(base.Add(120 * time.Millisecond))
	if a >= b {
		t.Errorf("%s sorts after %s", a, b)
	}
	if got, err := time.Parse(time.RFC3339Nano, a); err != nil || !got.Equal(base.Add(100*time.Millisecond)) {
		t.Errorf("Stamp doesn't parse back: %v, %v", got, err)
	}
}

func TestNewerSchemaWhenAnotherBuildAddedAMigration(t *testing.T) {
	st, err := Open(testPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if st.NewerSchema() {
		t.Error("NewerSchema on a database this build wrote")
	}
	if _, err := st.DB.Exec(`INSERT INTO migration (id, name, applied_at) VALUES (999, 'from a newer ws', ?)`, Now()); err != nil {
		t.Fatal(err)
	}
	if !st.NewerSchema() {
		t.Error("NewerSchema false after a newer build migrated")
	}
}

func tableExists(st *Store, name string) bool {
	var n int
	if err := st.DB.QueryRow("SELECT COUNT(*) FROM sqlite_schema WHERE type='table' AND name=?", name).Scan(&n); err != nil {
		panic(err)
	}
	return n > 0
}

func columnExists(st *Store, table, column string) bool {
	var n int
	if err := st.DB.QueryRow("SELECT COUNT(*) FROM pragma_table_info(?) WHERE name=?", table, column).Scan(&n); err != nil {
		panic(err)
	}
	return n > 0
}

func TestMigration2RenamesSessionsAndWorkspaces(t *testing.T) {
	st, err := Open(testPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, table := range []string{"task", "worktree"} {
		if !tableExists(st, table) {
			t.Errorf("no table %s", table)
		}
	}
	for _, table := range []string{"sessions", "workspaces"} {
		if tableExists(st, table) {
			t.Errorf("table %s still there", table)
		}
	}
	if !columnExists(st, "worktree", "task_id") || !columnExists(st, "pane", "task_id") {
		t.Error("worktrees and panes should both have a task_id column")
	}
}

func TestMigration2KeepsTheRows(t *testing.T) {
	p := testPath(t)
	all := migrations
	migrations = all[:1]
	st, err := Open(p)
	if err != nil {
		migrations = all
		t.Fatal(err)
	}
	_, err1 := st.DB.Exec("INSERT INTO sessions (id, tmux_name, folder, number) VALUES ('s1', 'backend/a', '/wt/a', 7)")
	_, err2 := st.DB.Exec(`INSERT INTO workspaces (id, session_id, repo, repo_name, name, path, created_at)
		VALUES ('w1', 's1', 'github.com/x/backend', 'backend', 'a', '/wt/a', 'now')`)
	_, err3 := st.DB.Exec("INSERT INTO panes (id, session_id, title) VALUES ('p1', 's1', 't')")
	st.Close()
	migrations = all
	for _, err := range []error{err1, err2, err3} {
		if err != nil {
			t.Fatal(err)
		}
	}

	st, err = Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var tmux string
	var number int
	if err := st.DB.QueryRow("SELECT tmux_name, number FROM task WHERE id = 's1'").Scan(&tmux, &number); err != nil || tmux != "backend/a" || number != 7 {
		t.Errorf("task row = %q, %d, %v", tmux, number, err)
	}
	var taskID string
	if err := st.DB.QueryRow("SELECT task_id FROM worktree WHERE id = 'w1'").Scan(&taskID); err != nil || taskID != "s1" {
		t.Errorf("worktree task_id = %q, %v", taskID, err)
	}
	if err := st.DB.QueryRow("SELECT task_id FROM pane WHERE id = 'p1'").Scan(&taskID); err != nil || taskID != "s1" {
		t.Errorf("pane task_id = %q, %v", taskID, err)
	}
}

func indexExists(st *Store, name string) bool {
	var n int
	if err := st.DB.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name=?", name).Scan(&n); err != nil {
		panic(err)
	}
	return n > 0
}

func TestMigration6RenamesSetupRunsWorkspaceIDAndKeepsTheRows(t *testing.T) {
	p := testPath(t)
	all := migrations
	migrations = all[:5]
	st, err := Open(p)
	if err != nil {
		migrations = all
		t.Fatal(err)
	}
	_, err1 := st.DB.Exec("INSERT INTO tasks (id, tmux_name, folder, number) VALUES ('t1', 'backend/a', '/wt/a', 7)")
	_, err2 := st.DB.Exec(`INSERT INTO worktrees (id, task_id, repo, repo_name, name, path, created_at)
		VALUES ('w1', 't1', 'github.com/x/backend', 'backend', 'a', '/wt/a', 'now')`)
	_, err3 := st.DB.Exec(`INSERT INTO setup_runs (workspace_id, started_at, log_path, exit_code) VALUES ('w1', 'then', '/logs/1.log', 0), ('w1', 'now', '/logs/2.log', 1)`)
	st.Close()
	migrations = all
	for _, err := range []error{err1, err2, err3} {
		if err != nil {
			t.Fatal(err)
		}
	}

	st, err = Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if columnExists(st, "setup_run", "workspace_id") || !columnExists(st, "setup_run", "worktree_id") {
		t.Error("setup_run.workspace_id wasn't renamed to worktree_id")
	}
	if indexExists(st, "setup_runs_workspace") || !indexExists(st, "setup_runs_worktree") {
		t.Error("the setup_run index wasn't renamed to setup_runs_worktree")
	}
	var n int
	if err := st.DB.QueryRow("SELECT COUNT(*) FROM setup_run WHERE worktree_id = 'w1'").Scan(&n); err != nil || n != 2 {
		t.Errorf("setup runs of w1 = %d, %v; want both kept", n, err)
	}
	// The foreign key still follows the worktree: deleting it deletes its runs.
	if _, err := st.DB.Exec("DELETE FROM worktree WHERE id = 'w1'"); err != nil {
		t.Fatal(err)
	}
	if err := st.DB.QueryRow("SELECT COUNT(*) FROM setup_run").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("%d setup runs left after their worktree was deleted", n)
	}
}

// openAt builds a store at migration n, then restores the full list.
func openAt(t *testing.T, p string, n int) *Store {
	t.Helper()
	all := migrations
	migrations = all[:n]
	defer func() { migrations = all }()
	st, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func execAll(t *testing.T, st *Store, stmts ...string) {
	t.Helper()
	for _, q := range stmts {
		if _, err := st.DB.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

func TestMigration9GivesTablesSingularNames(t *testing.T) {
	p := testPath(t)
	st := openAt(t, p, 8)
	execAll(t, st,
		"INSERT INTO tasks (id, tmux_name, folder, number) VALUES ('t1', 'backend/a', '/wt/a', 7)",
		`INSERT INTO worktrees (id, task_id, repo, repo_name, name, path, created_at)
			VALUES ('w1', 't1', 'github.com/x/backend', 'backend', 'a', '/wt/a', 'now')`,
		"INSERT INTO panes (id, task_id, title) VALUES ('p1', 't1', 'a title')",
		"INSERT INTO events (at, kind, task, actor) VALUES ('now', 'task_created', 'a', 'user')",
		"INSERT INTO setup_runs (worktree_id, started_at, log_path) VALUES ('w1', 'now', '/logs/1.log')",
	)
	st.Close()

	st, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, table := range []string{"task", "worktree", "pane", "event", "setup_run", "migration"} {
		if !tableExists(st, table) {
			t.Errorf("no table %s", table)
		}
	}
	for _, table := range []string{"tasks", "worktrees", "panes", "events", "setup_runs"} {
		if tableExists(st, table) {
			t.Errorf("table %s still there", table)
		}
	}
	for table, want := range map[string]int{"task": 1, "worktree": 1, "pane": 1, "event": 1, "setup_run": 1} {
		var n int
		if err := st.DB.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n); err != nil || n != want {
			t.Errorf("rows in %s = %d, %v; want %d", table, n, err, want)
		}
	}
	rows, err := st.DB.Query("PRAGMA foreign_key_check")
	if err != nil {
		t.Fatal(err)
	}
	if rows.Next() {
		t.Error("foreign_key_check reports a violation after the rename")
	}
	if err := rows.Err(); err != nil {
		t.Error(err)
	}
	rows.Close()
	for _, table := range []string{"worktree", "pane"} {
		var parent string
		if err := st.DB.QueryRow("SELECT \"table\" FROM pragma_foreign_key_list(?) WHERE \"from\" = 'task_id'", table).Scan(&parent); err != nil || parent != "task" {
			t.Errorf("%s.task_id references %q, %v; want task", table, parent, err)
		}
	}
	var parent string
	if err := st.DB.QueryRow(`SELECT "table" FROM pragma_foreign_key_list('setup_run') WHERE "from" = 'worktree_id'`).Scan(&parent); err != nil || parent != "worktree" {
		t.Errorf("setup_run.worktree_id references %q, %v; want worktree", parent, err)
	}
}

func TestOpenMovesTheRunnersTable(t *testing.T) {
	p := testPath(t)
	st := openAt(t, p, 8)
	execAll(t, st, "ALTER TABLE migration RENAME TO migrations")
	st.Close()

	st, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if !tableExists(st, "migration") {
		t.Error("the runner's table should be called migration")
	}
	var n int
	if err := st.DB.QueryRow("SELECT COUNT(*) FROM migration").Scan(&n); err != nil || n != len(migrations) {
		t.Errorf("history rows = %d, %v; want %d, with the old ones kept", n, err, len(migrations))
	}
}

// oldRunner is f4837a8's migrate and checkHistory, as an older wisp ran them
// on open: it creates migrations if missing, then refuses unknown history.
func oldRunner(st *Store, known map[int]string) error {
	if _, err := st.DB.Exec(`CREATE TABLE IF NOT EXISTS migrations (
		id         INTEGER PRIMARY KEY,
		name       TEXT NOT NULL,
		applied_at TEXT NOT NULL
	)`); err != nil {
		return err
	}
	rows, err := st.DB.Query("SELECT id, name FROM migrations ORDER BY id")
	if err != nil {
		return err
	}
	defer rows.Close()
	var problems []string
	for rows.Next() {
		var id int
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return err
		}
		if _, ok := known[id]; !ok {
			problems = append(problems, fmt.Sprintf("%d_%s (unknown to this build)", id, name))
		}
	}
	if len(problems) > 0 {
		return fmt.Errorf("written by a different wisp build: %s; nothing was changed", strings.Join(problems, ", "))
	}
	return nil
}

func TestOldBinaryRefusesAMigratedDatabase(t *testing.T) {
	st, err := Open(testPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	known := map[int]string{}
	for _, m := range migrations[:8] {
		known[m.id] = m.name
	}
	err = oldRunner(st, known)
	if err == nil || !strings.Contains(err.Error(), "unknown to this build") || !strings.Contains(err.Error(), "nothing was changed") {
		t.Fatalf("old runner = %v, want a refusal naming an unknown migration", err)
	}
	var latest int
	if err := st.DB.QueryRow("SELECT MAX(id) FROM migrations").Scan(&latest); err != nil || latest != 999 {
		t.Errorf("an old picker's newer-schema check reads %d, %v; want 999", latest, err)
	}
	var n int
	if err := st.DB.QueryRow("SELECT COUNT(*) FROM migration").Scan(&n); err != nil || n != len(migrations) {
		t.Errorf("history rows = %d, %v; want %d", n, err, len(migrations))
	}
}

func TestOpenIgnoresMigrationsWhenMigrationExists(t *testing.T) {
	p := testPath(t)
	st, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	st, err = Open(p)
	if err != nil {
		t.Fatalf("reopening with both tables: %v", err)
	}
	defer st.Close()
	if !tableExists(st, "migrations") || !tableExists(st, "migration") {
		t.Error("both runner tables should still exist")
	}
	var n int
	if err := st.DB.QueryRow("SELECT COUNT(*) FROM migration").Scan(&n); err != nil || n != len(migrations) {
		t.Errorf("history rows = %d, %v; want %d", n, err, len(migrations))
	}
}
