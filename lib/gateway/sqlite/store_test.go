package sqlite

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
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
		if _, err := st.DB.Exec("INSERT INTO task (id, display_id, name, folder, created_at) VALUES ('qid::task:01a25518-857b-77ed-8d33-7757ed0d3377', 'k7wq2m3x', 'a', '/a', 'now')"); err != nil {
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
	for _, table := range []string{"task", "worktree", "pane", "event", "setup_run", "agent", "conversation", "status", "status_history"} {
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
	// wispd holds the database and would make an empty one in its place,
	// so the steps stop it first and install it again last.
	at := -1
	for _, step := range []string{"wisp daemon uninstall", "out of the folder", "wisp db restore", "wisp install-hooks"} {
		i := strings.Index(err.Error(), step)
		if i <= at {
			t.Errorf("error %q doesn't name %q after the step before it", err, step)
		}
		at = max(i, at)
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
	if _, err := st.DB.Exec("INSERT INTO session (id, key, tmux_name) VALUES ('s1', 's1', 'a')"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 200; i++ {
		id := qid.NewOf[qid.Pane](time.Now())
		if _, err := st.DB.Exec("INSERT INTO pane (id, display_id, session_id, window, created_at) VALUES (?, ?, 's1', ?, 'now')",
			id, id.DisplayID(), strings.Repeat("x", 500)); err != nil {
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
	// A statement that runs into the damage is a bare SQLite error, which
	// Explain turns into the steps.
	_, qerr := st.DB.Exec("UPDATE pane SET window = 'y'")
	if qerr == nil {
		t.Fatal("a read of the damaged pages found nothing wrong")
	}
	if strings.Contains(qerr.Error(), "wisp db restore") {
		t.Fatalf("the read's own error already has the steps: %v", qerr)
	}
	explained := st.Explain(fmt.Errorf("failed to list tasks: %w", qerr))
	err = st.Check()
	if err == nil {
		t.Fatal("Check found nothing wrong")
	}
	for _, e := range []error{err, explained} {
		for _, want := range []string{"damaged", "wisp db restore"} {
			if !strings.Contains(e.Error(), want) {
				t.Errorf("error %q does not mention %q", e, want)
			}
		}
	}
	if other := errors.New("no such table"); st.Explain(other) != other || st.Explain(nil) != nil {
		t.Error("Explain changed an error that isn't damage")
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
	// Stop at 9, where the tables took the names the checks use: migration
	// 13 rebuilds pane without task_id.
	st, err := openAtPath(testPath(t), 9)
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

	// Stop at 9: migrations 12 and 13 move the number and the pane's task.
	st, err = openAtPath(p, 9)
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

	// Stop at 15: migration 16 refuses ids like these.
	st, err = openAtPath(p, 15)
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
	execAll(t, st, "DELETE FROM task_member WHERE worktree_id = 'w1'", "DELETE FROM worktree WHERE id = 'w1'")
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

	// Stop at 9: migration 13 rebuilds pane without task_id.
	st, err := openAtPath(p, 9)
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

func TestMigration10SplitsPanes(t *testing.T) {
	p := testPath(t)
	st := openAt(t, p, 9)
	execAll(t, st,
		"INSERT INTO task (id, tmux_name, folder) VALUES ('t1', 'backend/a', '/wt/a')",
		`INSERT INTO pane (id, task_id, tmux_pane, agent, status, reason, status_since, seen,
			title, title_pending, title_set, title_goal, recap, recap_at, last_prompt, last_reply,
			agent_session_id, transcript_path, resume_command, resume_cwd, owner_pid, owner_started, restore_state)
			VALUES ('live', 't1', '%1', 'claude', 'done', 'finished', '2026-12-09T10:05:00.000000000Z', 0,
			'a name', 'pending name', 'set name', 'the goal', 'a recap', '2026-12-09T10:06:00.000000000Z', 'hi', 'hello',
			's1', '/t/s1.jsonl', '["claude","--resume","s1"]', '/wt/a', 42, 'Tue Dec  9 10:00:00 2026', NULL)`,
		`INSERT INTO pane (id, task_id, tmux_pane, agent, resume_command, resume_cwd, restore_state)
			VALUES ('stopped', 't1', NULL, 'claude', '["claude","--resume","s2"]', '/wt/a', 'tried')`,
		"INSERT INTO pane (id, task_id, tmux_pane, agent, status, status_since) VALUES ('setup', 't1', '%2', 'setup', 'working', '2026-12-09T10:00:00.000000000Z')",
		"INSERT INTO pane (id, task_id, tmux_pane, agent) VALUES ('shell', 't1', '%3', NULL)",
		`INSERT INTO status_events (pane_id, at, from_status, to_status, reason, source, task) VALUES
			('live', '2026-12-09T10:00:00.000000000Z', NULL, 'working', NULL, 'hook', 'backend/a'),
			('live', '2026-12-09T10:05:00.000000000Z', 'working', 'done', 'finished', 'hook', 'backend/a'),
			('gone', '2026-12-08T09:00:00.000000000Z', 'working', 'idle', NULL, 'check', 'backend/old')`,
	)
	st.Close()

	// Stop at 15: migration 16 refuses ids like these.
	st, err := openAtPath(p, 15)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	type agentRow struct {
		id, taskID, paneID, harness, startedAt string
		resume, cwd, restore, ended            *string
		ownerPID                               *int
		ownerStarted                           *string
	}
	rows, err := st.DB.Query(`SELECT id, task_id, pane_id, harness, started_at, resume_command, resume_cwd,
		restore_state, ended_at, owner_pid, owner_started FROM agent ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	agents := map[string]agentRow{}
	for rows.Next() {
		var a agentRow
		if err := rows.Scan(&a.id, &a.taskID, &a.paneID, &a.harness, &a.startedAt, &a.resume, &a.cwd,
			&a.restore, &a.ended, &a.ownerPID, &a.ownerStarted); err != nil {
			t.Fatal(err)
		}
		agents[a.id] = a
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	if len(agents) != 2 {
		t.Fatalf("agents = %v; want live and stopped", agents)
	}
	live, stopped := agents["live"], agents["stopped"]
	if live.paneID != "live" || live.taskID != "t1" || live.harness != "claude" {
		t.Errorf("live agent = %+v", live)
	}
	if live.startedAt != "2026-12-09T10:00:00.000000000Z" {
		t.Errorf("live agent started_at = %q; want its pane's first status event", live.startedAt)
	}
	if live.ended != nil {
		t.Errorf("live agent ended_at = %q; want NULL", *live.ended)
	}
	if live.resume == nil || *live.resume != `["claude","--resume","s1"]` || live.cwd == nil || *live.cwd != "/wt/a" ||
		live.ownerPID == nil || *live.ownerPID != 42 || live.ownerStarted == nil || live.restore != nil {
		t.Errorf("live agent's resume columns weren't copied: %+v", live)
	}
	if stopped.paneID != "stopped" || stopped.ended == nil || *stopped.ended == "" {
		t.Errorf("stopped agent = %+v; want ended_at set", stopped)
	}
	if stopped.resume == nil || *stopped.resume != `["claude","--resume","s2"]` || stopped.restore == nil || *stopped.restore != "tried" {
		t.Errorf("stopped agent lost its resume record: %+v", stopped)
	}
	if len(stopped.startedAt) != len("2026-12-09T10:00:00.000000000Z") || !strings.HasSuffix(stopped.startedAt, "Z") {
		t.Errorf("stopped agent started_at = %q; want the migration's time, stored like Stamp", stopped.startedAt)
	}
	if stopped.ended != nil && *stopped.ended < stopped.startedAt {
		t.Errorf("stopped agent ended %q before it started %q", *stopped.ended, stopped.startedAt)
	}

	var n int
	if err := st.DB.QueryRow("SELECT COUNT(*) FROM conversation").Scan(&n); err != nil || n != 1 {
		t.Errorf("conversations = %d, %v; want 1", n, err)
	}
	var agentID, session, transcript, name, pending, set, goal, prompt, reply, recap, recapAt, started string
	if err := st.DB.QueryRow(`SELECT agent_id, session_id, transcript_path, name, name_pending, name_set,
		name_checked_goal, last_prompt, last_reply, recap, recap_at, started_at FROM conversation`).Scan(
		&agentID, &session, &transcript, &name, &pending, &set, &goal, &prompt, &reply, &recap, &recapAt, &started); err != nil {
		t.Fatal(err)
	}
	if agentID != "live" || session != "s1" || transcript != "/t/s1.jsonl" || name != "a name" || pending != "pending name" ||
		set != "set name" || goal != "the goal" || prompt != "hi" || reply != "hello" || recap != "a recap" ||
		recapAt != "2026-12-09T10:06:00.000000000Z" || started != live.startedAt {
		t.Errorf("conversation = %q %q %q %q %q %q %q %q %q %q %q %q", agentID, session, transcript, name, pending, set,
			goal, prompt, reply, recap, recapAt, started)
	}

	if err := st.DB.QueryRow("SELECT COUNT(*) FROM status").Scan(&n); err != nil || n != 1 {
		t.Errorf("statuses = %d, %v; want 1", n, err)
	}
	var status, reason, since string
	var seen int
	if err := st.DB.QueryRow("SELECT status, reason, since, seen FROM status WHERE agent_id = 'live'").Scan(&status, &reason, &since, &seen); err != nil {
		t.Fatal(err)
	}
	if status != "done" || reason != "finished" || since != "2026-12-09T10:05:00.000000000Z" || seen != 0 {
		t.Errorf("live status = %q %q %q seen=%d; want done, unseen", status, reason, since, seen)
	}
	if err := st.DB.QueryRow("SELECT COUNT(*) FROM status WHERE setup_run_id IS NOT NULL").Scan(&n); err != nil || n != 0 {
		t.Errorf("setup run statuses = %d, %v; want none copied", n, err)
	}

	if err := st.DB.QueryRow("SELECT COUNT(*) FROM status_history").Scan(&n); err != nil || n != 3 {
		t.Errorf("history rows = %d, %v; want 3", n, err)
	}
	if err := st.DB.QueryRow("SELECT COUNT(*) FROM status_history WHERE agent_id = 'live' AND pane_id = 'live' AND origin = 'hook' AND task = 'backend/a'").Scan(&n); err != nil || n != 2 {
		t.Errorf("live agent's history rows = %d, %v; want 2", n, err)
	}
	var orphanAgent *string
	var orphanPane, origin, to string
	if err := st.DB.QueryRow("SELECT agent_id, pane_id, origin, to_status FROM status_history WHERE task = 'backend/old'").Scan(&orphanAgent, &orphanPane, &origin, &to); err != nil {
		t.Fatal(err)
	}
	if orphanAgent != nil || orphanPane != "gone" || origin != "check" || to != "idle" {
		t.Errorf("orphan history row = %v %q %q %q; want no agent, pane gone, from check", orphanAgent, orphanPane, origin, to)
	}

	fk, err := st.DB.Query("PRAGMA foreign_key_check")
	if err != nil {
		t.Fatal(err)
	}
	if fk.Next() {
		t.Error("foreign_key_check reports a violation after the copy")
	}
	fk.Close()
}

// count is the number of rows in table.
func count(t *testing.T, st *Store, table string) int {
	t.Helper()
	var n int
	if err := st.DB.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n); err != nil {
		t.Fatalf("counting %s: %v", table, err)
	}
	return n
}

func TestMigration11LeavesPanesWithItsOwnColumns(t *testing.T) {
	p := testPath(t)
	st := openAt(t, p, 10)
	execAll(t, st,
		"INSERT INTO task (id, tmux_name, folder) VALUES ('t1', 'backend/a', '/wt/a')",
		`INSERT INTO worktree (id, task_id, repo, repo_name, name, path, created_at)
			VALUES ('w1', 't1', 'github.com/x/backend', 'backend', 'a', '/wt/a', 'now')`,
		// Inserted out of id order: the picker lists panes by rowid.
		`INSERT INTO pane (id, task_id, tmux_pane, window, agent, status, status_since, title, agent_session_id, resume_command)
			VALUES ('zlive', 't1', '%1', '@1', 'claude', 'working', '2026-12-09T10:00:00.000000000Z', 'a name', 's1', '["claude"]')`,
		"INSERT INTO pane (id, task_id, tmux_pane, window, agent) VALUES ('stopped', 't1', NULL, '@1', 'claude')",
		"INSERT INTO pane (id, task_id, tmux_pane, window, agent) VALUES ('asetup', 't1', '%2', '@2', 'setup')",
		"INSERT INTO pane (id, task_id, tmux_pane, window, agent) VALUES ('old', 't1', NULL, '@2', 'setup')",
		`INSERT INTO agent (id, task_id, pane_id, harness, started_at) VALUES
			('zlive', 't1', 'zlive', 'claude', '2026-12-09T10:00:00.000000000Z'),
			('stopped', 't1', 'stopped', 'claude', '2026-12-09T09:00:00.000000000Z')`,
		`INSERT INTO conversation (agent_id, session_id, name, started_at)
			VALUES ('zlive', 's1', 'a name', '2026-12-09T10:00:00.000000000Z')`,
		`INSERT INTO status (agent_id, status, since) VALUES ('zlive', 'working', '2026-12-09T10:00:00.000000000Z')`,
		// Run 1 ran in old, then its retry window asetup; run 2 only in asetup;
		// run 3 has no history.
		`INSERT INTO setup_run (id, worktree_id, started_at, log_path) VALUES
			(1, 'w1', '2026-12-09T08:00:00.000000000Z', '/l/1'),
			(2, 'w1', '2026-12-09T08:30:00.000000000Z', '/l/2'),
			(3, 'w1', '2026-12-09T08:40:00.000000000Z', '/l/3')`,
		`INSERT INTO status (setup_run_id, status, since) VALUES (2, 'needs_you', '2026-12-09T08:31:00.000000000Z')`,
		`INSERT INTO status_history (id, agent_id, setup_run_id, pane_id, task, at, to_status, origin) VALUES
			(10, NULL, 1, 'asetup', 'backend/a', '2026-12-09T08:20:00.000000000Z', 'working', 'setup'),
			(11, NULL, 1, 'old', 'backend/a', '2026-12-09T08:10:00.000000000Z', 'working', 'setup'),
			(12, NULL, 2, 'old', 'backend/a', '2026-12-09T08:31:00.000000000Z', 'working', 'setup'),
			(13, NULL, 2, 'asetup', 'backend/a', '2026-12-09T08:31:00.000000000Z', 'needs_you', 'setup'),
			(14, 'zlive', NULL, 'zlive', 'backend/a', '2026-12-09T10:00:00.000000000Z', 'working', 'hook')`,
		`INSERT INTO status_events (pane_id, at, to_status, source, task)
			VALUES ('zlive', '2026-12-09T10:00:00.000000000Z', 'working', 'hook', 'backend/a')`,
	)
	before := map[string]int{}
	for _, table := range []string{"task", "worktree", "pane", "agent", "conversation", "status", "status_history", "setup_run"} {
		before[table] = count(t, st, table)
	}
	st.Close()

	// Stop at 11: migration 12 adds pane columns of its own.
	st, err := openAtPath(p, 11)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	rows, err := st.DB.Query("SELECT name FROM pragma_table_info('pane') ORDER BY cid")
	if err != nil {
		t.Fatal(err)
	}
	var cols []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			t.Fatal(err)
		}
		cols = append(cols, c)
	}
	rows.Close()
	if strings.Join(cols, ",") != "id,task_id,tmux_pane,window" {
		t.Errorf("pane's columns = %v, want id, task_id, tmux_pane, window", cols)
	}
	if tableExists(st, "status_events") {
		t.Error("status_events still there")
	}
	for table, want := range before {
		if got := count(t, st, table); got != want {
			t.Errorf("rows in %s = %d, want %d as before migration 11", table, got, want)
		}
	}

	// Dropping the old pane table deleted nothing through foreign keys: the
	// agents keep their panes.
	var n int
	if err := st.DB.QueryRow("SELECT COUNT(*) FROM agent WHERE pane_id = id").Scan(&n); err != nil || n != 2 {
		t.Errorf("agents still in their pane = %d, %v; want 2", n, err)
	}
	var order []string
	prow, err := st.DB.Query("SELECT id || ' ' || COALESCE(tmux_pane, '-') || ' ' || window FROM pane ORDER BY rowid")
	if err != nil {
		t.Fatal(err)
	}
	for prow.Next() {
		var s string
		if err := prow.Scan(&s); err != nil {
			t.Fatal(err)
		}
		order = append(order, s)
	}
	prow.Close()
	if got := strings.Join(order, ", "); got != "zlive %1 @1, stopped - @1, asetup %2 @2, old - @2" {
		t.Errorf("panes by rowid = %s; want them kept in their order", got)
	}
	var parent, onDelete string
	if err := st.DB.QueryRow(`SELECT "table", on_delete FROM pragma_foreign_key_list('pane') WHERE "from" = 'task_id'`).Scan(&parent, &onDelete); err != nil ||
		parent != "task" || onDelete != "CASCADE" {
		t.Errorf("pane.task_id references %q on delete %q, %v; want task, CASCADE", parent, onDelete, err)
	}
	if err := st.DB.QueryRow(`SELECT "table" FROM pragma_foreign_key_list('agent') WHERE "from" = 'pane_id'`).Scan(&parent); err != nil || parent != "pane" {
		t.Errorf("agent.pane_id references %q, %v; want pane", parent, err)
	}
	for _, index := range []string{"panes_task", "status_history_pane", "agent_pane", "conversation_session"} {
		if !indexExists(st, index) {
			t.Errorf("no index %s", index)
		}
	}

	// Each setup run records the pane of its newest history row; on the same
	// time, the later row's.
	for run, want := range map[int]string{1: "asetup", 2: "asetup", 3: ""} {
		var pane string
		if err := st.DB.QueryRow("SELECT COALESCE(pane_id, '') FROM setup_run WHERE id = ?", run).Scan(&pane); err != nil || pane != want {
			t.Errorf("setup run %d's pane = %q, %v; want %q", run, pane, err, want)
		}
	}

	fk, err := st.DB.Query("PRAGMA foreign_key_check")
	if err != nil {
		t.Fatal(err)
	}
	if fk.Next() {
		t.Error("foreign_key_check reports a violation after migration 11")
	}
	fk.Close()

	// A pane deleted on its own leaves its agent with no pane.
	execAll(t, st, "DELETE FROM pane WHERE id = 'zlive'")
	var paneID *string
	if err := st.DB.QueryRow("SELECT pane_id FROM agent WHERE id = 'zlive'").Scan(&paneID); err != nil || paneID != nil {
		t.Errorf("the deleted pane's agent has pane %v, %v; want none", paneID, err)
	}

	// The task still takes its panes with it.
	execAll(t, st, "DELETE FROM worktree WHERE id = 'w1'", "DELETE FROM task WHERE id = 't1'")
	if got := count(t, st, "pane"); got != 0 {
		t.Errorf("%d panes left after their task was deleted", got)
	}
}

// A migration that would leave a reference broken is refused, and the
// connections it ran on check foreign keys again.
func TestAMigrationThatBreaksAReferenceIsRefused(t *testing.T) {
	p := testPath(t)
	st, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	execAll(t, st,
		"INSERT INTO task (id, display_id, name, folder, created_at) VALUES ('qid::task:01a25518-857b-77ed-8d33-7757ed0d3377', 'k7wq2m3x', 'backend/a', '/wt/a', 'now')",
		"INSERT INTO agent (id, display_id, task_id, harness, started_at) VALUES ('qid::agent:01a2554f-7380-7fff-bfff-ffffffffffff', '77777777', 'qid::task:01a25518-857b-77ed-8d33-7757ed0d3377', 'claude', 'now')")
	st.Close()

	all := migrations
	migrations = append(append([]migration{}, all...), migration{len(all) + 1, "breaks-a-reference", "DELETE FROM task"})
	_, err = Open(p)
	migrations = all
	if err == nil || !strings.Contains(err.Error(), "of agent referring to a missing task row") {
		t.Fatalf("Open = %v, want the broken reference refused", err)
	}

	st, err = Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if got := count(t, st, "task"); got != 1 {
		t.Errorf("tasks = %d, want the refused migration's delete undone", got)
	}
	conn, err := st.DB.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var on int
	if err := conn.QueryRowContext(t.Context(), "PRAGMA foreign_keys").Scan(&on); err != nil || on != 1 {
		t.Errorf("foreign_keys on the migrations' connection = %d, %v; want 1", on, err)
	}
}

// An agent's start is no later than the status it holds, so ending it at
// that status's time ends it.
func TestMigration10StartsAnAgentNoLaterThanItsStatus(t *testing.T) {
	p := testPath(t)
	st := openAt(t, p, 9)
	execAll(t, st,
		"INSERT INTO task (id, tmux_name, folder) VALUES ('t1', 'backend/a', '/wt/a')",
		`INSERT INTO pane (id, task_id, tmux_pane, agent, status, status_since)
			VALUES ('quiet', 't1', '%1', 'claude', 'idle', '2026-12-01T09:00:00.000000000Z')`,
		`INSERT INTO pane (id, task_id, tmux_pane, agent, status, status_since)
			VALUES ('early', 't1', '%2', 'claude', 'idle', '2026-12-01T08:00:00.000000000Z')`,
		`INSERT INTO status_events (pane_id, at, to_status, source, task)
			VALUES ('early', '2026-12-02T10:00:00.000000000Z', 'idle', 'hook', 'backend/a')`,
	)
	st.Close()

	// Stop at 15: migration 16 refuses ids like these.
	st, err := openAtPath(p, 15)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for id, want := range map[string]string{"quiet": "2026-12-01T09:00:00.000000000Z", "early": "2026-12-01T08:00:00.000000000Z"} {
		var started string
		if err := st.DB.QueryRow("SELECT started_at FROM agent WHERE id = ?", id).Scan(&started); err != nil || started != want {
			t.Errorf("agent %s started_at = %q, %v; want its status's since, %s", id, started, err, want)
		}
	}
}

// An older wisp may create an empty migrations table while migration 9
// runs; migration 9 replaces it with the tripwire.
func TestMigration9ReplacesAStrayMigrationsTable(t *testing.T) {
	p := testPath(t)
	st := openAt(t, p, 8)
	execAll(t, st, `CREATE TABLE migrations (id INTEGER PRIMARY KEY, name TEXT NOT NULL, applied_at TEXT NOT NULL)`)
	st.Close()

	st, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var n, latest int
	if err := st.DB.QueryRow("SELECT COUNT(*), MAX(id) FROM migrations").Scan(&n, &latest); err != nil || n != 9 || latest != 999 {
		t.Errorf("the tripwire holds %d rows up to %d, %v; want the 8 old ones and 999", n, latest, err)
	}
}

// The runner's table is renamed in the same transaction as the first
// migration: when that migration fails, an older wisp still finds its
// history under the old name.
func TestAFailedMigration9LeavesTheOldRunnerTable(t *testing.T) {
	p := testPath(t)
	st := openAt(t, p, 8)
	execAll(t, st, "ALTER TABLE migration RENAME TO migrations")
	st.Close()

	all := migrations
	migrations = append(append([]migration{}, all[:8]...), migration{9, all[8].name, "SELECT * FROM no_such_table"})
	_, err := Open(p)
	migrations = all
	if err == nil {
		t.Fatal("Open succeeded with a failing migration 9")
	}

	db, err := sql.Open("sqlite", dsn(p))
	if err != nil {
		t.Fatal(err)
	}
	old := &Store{DB: db, Path: p}
	defer old.Close()
	if tableExists(old, "migration") {
		t.Error("the runner's table was renamed though migration 9 failed")
	}
	known := map[int]string{}
	for _, m := range all[:8] {
		known[m.id] = m.name
	}
	if err := oldRunner(old, known); err != nil {
		t.Errorf("an older wisp refuses the database: %v", err)
	}
	if got := count(t, old, "migrations"); got != 8 {
		t.Errorf("the older wisp's history holds %d rows, want 8", got)
	}
}

// A reference already broken before a migration isn't the migration's: it
// runs, and a reference it breaks is still refused.
func TestAMigrationIsNotBlamedForAnOlderBrokenReference(t *testing.T) {
	p := testPath(t)
	st, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := st.DB.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		"PRAGMA foreign_keys = OFF",
		"INSERT INTO agent (id, display_id, task_id, harness, started_at) VALUES ('qid::agent:01a25518-857b-7000-8000-000000000000', 'aaaaaaaa', 'no-such-task', 'claude', 'now')",
		"PRAGMA foreign_keys = ON",
	} {
		if _, err := conn.ExecContext(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	conn.Close()
	execAll(t, st,
		"INSERT INTO task (id, display_id, name, folder, created_at) VALUES ('qid::task:01a25518-857b-77ed-8d33-7757ed0d3377', 'k7wq2m3x', 'backend/a', '/wt/a', 'now')",
		"INSERT INTO agent (id, display_id, task_id, harness, started_at) VALUES ('qid::agent:01a2554f-7380-7fff-bfff-ffffffffffff', '77777777', 'qid::task:01a25518-857b-77ed-8d33-7757ed0d3377', 'claude', 'now')")
	st.Close()

	all := migrations
	harmless := migration{len(all) + 1, "harmless", "CREATE TABLE harmless (id INTEGER)"}
	migrations = append(append([]migration{}, all...), harmless)
	st, err = Open(p)
	migrations = all
	if err != nil {
		t.Fatalf("Open = %v, want the migration to run beside the older broken reference", err)
	}
	st.Close()

	breaks := migration{len(all) + 2, "breaks-a-reference", "DELETE FROM task"}
	migrations = append(append([]migration{}, all...), harmless, breaks)
	_, err = Open(p)
	migrations = all
	if err == nil || !strings.Contains(err.Error(), "of agent referring to a missing task row") ||
		!strings.Contains(err.Error(), "already had 1 broken reference") {
		t.Fatalf("Open = %v, want the new broken reference refused, and the older one told apart", err)
	}
}

// columnsOf lists table's columns in order.
func columnsOf(t *testing.T, st *Store, table string) []string {
	t.Helper()
	rows, err := st.DB.Query("SELECT name FROM pragma_table_info(?) ORDER BY cid", table)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var cols []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			t.Fatal(err)
		}
		cols = append(cols, c)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return cols
}

func TestMigration12CopiesSessionsSnapshotsAndPortBlocks(t *testing.T) {
	p := testPath(t)
	st := openAt(t, p, 11)
	// The layout has spacing and characters a JSON round trip would change:
	// it must be copied as it is.
	layout := `{"windows": [ {"name":"é é","layout":"b25d,80x24,0,0,1"} ],  "x":1.50}`
	execAll(t, st,
		fmt.Sprintf(`INSERT INTO task (id, tmux_name, folder, is_task, number, stopped, last_window, snapshot, snapshot_at)
			VALUES ('a', 'cache-tab', '/t/a', 1, 3, 1, '@2', '%s', '2026-12-09T10:00:00.000000000Z')`, layout),
		"INSERT INTO task (id, tmux_name, folder) VALUES ('b', 'backend/b', '/wt/b')",
		"INSERT INTO pane (id, task_id, tmux_pane, window) VALUES ('p1', 'a', NULL, '@1'), ('p2', 'a', NULL, '@2'), ('p3', 'b', '%3', '@1')",
	)
	taskCols := columnsOf(t, st, "task")
	st.Close()

	// Stop at 12: migration 13 drops the columns this compares with.
	st, err := openAtPath(p, 12)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	type session struct {
		id, key, tmuxName string
		stopped           int
		lastWindow        sql.NullString
	}
	rows, err := st.DB.Query("SELECT id, key, tmux_name, stopped, last_window FROM session ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	var sessions []session
	for rows.Next() {
		var s session
		if err := rows.Scan(&s.id, &s.key, &s.tmuxName, &s.stopped, &s.lastWindow); err != nil {
			t.Fatal(err)
		}
		sessions = append(sessions, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	want := []session{
		{"a", "a", "cache-tab", 1, sql.NullString{String: "@2", Valid: true}},
		{"b", "b", "backend/b", 0, sql.NullString{}},
	}
	if fmt.Sprint(sessions) != fmt.Sprint(want) {
		t.Errorf("sessions = %v, want %v", sessions, want)
	}

	if got := count(t, st, "snapshot"); got != 1 {
		t.Errorf("snapshots = %d, want 1", got)
	}
	var gotLayout, takenAt string
	if err := st.DB.QueryRow("SELECT layout, taken_at FROM snapshot WHERE session_id = 'a'").Scan(&gotLayout, &takenAt); err != nil {
		t.Fatal(err)
	}
	if gotLayout != layout {
		t.Errorf("snapshot layout = %q, want %q", gotLayout, layout)
	}
	var same int
	if err := st.DB.QueryRow("SELECT s.layout = t.snapshot FROM snapshot s JOIN task t ON t.id = s.session_id").Scan(&same); err != nil || same != 1 {
		t.Errorf("layout equals task.snapshot = %d, %v; want byte for byte", same, err)
	}
	if takenAt != "2026-12-09T10:00:00.000000000Z" {
		t.Errorf("snapshot taken_at = %q, want the task's snapshot_at", takenAt)
	}

	var blockTask, assignedAt string
	var number int
	if err := st.DB.QueryRow("SELECT task_id, number, assigned_at FROM port_block").Scan(&blockTask, &number, &assignedAt); err != nil {
		t.Fatal(err)
	}
	if blockTask != "a" || number != 3 || assignedAt == "" {
		t.Errorf("port block = (%s, %d, %q), want (a, 3) with a time", blockTask, number, assignedAt)
	}
	if got := count(t, st, "port_block"); got != 1 {
		t.Errorf("port blocks = %d, want 1", got)
	}

	var mismatched, undated int
	if err := st.DB.QueryRow(`SELECT COALESCE(SUM(session_id IS NOT task_id), 0), COALESCE(SUM(created_at IS NULL), 0) FROM pane`).Scan(&mismatched, &undated); err != nil {
		t.Fatal(err)
	}
	if mismatched != 0 || undated != 0 {
		t.Errorf("panes whose session isn't their task = %d, with no created_at = %d; want 0, 0", mismatched, undated)
	}
	if !indexExists(st, "pane_session") {
		t.Error("no index pane_session")
	}

	if got := columnsOf(t, st, "task"); strings.Join(got, ",") != strings.Join(taskCols, ",") {
		t.Errorf("task's columns = %v, want them kept: %v", got, taskCols)
	}
	noViolations(t, st)

	// A session takes its snapshot with it.
	execAll(t, st, "DELETE FROM session WHERE id = 'a'")
	if got := count(t, st, "snapshot"); got != 0 {
		t.Errorf("%d snapshots left after their session was deleted", got)
	}
}

func TestMigration12DatesASnapshotWithoutATimeByTheMigration(t *testing.T) {
	p := testPath(t)
	st := openAt(t, p, 11)
	execAll(t, st, `INSERT INTO task (id, tmux_name, folder, snapshot) VALUES ('a', 'backend/a', '/wt/a', '{}')`)
	st.Close()

	before := time.Now()
	// Stop at 15: migration 16 refuses ids like these.
	st, err := openAtPath(p, 15)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	after := time.Now()
	var takenAt string
	if err := st.DB.QueryRow("SELECT taken_at FROM snapshot WHERE session_id = 'a'").Scan(&takenAt); err != nil {
		t.Fatal(err)
	}
	at, err := time.Parse(time.RFC3339Nano, takenAt)
	if err != nil || len(takenAt) != len(Stamp(before)) {
		t.Fatalf("taken_at = %q, want a time written as Stamp writes it (%v)", takenAt, err)
	}
	// SQLite's clock counts milliseconds.
	if at.Before(before.Add(-time.Second)) || at.After(after.Add(time.Second)) {
		t.Errorf("taken_at = %s, want the migration's time, between %s and %s", takenAt, Stamp(before), Stamp(after))
	}
}

func TestSessionKeyAndTmuxNameAreUnique(t *testing.T) {
	st, err := Open(testPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	execAll(t, st, "INSERT INTO session (id, key, tmux_name) VALUES ('s1', 'k1', 'n1')")
	if _, err := st.DB.Exec("INSERT INTO session (id, key, tmux_name) VALUES ('s2', 'k1', 'n2')"); err == nil {
		t.Error("a second session with the same key was inserted")
	}
	if _, err := st.DB.Exec("INSERT INTO session (id, key, tmux_name) VALUES ('s3', 'k3', 'n1')"); err == nil {
		t.Error("a second session with the same tmux name was inserted")
	}
}

func TestPortBlockNumbersAreUnique(t *testing.T) {
	st, err := Open(testPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	execAll(t, st, "INSERT INTO port_block (task_id, number, assigned_at) VALUES ('t1', 3, 'now')")
	if _, err := st.DB.Exec("INSERT INTO port_block (task_id, number, assigned_at) VALUES ('t2', 3, 'now')"); err == nil {
		t.Error("a second port block with the same number was inserted")
	}
}

// openAt12 builds a store at migration 12 holding fixture's rows, then
// migrates it to 13 and no further: migration 15 drops worktree.task_id,
// which the migration 13 tests check.
func openAt12(t *testing.T, fixture ...string) *Store {
	t.Helper()
	p := testPath(t)
	st := openAt(t, p, 12)
	execAll(t, st, fixture...)
	st.Close()
	st, err := openAtPath(p, 13)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// noViolations fails when foreign_key_check reports a broken reference.
func noViolations(t *testing.T, st *Store) {
	t.Helper()
	if got := count(t, st, "pragma_foreign_key_check"); got != 0 {
		t.Errorf("foreign_key_check reports %d violations, want none", got)
	}
}

func TestMigration13LeavesTaskAndPaneWithTheirOwnColumns(t *testing.T) {
	st := openAt12(t,
		"INSERT INTO task (id, tmux_name, folder) VALUES ('a', 'cache-tab', '/t/a')",
		"INSERT INTO session (id, key, tmux_name) VALUES ('a', 'a', 'cache-tab')",
		"INSERT INTO pane (id, task_id, session_id, created_at) VALUES ('p1', 'a', 'a', '2026-12-09T10:00:00.000000000Z')")

	for table, want := range map[string]string{
		"task": "id,name,folder,about,migrate_rebuild,migrate_finish,migrate_name,created_at",
		"pane": "id,session_id,tmux_pane,window,created_at",
	} {
		if got := strings.Join(columnsOf(t, st, table), ","); got != want {
			t.Errorf("%s's columns = %s, want %s", table, got, want)
		}
	}
	var parent, onDelete string
	if err := st.DB.QueryRow(`SELECT "table", on_delete FROM pragma_foreign_key_list('pane') WHERE "from" = 'session_id'`).Scan(&parent, &onDelete); err != nil ||
		parent != "session" || onDelete != "CASCADE" {
		t.Errorf("pane.session_id references %q on delete %q, %v; want session, CASCADE", parent, onDelete, err)
	}
	if !indexExists(st, "pane_session") {
		t.Error("no index pane_session")
	}
	if indexExists(st, "panes_task") {
		t.Error("index panes_task is still there")
	}
	for _, table := range []string{"task_new", "pane_new"} {
		if tableExists(st, table) {
			t.Errorf("table %s is still there", table)
		}
	}
	noViolations(t, st)
}

func TestMigration13KeepsTheReferencesToTask(t *testing.T) {
	st := openAt12(t,
		"INSERT INTO task (id, tmux_name, folder) VALUES ('a', 'cache-tab', '/t/a'), ('b', 'fix-login', '/t/b')",
		"INSERT INTO session (id, key, tmux_name) VALUES ('a', 'a', 'cache-tab'), ('b', 'b', 'fix-login')",
		`INSERT INTO worktree (id, task_id, repo, repo_name, name, path, created_at)
			VALUES ('w1', 'a', 'github.com/x/backend', 'backend', 'cache-tab', '/t/a/backend', '2026-12-01T09:00:00.000000000Z')`,
		"INSERT INTO pane (id, task_id, session_id, created_at) VALUES ('pa', 'a', 'a', 'now'), ('pb', 'b', 'b', 'now')",
		`INSERT INTO agent (id, task_id, pane_id, harness, started_at) VALUES
			('aa', 'a', 'pa', 'claude', '2026-12-09T10:00:00.000000000Z'),
			('ab', 'b', 'pb', 'claude', '2026-12-09T10:00:00.000000000Z')`)

	noViolations(t, st)
	for _, ref := range []struct{ table, from, parent, onDelete string }{
		{"worktree", "task_id", "task", "NO ACTION"},
		{"agent", "task_id", "task", "CASCADE"},
		{"agent", "pane_id", "pane", "SET NULL"},
	} {
		var parent, to, onDelete string
		if err := st.DB.QueryRow(`SELECT "table", COALESCE("to", ''), on_delete FROM pragma_foreign_key_list(?) WHERE "from" = ?`, ref.table, ref.from).
			Scan(&parent, &to, &onDelete); err != nil {
			t.Errorf("%s.%s: %v", ref.table, ref.from, err)
			continue
		}
		if parent != ref.parent || onDelete != ref.onDelete {
			t.Errorf("%s.%s references %s(%s) on delete %s, want %s on delete %s", ref.table, ref.from, parent, to, onDelete, ref.parent, ref.onDelete)
		}
	}

	if _, err := st.DB.Exec("DELETE FROM task WHERE id = 'a'"); err == nil {
		t.Error("a task that still has a worktree was deleted")
	}
	execAll(t, st, "DELETE FROM task WHERE id = 'b'")
	var n int
	if err := st.DB.QueryRow("SELECT COUNT(*) FROM agent WHERE task_id = 'b'").Scan(&n); err != nil || n != 0 {
		t.Errorf("agents of the deleted task = %d, %v; want none", n, err)
	}
	if got := count(t, st, "agent"); got != 1 {
		t.Errorf("agents = %d, want the other task's one", got)
	}
}

func TestMigration13CopiesEachTasksName(t *testing.T) {
	st := openAt12(t,
		"INSERT INTO task (id, tmux_name, folder, is_task) VALUES ('a', 'cache-tab', '/t/a', 1), ('b', 'backend/feat', '/wt/backend/feat', 0)",
		"INSERT INTO session (id, key, tmux_name) VALUES ('a', 'a', 'cache-tab'), ('b', 'b', 'backend/feat')",
		`INSERT INTO worktree (id, task_id, repo, repo_name, name, path, created_at) VALUES
			('w1', 'a', 'github.com/x/backend', 'backend', 'cache-tab', '/t/a/backend', '2026-12-01T09:00:00.000000000Z'),
			('w2', 'b', 'github.com/x/backend', 'backend', 'feat', '/wt/backend/feat', '2026-12-01T09:00:00.000000000Z')`)

	for id, want := range map[string]string{"a": "cache-tab", "b": "backend/feat"} {
		var name string
		if err := st.DB.QueryRow("SELECT name FROM task WHERE id = ?", id).Scan(&name); err != nil || name != want {
			t.Errorf("task %s's name = %q, %v; want %q", id, name, err, want)
		}
	}
	if _, err := st.DB.Exec("INSERT INTO task (id, name, folder, created_at) VALUES ('c', 'cache-tab', '/t/c', 'now')"); err == nil {
		t.Error("a second task called cache-tab was inserted")
	}
}

func TestMigration13DatesEachTaskByItsOldestWorktree(t *testing.T) {
	before := time.Now()
	st := openAt12(t,
		"INSERT INTO task (id, tmux_name, folder) VALUES ('a', 'cache-tab', '/t/a'), ('b', 'fix-login', '/t/b')",
		"INSERT INTO session (id, key, tmux_name) VALUES ('a', 'a', 'cache-tab'), ('b', 'b', 'fix-login')",
		`INSERT INTO worktree (id, task_id, repo, repo_name, name, path, created_at) VALUES
			('w1', 'a', 'github.com/x/backend', 'backend', 'cache-tab', '/t/a/backend', '2026-12-05T09:00:00.000000000Z'),
			('w2', 'a', 'github.com/x/frontend', 'frontend', 'cache-tab', '/t/a/frontend', '2026-11-20T09:00:00.000000000Z')`)
	after := time.Now()

	var created string
	if err := st.DB.QueryRow("SELECT created_at FROM task WHERE id = 'a'").Scan(&created); err != nil || created != "2026-11-20T09:00:00.000000000Z" {
		t.Errorf("task a created_at = %q, %v; want its oldest worktree's", created, err)
	}
	if err := st.DB.QueryRow("SELECT created_at FROM task WHERE id = 'b'").Scan(&created); err != nil {
		t.Fatal(err)
	}
	at, err := time.Parse(time.RFC3339Nano, created)
	if err != nil || len(created) != len(Stamp(before)) {
		t.Fatalf("task b created_at = %q, want a time written as Stamp writes it (%v)", created, err)
	}
	// SQLite's clock counts milliseconds.
	if at.Before(before.Add(-time.Second)) || at.After(after.Add(time.Second)) {
		t.Errorf("task b created_at = %s, want the migration's time, between %s and %s", created, Stamp(before), Stamp(after))
	}
}

// rowids lists table's rows as "rowid id", in rowid order.
func rowids(t *testing.T, st *Store, table string) []string {
	t.Helper()
	rows, err := st.DB.Query("SELECT rowid || ' ' || id FROM " + table + " ORDER BY rowid")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

func TestMigration13KeepsPaneRowOrder(t *testing.T) {
	p := testPath(t)
	st := openAt(t, p, 12)
	execAll(t, st,
		"INSERT INTO task (id, tmux_name, folder) VALUES ('a', 'cache-tab', '/t/a')",
		"INSERT INTO session (id, key, tmux_name) VALUES ('a', 'a', 'cache-tab')",
		// Out of id order, with a gap: the picker lists panes by rowid.
		`INSERT INTO pane (id, task_id, session_id, created_at) VALUES
			('zz', 'a', 'a', 'now'), ('gone', 'a', 'a', 'now'), ('mm', 'a', 'a', 'now'), ('aa', 'a', 'a', 'now')`,
		"DELETE FROM pane WHERE id = 'gone'")
	before := rowids(t, st, "pane")
	tasks := rowids(t, st, "task")
	st.Close()

	// Stop at 15: migration 16 refuses ids like these.
	st, err := openAtPath(p, 15)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if got := rowids(t, st, "pane"); strings.Join(got, ", ") != strings.Join(before, ", ") {
		t.Errorf("panes by rowid = %v, want %v as before", got, before)
	}
	if got := rowids(t, st, "task"); strings.Join(got, ", ") != strings.Join(tasks, ", ") {
		t.Errorf("tasks by rowid = %v, want %v as before", got, tasks)
	}
}

func TestDeletingASessionTakesItsPanes(t *testing.T) {
	st, err := Open(testPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	a, g1 := qidtest.ID[qid.Task](1), qidtest.ID[qid.Agent](1)
	p1, p2, p3 := qidtest.ID[qid.Pane](1), qidtest.ID[qid.Pane](2), qidtest.ID[qid.Pane](3)
	execAll(t, st,
		fmt.Sprintf("INSERT INTO task (id, display_id, name, folder, created_at) VALUES ('%s', '%s', 'cache-tab', '/t/a', 'now')", a, a.DisplayID()),
		fmt.Sprintf("INSERT INTO session (id, key, tmux_name) VALUES ('s1', '%s', 'cache-tab'), ('s2', 'b', 'fix-login')", a),
		fmt.Sprintf("INSERT INTO pane (id, display_id, session_id, created_at) VALUES ('%s', '%s', 's1', 'now'), ('%s', '%s', 's1', 'now'), ('%s', '%s', 's2', 'now')",
			p1, p1.DisplayID(), p2, p2.DisplayID(), p3, p3.DisplayID()),
		fmt.Sprintf("INSERT INTO agent (id, display_id, task_id, pane_id, harness, started_at) VALUES ('%s', '%s', '%s', '%s', 'claude', 'now')",
			g1, g1.DisplayID(), a, p1))

	execAll(t, st, "DELETE FROM session WHERE id = 's1'")
	if got := rowids(t, st, "pane"); len(got) != 1 || !strings.HasSuffix(got[0], " "+string(p3)) {
		t.Errorf("panes left = %v, want only the other session's p3", got)
	}
	var paneID sql.NullString
	if err := st.DB.QueryRow("SELECT pane_id FROM agent WHERE id = ?", g1).Scan(&paneID); err != nil || paneID.Valid {
		t.Errorf("the agent's pane = %v, %v; want none", paneID, err)
	}
}

// A build from the middle of this change ran migration 12 and then wrote
// only the old columns. Migration 13 copies what they hold before dropping
// them.
func TestMigration13TopsUpWhatMigration12Missed(t *testing.T) {
	layout := `{"windows": [ {"name":"é"} ]}`
	st := openAt12(t,
		fmt.Sprintf(`INSERT INTO task (id, tmux_name, folder, number, stopped, last_window, snapshot, snapshot_at) VALUES
			('a', 'cache-tab', '/t/a', 3, 0, NULL, '%s', '2026-12-09T10:00:00.000000000Z'),
			('b', 'backend/b', '/wt/backend/b', NULL, 1, '@2', NULL, NULL),
			('c', 'move-docs', '/t/c', 4, 0, NULL, '{"old":1}', '2026-12-01T10:00:00.000000000Z')`, layout),
		// a has a session but no snapshot or port block; b has no session.
		// c has all three, newer than its old columns.
		"INSERT INTO session (id, key, tmux_name) VALUES ('a', 'a', 'cache-tab'), ('c', 'c', 'move-docs')",
		`INSERT INTO snapshot (session_id, layout, taken_at) VALUES ('c', '{"new":1}', '2026-12-08T10:00:00.000000000Z')`,
		`INSERT INTO port_block (task_id, number, assigned_at) VALUES ('c', 5, '2026-12-08T10:00:00.000000000Z')`,
		"INSERT INTO pane (id, task_id, session_id, created_at) VALUES ('p1', 'a', NULL, NULL), ('p2', 'c', 'c', '2026-12-08T10:00:00.000000000Z')")

	var key, tmuxName, lastWindow string
	var stopped int
	if err := st.DB.QueryRow("SELECT key, tmux_name, stopped, COALESCE(last_window, '') FROM session WHERE id = 'b'").Scan(&key, &tmuxName, &stopped, &lastWindow); err != nil ||
		key != "b" || tmuxName != "backend/b" || stopped != 1 || lastWindow != "@2" {
		t.Errorf("b's session = (%s, %s, %d, %s), %v; want (b, backend/b, 1, @2)", key, tmuxName, stopped, lastWindow, err)
	}
	if got := count(t, st, "session"); got != 3 {
		t.Errorf("sessions = %d, want 3", got)
	}

	snapshots := map[string]string{}
	rows, err := st.DB.Query("SELECT session_id, layout || ' ' || taken_at FROM snapshot")
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id, s string
		if err := rows.Scan(&id, &s); err != nil {
			t.Fatal(err)
		}
		snapshots[id] = s
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	want := map[string]string{
		"a": layout + " 2026-12-09T10:00:00.000000000Z",
		"c": `{"new":1} 2026-12-08T10:00:00.000000000Z`,
	}
	if fmt.Sprint(snapshots) != fmt.Sprint(want) {
		t.Errorf("snapshots = %v, want %v", snapshots, want)
	}

	numbers := map[string]int{}
	rows, err = st.DB.Query("SELECT task_id, number FROM port_block")
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id string
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			t.Fatal(err)
		}
		numbers[id] = n
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	if fmt.Sprint(numbers) != fmt.Sprint(map[string]int{"a": 3, "c": 5}) {
		t.Errorf("port blocks = %v, want a's 3 copied and c's 5 kept", numbers)
	}

	var session, created string
	if err := st.DB.QueryRow("SELECT session_id, created_at FROM pane WHERE id = 'p1'").Scan(&session, &created); err != nil ||
		session != "a" || created == "" {
		t.Errorf("p1 = (%s, %q), %v; want its task's session and a time", session, created, err)
	}
	if err := st.DB.QueryRow("SELECT created_at FROM pane WHERE id = 'p2'").Scan(&created); err != nil || created != "2026-12-08T10:00:00.000000000Z" {
		t.Errorf("p2 created_at = %q, %v; want it kept", created, err)
	}
	noViolations(t, st)
}

// A session or port block whose task is gone holds a tmux name or a number
// a task without its own row in the new table may have. Migration 13
// deletes them before topping up, so the top-up doesn't fail on UNIQUE.
func TestMigration13DeletesSessionsAndPortBlocksWhoseTaskIsGone(t *testing.T) {
	st := openAt12(t,
		// a and b have no session or port block yet: the top-up copies
		// them. a's number and b's tmux name are held by rows of a task
		// that's gone.
		`INSERT INTO task (id, tmux_name, folder, number) VALUES
			('a', 'cache-tab', '/t/a', 3),
			('b', 'fix-login', '/t/b', NULL)`,
		"INSERT INTO port_block (task_id, number, assigned_at) VALUES ('gone', 3, '2026-12-08T10:00:00.000000000Z')",
		"INSERT INTO session (id, key, tmux_name) VALUES ('gone', 'gone', 'fix-login')",
		`INSERT INTO snapshot (session_id, layout, taken_at) VALUES ('gone', '{}', '2026-12-08T10:00:00.000000000Z')`,
		// A pane in the gone session, and an agent of b's in it.
		"INSERT INTO pane (id, task_id, session_id, created_at) VALUES ('p1', 'b', 'gone', '2026-12-08T10:00:00.000000000Z')",
		"INSERT INTO agent (id, task_id, pane_id, harness, started_at) VALUES ('g1', 'b', 'p1', 'claude', '2026-12-08T10:00:00.000000000Z')")

	var number int
	if err := st.DB.QueryRow("SELECT number FROM port_block WHERE task_id = 'a'").Scan(&number); err != nil || number != 3 {
		t.Errorf("a's number = %d, %v; want 3", number, err)
	}
	var tmuxName string
	if err := st.DB.QueryRow("SELECT tmux_name FROM session WHERE key = 'b'").Scan(&tmuxName); err != nil || tmuxName != "fix-login" {
		t.Errorf("b's session = %q, %v; want fix-login", tmuxName, err)
	}
	for table, want := range map[string]int{"session": 2, "port_block": 1, "snapshot": 0, "pane": 0} {
		if got := count(t, st, table); got != want {
			t.Errorf("%s rows = %d, want %d", table, got, want)
		}
	}
	var paneID sql.NullString
	if err := st.DB.QueryRow("SELECT pane_id FROM agent WHERE id = 'g1'").Scan(&paneID); err != nil || paneID.Valid {
		t.Errorf("g1's pane = %v, %v; want none, its pane went with its session", paneID, err)
	}
	noViolations(t, st)
}

func TestMigration14RecordsEachWorktreesTask(t *testing.T) {
	p := testPath(t)
	st := openAt(t, p, 13)
	execAll(t, st,
		`INSERT INTO task (id, name, folder, created_at) VALUES
			('a', 'cache-tab', '/t/a', '2026-12-01T09:00:00.000000000Z'),
			('b', 'fix-login', '/t/b', '2026-12-01T09:00:00.000000000Z')`,
		`INSERT INTO worktree (id, task_id, repo, repo_name, name, path, created_at) VALUES
			('w1', 'a', 'github.com/x/backend', 'backend', 'cache-tab', '/t/a/backend', '2026-12-01T09:00:00.000000000Z'),
			('w2', 'a', 'github.com/x/frontend', 'frontend', 'cache-tab', '/t/a/frontend', '2026-12-01T09:00:00.000000000Z'),
			('w3', 'b', 'github.com/x/backend', 'backend', 'fix-login', '/t/b/backend', '2026-12-01T09:00:00.000000000Z')`)
	st.Close()

	st, err := openAtPath(p, 14)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	pairs := func(query string) string {
		t.Helper()
		rows, err := st.DB.Query(query)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var got []string
		for rows.Next() {
			var worktree, task string
			if err := rows.Scan(&worktree, &task); err != nil {
				t.Fatal(err)
			}
			got = append(got, "("+worktree+","+task+")")
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return strings.Join(got, " ")
	}
	want := "(w1,a) (w2,a) (w3,b)"
	if got := pairs("SELECT worktree_id, task_id FROM task_member ORDER BY worktree_id"); got != want {
		t.Errorf("task_member = %s, want %s", got, want)
	}
	if got := pairs("SELECT id, task_id FROM worktree ORDER BY id"); got != want {
		t.Errorf("worktree.task_id = %s, want it unchanged, %s", got, want)
	}
	noViolations(t, st)
}

func TestTaskMemberReferences(t *testing.T) {
	p := testPath(t)
	st := openAt(t, p, 14)
	defer st.Close()

	for _, ref := range []struct{ from, parent string }{
		{"worktree_id", "worktree"},
		{"task_id", "task"},
	} {
		var parent, onDelete string
		if err := st.DB.QueryRow(`SELECT "table", on_delete FROM pragma_foreign_key_list('task_member') WHERE "from" = ?`, ref.from).
			Scan(&parent, &onDelete); err != nil || parent != ref.parent || onDelete != "NO ACTION" {
			t.Errorf("task_member.%s references %q on delete %q, %v; want %s, NO ACTION", ref.from, parent, onDelete, err, ref.parent)
		}
	}

	// w1's own task_id names b, so only task_member refers to a, and only
	// task_member refers to w1: each failed delete is task_member's doing.
	execAll(t, st,
		`INSERT INTO task (id, name, folder, created_at) VALUES
			('a', 'cache-tab', '/t/a', '2026-12-01T09:00:00.000000000Z'),
			('b', 'fix-login', '/t/b', '2026-12-01T09:00:00.000000000Z')`,
		`INSERT INTO worktree (id, task_id, repo, repo_name, name, path, created_at)
			VALUES ('w1', 'b', 'github.com/x/backend', 'backend', 'cache-tab', '/t/a/backend', '2026-12-01T09:00:00.000000000Z')`,
		"INSERT INTO task_member (worktree_id, task_id) VALUES ('w1', 'a')")

	if _, err := st.DB.Exec("DELETE FROM task WHERE id = 'a'"); err == nil || !strings.Contains(err.Error(), "FOREIGN KEY constraint failed") {
		t.Errorf("deleting a task with a member = %v, want a foreign key failure", err)
	}
	if _, err := st.DB.Exec("DELETE FROM worktree WHERE id = 'w1'"); err == nil || !strings.Contains(err.Error(), "FOREIGN KEY constraint failed") {
		t.Errorf("deleting a worktree with a member row = %v, want a foreign key failure", err)
	}
	if _, err := st.DB.Exec("INSERT INTO task_member (worktree_id, task_id) VALUES ('w1', 'b')"); err == nil || !strings.Contains(err.Error(), "UNIQUE constraint failed: task_member.worktree_id") {
		t.Errorf("a second member row for w1 = %v, want the primary key to refuse it", err)
	}
	if !indexExists(st, "task_member_task") {
		t.Error("no index task_member_task")
	}

	// With the member row gone, nothing holds them.
	execAll(t, st,
		"DELETE FROM task_member WHERE worktree_id = 'w1'",
		"DELETE FROM task WHERE id = 'a'",
		"DELETE FROM worktree WHERE id = 'w1'")
	noViolations(t, st)
}

// openAt14 builds a store at migration 14 holding fixture's rows, then
// migrates it to 15 and no further: migration 16 refuses ids like these.
func openAt14(t *testing.T, fixture ...string) *Store {
	t.Helper()
	p := testPath(t)
	st := openAt(t, p, 14)
	execAll(t, st, fixture...)
	st.Close()
	st, err := openAtPath(p, 15)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// wantWorktreeReferences fails unless setup_run and task_member refer to
// worktree and task as migration 15 leaves them.
func wantWorktreeReferences(t *testing.T, db *sql.DB) {
	t.Helper()
	for _, ref := range []struct{ table, from, parent, onDelete string }{
		{"setup_run", "worktree_id", "worktree", "CASCADE"},
		{"task_member", "worktree_id", "worktree", "NO ACTION"},
		{"task_member", "task_id", "task", "NO ACTION"},
	} {
		var parent, onDelete string
		if err := db.QueryRow(`SELECT "table", on_delete FROM pragma_foreign_key_list(?) WHERE "from" = ?`, ref.table, ref.from).
			Scan(&parent, &onDelete); err != nil || parent != ref.parent || onDelete != ref.onDelete {
			t.Errorf("%s.%s references %q on delete %q, %v; want %s on delete %s", ref.table, ref.from, parent, onDelete, err, ref.parent, ref.onDelete)
		}
	}
}

// wantWorktreeColumns fails unless worktree has exactly the columns
// migration 15 gives it: name, type, NOT NULL, default and primary key.
func wantWorktreeColumns(t *testing.T, db *sql.DB) {
	t.Helper()
	wantColumns(t, db, "worktree", []string{
		"id|TEXT|0||1",
		"repo|TEXT|1||0",
		"repo_name|TEXT|1||0",
		"name|TEXT|1||0",
		"path|TEXT|1||0",
		"archived|INTEGER|1|0|0",
		"adopted|INTEGER|1|0|0",
		"missing|INTEGER|1|0|0",
		"created_at|TEXT|1||0",
		"last_activity_at|TEXT|0||0",
	})
}

func TestMigration15LeavesWorktreeWithItsOwnColumns(t *testing.T) {
	st := openAt14(t,
		"INSERT INTO task (id, name, folder, created_at) VALUES ('a', 'cache-tab', '/t/a', 'now')",
		`INSERT INTO worktree (id, task_id, repo, repo_name, name, path, created_at)
			VALUES ('w1', 'a', 'github.com/x/backend', 'backend', 'cache-tab', '/t/a/backend', 'now')`,
		"INSERT INTO task_member (worktree_id, task_id) VALUES ('w1', 'a')")

	wantWorktreeColumns(t, st.DB)
	if !indexExists(st, "worktree_name") {
		t.Error("no index worktree_name")
	}
	for _, index := range []string{"worktrees_name", "worktrees_task"} {
		if indexExists(st, index) {
			t.Errorf("index %s is still there", index)
		}
	}
	if tableExists(st, "worktree_new") {
		t.Error("table worktree_new is still there")
	}
	_, err := st.DB.Exec(`INSERT INTO worktree (id, repo, repo_name, name, path, created_at)
		VALUES ('w2', 'github.com/x/backend', 'backend', 'cache-tab', '/t/b/backend', 'now')`)
	if err == nil || !strings.Contains(err.Error(), "UNIQUE constraint failed: worktree.repo, worktree.name") {
		t.Errorf("a second backend/cache-tab = %v, want UNIQUE to refuse it", err)
	}
	noViolations(t, st)
}

func TestMigration15KeepsTheReferencesToWorktree(t *testing.T) {
	st := openAt14(t,
		"INSERT INTO task (id, name, folder, created_at) VALUES ('a', 'cache-tab', '/t/a', 'now'), ('b', 'fix-login', '/t/b', 'now')",
		`INSERT INTO worktree (id, task_id, repo, repo_name, name, path, created_at) VALUES
			('w1', 'a', 'github.com/x/backend', 'backend', 'cache-tab', '/t/a/backend', 'now'),
			('w2', 'b', 'github.com/x/backend', 'backend', 'fix-login', '/t/b/backend', 'now')`,
		"INSERT INTO task_member (worktree_id, task_id) VALUES ('w1', 'a'), ('w2', 'b')",
		`INSERT INTO setup_run (worktree_id, started_at, log_path) VALUES
			('w1', 'then', '/logs/1.log'), ('w2', 'then', '/logs/2.log'), ('w2', 'now', '/logs/3.log')`)

	wantWorktreeReferences(t, st.DB)
	noViolations(t, st)

	// w2 loses its member row, as remove does before deleting it: its runs
	// go with it.
	execAll(t, st, "DELETE FROM task_member WHERE worktree_id = 'w2'", "DELETE FROM worktree WHERE id = 'w2'")
	var n int
	if err := st.DB.QueryRow("SELECT COUNT(*) FROM setup_run WHERE worktree_id = 'w2'").Scan(&n); err != nil || n != 0 {
		t.Errorf("w2's setup runs = %d, %v; want them deleted with it", n, err)
	}
	if got := count(t, st, "setup_run"); got != 1 {
		t.Errorf("setup runs = %d, want w1's one kept", got)
	}

	if _, err := st.DB.Exec("DELETE FROM worktree WHERE id = 'w1'"); err == nil || !strings.Contains(err.Error(), "FOREIGN KEY constraint failed") {
		t.Errorf("deleting a worktree with a member row = %v, want a foreign key failure", err)
	}
	if _, err := st.DB.Exec("DELETE FROM task WHERE id = 'a'"); err == nil || !strings.Contains(err.Error(), "FOREIGN KEY constraint failed") {
		t.Errorf("deleting a task with a member = %v, want a foreign key failure", err)
	}
	noViolations(t, st)
}

// worktreeRows lists each worktree's rowid and every column, in rowid order.
func worktreeRows(t *testing.T, st *Store) []string {
	t.Helper()
	rows, err := st.DB.Query(`SELECT rowid || '|' || id || '|' || repo || '|' || repo_name || '|' || name || '|' || path || '|' ||
		archived || '|' || adopted || '|' || missing || '|' || created_at || '|' || COALESCE(last_activity_at, 'NULL')
		FROM worktree ORDER BY rowid`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestMigration15KeepsEachWorktreesValues(t *testing.T) {
	p := testPath(t)
	st := openAt(t, p, 14)
	execAll(t, st,
		"INSERT INTO task (id, name, folder, created_at) VALUES ('a', 'cache-tab', '/t/a', 'now')",
		// Out of id order, with a gap in the rowids.
		`INSERT INTO worktree (id, task_id, repo, repo_name, name, path, archived, adopted, missing, created_at, last_activity_at) VALUES
			('zz', 'a', 'github.com/x/backend', 'backend', 'cache-tab', '/t/a/backend', 1, 0, 1, '2026-12-01T09:00:00.000000000Z', NULL),
			('gone', 'a', 'github.com/x/web', 'web', 'cache-tab', '/t/a/web', 0, 0, 0, 'now', NULL),
			('aa', 'a', 'github.com/x/frontend', 'frontend', 'cache-tab', '/t/a/frontend', 0, 1, 0, '2026-12-02T09:00:00.000000000Z', '2026-12-09T10:00:00.000000000Z')`,
		"DELETE FROM worktree WHERE id = 'gone'",
		"INSERT INTO task_member (worktree_id, task_id) VALUES ('zz', 'a'), ('aa', 'a')")
	before := worktreeRows(t, st)
	st.Close()

	// Stop at 15: migration 16 refuses ids like these.
	st, err := openAtPath(p, 15)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if got := worktreeRows(t, st); strings.Join(got, "\n") != strings.Join(before, "\n") {
		t.Errorf("worktrees =\n%s\nwant as before\n%s", strings.Join(got, "\n"), strings.Join(before, "\n"))
	}
	if len(before) != 2 || !strings.HasPrefix(before[0], "1|zz|") || !strings.HasPrefix(before[1], "3|aa|") {
		t.Errorf("fixture = %v, want zz at rowid 1 and aa at 3", before)
	}
}

// A build from the middle of this change could record a worktree after
// migration 14 without its member row. Migration 15 adds the row its
// task_id names before the column goes, and keeps the rows already there.
func TestMigration15TopsUpWhatMigration14Missed(t *testing.T) {
	st := openAt14(t,
		"INSERT INTO task (id, name, folder, created_at) VALUES ('a', 'cache-tab', '/t/a', 'now'), ('b', 'fix-login', '/t/b', 'now')",
		// w1's member row names a, though its task_id names b: the row is kept.
		`INSERT INTO worktree (id, task_id, repo, repo_name, name, path, created_at) VALUES
			('w1', 'b', 'github.com/x/backend', 'backend', 'cache-tab', '/t/a/backend', 'now'),
			('w2', 'b', 'github.com/x/backend', 'backend', 'fix-login', '/t/b/backend', 'now')`,
		"INSERT INTO task_member (worktree_id, task_id) VALUES ('w1', 'a')")

	got := readPairs(t, st.DB, "SELECT worktree_id, task_id FROM task_member")
	if want := map[string]string{"w1": "a", "w2": "b"}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("task_member = %v, want %v", got, want)
	}
	noViolations(t, st)
}

// at16 is the time migration 16's fixtures give their rows.
const at16 = "2026-12-08T10:00:00.123456789Z"

// tableRowids lists table's rowids in order.
func tableRowids(t *testing.T, st *Store, table string) string {
	t.Helper()
	var s sql.NullString
	if err := st.DB.QueryRow("SELECT group_concat(rowid, ',') FROM (SELECT rowid FROM " + table + " ORDER BY rowid)").Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s.String
}

// The tables migration 16 rewrites a column of.
var tables16 = []string{"task", "worktree", "pane", "agent", "task_member", "conversation", "status",
	"setup_run", "session", "snapshot", "port_block", "status_history", "event"}

func TestMigration16GivesEachRowItsQid(t *testing.T) {
	p := testPath(t)
	st := openAt(t, p, 15)
	layout := `{"server":"1","windows":[{"name":"editor","layout":"l1","panes":[{"id":"77777777","dir":"/t/a","command":"nvim .","active":true},{"id":"bbbbbbbb","dir":"/t/a"}]},` +
		`{"name":"empty","layout":"l2"}],"activity":"2026-12-08T10:00:00Z"}`
	execAll(t, st,
		// A task made first and removed, so the rowids have a gap.
		"INSERT INTO task (id, name, folder, created_at) VALUES ('dddddddd', 'GONE', '/t/gone', '"+at16+"')",
		"DELETE FROM task",
		"INSERT INTO task (id, name, folder, about, created_at) VALUES ('k7wq2m3x', 'cache-tab', '/t/a', 'ship it', '"+at16+"')",
		`INSERT INTO worktree (id, repo, repo_name, name, path, created_at)
			VALUES ('aaaaaaaa', 'github.com/x/backend', 'backend', 'cache-tab', '/t/a/backend', '`+at16+`')`,
		"INSERT INTO task_member (worktree_id, task_id) VALUES ('aaaaaaaa', 'k7wq2m3x')",
		"INSERT INTO session (id, key, tmux_name) VALUES ('k7wq2m3x', 'k7wq2m3x', 'cache-tab')",
		"INSERT INTO snapshot (session_id, layout, taken_at) VALUES ('k7wq2m3x', '"+layout+"', '"+at16+"')",
		"INSERT INTO port_block (task_id, number, assigned_at) VALUES ('k7wq2m3x', 3, '"+at16+"')",
		"INSERT INTO pane (id, session_id, tmux_pane, window, created_at) VALUES ('77777777', 'k7wq2m3x', '%1', '@1', '"+at16+"')",
		`INSERT INTO agent (id, task_id, pane_id, harness, started_at)
			VALUES ('77777777', 'k7wq2m3x', '77777777', 'claude', '2026-12-08T11:00:00Z')`,
		"INSERT INTO conversation (agent_id, session_id, started_at) VALUES ('77777777', 'harness-1', '"+at16+"')",
		"INSERT INTO status (agent_id, status, since) VALUES ('77777777', 'idle', '"+at16+"')",
		"INSERT INTO setup_run (worktree_id, started_at, log_path, pane_id) VALUES ('aaaaaaaa', '"+at16+"', '/logs/1.log', '77777777')",
		"INSERT INTO status (setup_run_id, status, since) VALUES (1, 'done', '"+at16+"')",
		`INSERT INTO status_history (agent_id, setup_run_id, pane_id, task, at, to_status, origin)
			VALUES ('77777777', NULL, '77777777', 'cache-tab', '`+at16+`', 'idle', 'hook'),
			(NULL, 1, NULL, 'cache-tab', '`+at16+`', 'done', 'hook')`,
		`INSERT INTO event (at, kind, task, task_id, actor, actor_task, actor_pane)
			VALUES ('`+at16+`', 'task_created', 'cache-tab', 'k7wq2m3x', 'agent', 'cache-tab', '77777777'),
			('`+at16+`', 'note', 'cache-tab', NULL, 'user', NULL, NULL)`)
	before := map[string]string{}
	for _, table := range tables16 {
		before[table] = tableRowids(t, st, table)
	}
	st.Close()

	// Stop at 16: migration 22 rebuilds event without these columns.
	st = openAt(t, p, 16)
	defer st.Close()

	const (
		taskQid     = "qid::task:01a25518-857b-77ed-8d33-7757ed0d3377"
		worktreeQid = "qid::worktree:01a25518-857b-7000-8000-000000000000"
		paneQid     = "qid::pane:01a25518-857b-7fff-bfff-ffffffffffff"
		agentQid    = "qid::agent:01a2554f-7380-7fff-bfff-ffffffffffff"
		// bbbbbbbb has no row; the snapshot names it, at the snapshot's time.
		gonePaneQid = "qid::pane:01a25518-857b-7842-9084-210842108421"
	)
	for _, c := range []struct{ table, id, display string }{
		{"task", taskQid, "k7wq2m3x"},
		{"worktree", worktreeQid, "aaaaaaaa"},
		{"pane", paneQid, "77777777"},
		{"agent", agentQid, "77777777"},
	} {
		var id, display string
		if err := st.DB.QueryRow("SELECT id, display_id FROM "+c.table).Scan(&id, &display); err != nil || id != c.id || display != c.display {
			t.Errorf("%s = %q, display id %q, %v; want %q, %q", c.table, id, display, err, c.id, c.display)
		}
	}
	for query, want := range map[string]string{
		"SELECT task_id FROM agent":                                taskQid,
		"SELECT pane_id FROM agent":                                paneQid,
		"SELECT session_id FROM pane":                              taskQid,
		"SELECT task_id FROM task_member":                          taskQid,
		"SELECT worktree_id FROM task_member":                      worktreeQid,
		"SELECT agent_id FROM conversation":                        agentQid,
		"SELECT session_id FROM conversation":                      "harness-1",
		"SELECT agent_id FROM status WHERE setup_run_id IS NULL":   agentQid,
		"SELECT setup_run_id FROM status WHERE agent_id IS NULL":   "1",
		"SELECT worktree_id FROM setup_run":                        worktreeQid,
		"SELECT pane_id FROM setup_run":                            paneQid,
		"SELECT id FROM session":                                   taskQid,
		"SELECT key FROM session":                                  taskQid,
		"SELECT session_id FROM snapshot":                          taskQid,
		"SELECT task_id FROM port_block":                           taskQid,
		"SELECT agent_id FROM status_history WHERE id = 1":         agentQid,
		"SELECT pane_id FROM status_history WHERE id = 1":          paneQid,
		"SELECT setup_run_id FROM status_history WHERE id = 2":     "1",
		"SELECT task_id FROM event WHERE id = 1":                   taskQid,
		"SELECT actor_pane FROM event WHERE id = 1":                paneQid,
		"SELECT task || '|' || actor_task FROM event WHERE id = 1": "cache-tab|cache-tab",
		"SELECT about FROM task":                                   "ship it",
	} {
		var got string
		if err := st.DB.QueryRow(query).Scan(&got); err != nil || got != want {
			t.Errorf("%s = %q, %v; want %q", query, got, err, want)
		}
	}
	for _, query := range []string{
		"SELECT agent_id FROM status_history WHERE id = 2",
		"SELECT pane_id FROM status_history WHERE id = 2",
		"SELECT task_id FROM event WHERE id = 2",
		"SELECT actor_pane FROM event WHERE id = 2",
	} {
		var got sql.NullString
		if err := st.DB.QueryRow(query).Scan(&got); err != nil || got.Valid {
			t.Errorf("%s = %v, %v; want NULL kept", query, got, err)
		}
	}

	wantLayout := `{"server":"1","windows":[{"name":"editor","layout":"l1","panes":[{"id":"` + paneQid + `","dir":"/t/a","command":"nvim .","active":true},` +
		`{"id":"` + gonePaneQid + `","dir":"/t/a"}]},{"name":"empty","layout":"l2"}],"activity":"2026-12-08T10:00:00Z"}`
	var got string
	if err := st.DB.QueryRow("SELECT layout FROM snapshot").Scan(&got); err != nil || got != wantLayout {
		t.Errorf("layout =\n%s, %v\nwant\n%s", got, err, wantLayout)
	}

	for _, table := range tables16 {
		if got := tableRowids(t, st, table); got != before[table] {
			t.Errorf("%s's rowids = %q, want %q as before", table, got, before[table])
		}
	}
	noViolations(t, st)
}

// An id whose row is gone gets one qid in every column that names it,
// dated by the earliest row that does.
func TestMigration16MapsAGoneIDTheSameWayEverywhere(t *testing.T) {
	p := testPath(t)
	st := openAt(t, p, 15)
	execAll(t, st,
		`INSERT INTO status_history (pane_id, task, at, to_status, origin)
			VALUES ('bbbbbbbb', 'cache-tab', '2026-12-08T09:00:00.000000000Z', 'idle', 'hook')`,
		`INSERT INTO event (at, kind, task, task_id, actor, actor_task, actor_pane) VALUES
			('2026-12-08T09:30:00.000000000Z', 'note', 'cache-tab', NULL, 'agent', 'cache-tab', 'bbbbbbbb'),
			('2026-12-08T09:00:00.000000000Z', 'task_removed', 'move-docs', 'cccccccc', 'user', NULL, NULL)`)
	st.Close()

	// Stop at 16: migration 22 rebuilds event without these columns.
	st = openAt(t, p, 16)
	defer st.Close()
	const pane = "qid::pane:01a254e1-9680-7842-9084-210842108421"
	for query, want := range map[string]string{
		"SELECT pane_id FROM status_history":                    pane,
		"SELECT actor_pane FROM event WHERE kind = 'note'":      pane,
		"SELECT task_id FROM event WHERE kind = 'task_removed'": "qid::task:01a254e1-9680-7084-a108-421084210842",
	} {
		var got string
		if err := st.DB.QueryRow(query).Scan(&got); err != nil || got != want {
			t.Errorf("%s = %q, %v; want %q", query, got, err, want)
		}
	}
}

// A snapshot pane with an empty id, or with no id, names no pane: 16 keeps
// it as it is and still rewrites the panes beside it.
func TestMigration16KeepsSnapshotPanesWithoutAnID(t *testing.T) {
	const gone = `{"id":"qid::pane:01a25518-857b-7842-9084-210842108421","dir":"/t/c"}`
	for _, c := range []struct{ name, pane string }{
		{"empty id", `{"id":"","dir":"/t/a"}`},
		{"no id", `{"dir":"/t/b","active":true}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := testPath(t)
			st := openAt(t, p, 15)
			layout := `{"windows":[{"name":"editor","panes":[` + c.pane + `,{"id":"bbbbbbbb","dir":"/t/c"}]}]}`
			execAll(t, st,
				"INSERT INTO task (id, name, folder, created_at) VALUES ('k7wq2m3x', 'cache-tab', '/t/a', '"+at16+"')",
				"INSERT INTO session (id, key, tmux_name) VALUES ('k7wq2m3x', 'k7wq2m3x', 'cache-tab')",
				"INSERT INTO snapshot (session_id, layout, taken_at) VALUES ('k7wq2m3x', '"+layout+"', '"+at16+"')")
			st.Close()

			st, err := Open(p)
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			want := `{"windows":[{"name":"editor","panes":[` + c.pane + `,` + gone + `]}]}`
			var got string
			if err := st.DB.QueryRow("SELECT layout FROM snapshot").Scan(&got); err != nil || got != want {
				t.Errorf("layout =\n%s, %v\nwant\n%s", got, err, want)
			}
			noViolations(t, st)
		})
	}
}

// A build rolled back from 16 may record a pane id from a tag a later
// build set: 16 keeps a qid of the right entity as it is.
func TestMigration16KeepsQidsItFinds(t *testing.T) {
	const pane = "qid::pane:0193a1b2-c3d4-7e5f-8a6b-7c8d9e0f1a2b"
	p := testPath(t)
	st := openAt(t, p, 15)
	execAll(t, st,
		"INSERT INTO task (id, name, folder, created_at) VALUES ('k7wq2m3x', 'cache-tab', '/t/a', '"+at16+"')",
		"INSERT INTO session (id, key, tmux_name) VALUES ('k7wq2m3x', 'k7wq2m3x', 'cache-tab')",
		"INSERT INTO pane (id, session_id, created_at) VALUES ('"+pane+"', 'k7wq2m3x', '"+at16+"')")
	st.Close()

	st, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var id, display string
	if err := st.DB.QueryRow("SELECT id, display_id FROM pane").Scan(&id, &display); err != nil || id != pane || display != "rwpa6grl" {
		t.Errorf("pane = %q, display id %q, %v; want %q, rwpa6grl", id, display, err, pane)
	}
}

func TestMigration16RefusesAnIDItCantMap(t *testing.T) {
	p := testPath(t)
	st := openAt(t, p, 15)
	execAll(t, st, "INSERT INTO task (id, name, folder, created_at) VALUES ('t1', 'cache-tab', '/t/a', '"+at16+"')")
	st.Close()

	_, err := Open(p)
	if err == nil || !strings.Contains(err.Error(), "16_qids") || !strings.Contains(err.Error(), `"t1"`) {
		t.Fatalf("Open = %v, want migration 16 refused, naming \"t1\"", err)
	}
	if n, _ := schemaOf(t, p); n != 15 {
		t.Errorf("the database is at migration %d, want 15", n)
	}
	st, err = openAtPath(p, 15)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var id string
	if err := st.DB.QueryRow("SELECT id FROM task").Scan(&id); err != nil || id != "t1" {
		t.Errorf("task id = %q, %v; want t1 as it was", id, err)
	}
}

// wantColumns fails unless table has exactly want's columns, each as
// name|type|notnull|default|pk.
func wantColumns(t *testing.T, db *sql.DB, table string, want []string) {
	t.Helper()
	rows, err := db.Query(`SELECT name || '|' || type || '|' || "notnull" || '|' || COALESCE(dflt_value, '') || '|' || pk
		FROM pragma_table_info(?) ORDER BY cid`, table)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			t.Fatal(err)
		}
		got = append(got, c)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, want) {
		t.Errorf("%s's columns (name|type|notnull|default|pk) = %q, want %q", table, got, want)
	}
}

// wantSchema16 fails unless the four entity tables have the columns
// migration 16 gives them and every foreign key is as it leaves it.
func wantSchema16(t *testing.T, db *sql.DB) {
	t.Helper()
	id, display := "id|TEXT|0||1", "display_id|TEXT|1||0"
	wantColumns(t, db, "task", []string{id, display,
		"name|TEXT|1||0", "folder|TEXT|1||0", "about|TEXT|0||0", "migrate_rebuild|INTEGER|1|0|0",
		"migrate_finish|INTEGER|1|0|0", "migrate_name|TEXT|0||0", "created_at|TEXT|1||0"})
	wantColumns(t, db, "worktree", []string{id, display,
		"repo|TEXT|1||0", "repo_name|TEXT|1||0", "name|TEXT|1||0", "path|TEXT|1||0", "archived|INTEGER|1|0|0",
		"adopted|INTEGER|1|0|0", "missing|INTEGER|1|0|0", "created_at|TEXT|1||0", "last_activity_at|TEXT|0||0"})
	wantColumns(t, db, "pane", []string{id, display,
		"session_id|TEXT|1||0", "tmux_pane|TEXT|0||0", "window|TEXT|0||0", "created_at|TEXT|1||0"})
	wantColumns(t, db, "agent", []string{id, display,
		"task_id|TEXT|1||0", "pane_id|TEXT|0||0", "harness|TEXT|1||0", "owner_pid|INTEGER|0||0",
		"owner_started|TEXT|0||0", "resume_command|TEXT|0||0", "resume_cwd|TEXT|0||0", "restore_state|TEXT|0||0",
		"started_at|TEXT|1||0", "ended_at|TEXT|0||0"})

	rows, err := db.Query(`SELECT m.name || '.' || f."from" || ' -> ' || f."table" || '(' || f."to" || ') ' || f.on_delete
		FROM sqlite_master m, pragma_foreign_key_list(m.name) f WHERE m.type = 'table' ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		got = append(got, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"agent.pane_id -> pane(id) SET NULL",
		"agent.task_id -> task(id) CASCADE",
		"conversation.agent_id -> agent(id) CASCADE",
		"pane.session_id -> session(id) CASCADE",
		"setup_run.worktree_id -> worktree(id) CASCADE",
		"snapshot.session_id -> session(id) CASCADE",
		"status.agent_id -> agent(id) CASCADE",
		"status.setup_run_id -> setup_run(id) CASCADE",
		"task_member.task_id -> task(id) NO ACTION",
		"task_member.worktree_id -> worktree(id) NO ACTION",
	}
	if !slices.Equal(got, want) {
		t.Errorf("foreign keys =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestMigration16Schema(t *testing.T) {
	st := openAt(t, testPath(t), 16)
	defer st.Close()
	wantSchema16(t, st.DB)

	const task = "qid::task:01a25518-857b-77ed-8d33-7757ed0d3377"
	execAll(t, st, "INSERT INTO task (id, display_id, name, folder, created_at) VALUES ('"+task+"', 'k7wq2m3x', 'cache-tab', '/t/a', 'now')")
	for insert, want := range map[string]string{
		"INSERT INTO task (id, display_id, name, folder, created_at) VALUES ('abcd1234', 'abcd1234', 'fix-login', '/t/b', 'now')":                                       "CHECK constraint failed",
		"INSERT INTO task (id, display_id, name, folder, created_at) VALUES ('qid::pane:01a25518-857b-77ed-8d33-7757ed0d3378', 'k7wq2m3y', 'fix-login', '/t/b', 'now')": "CHECK constraint failed",
		"INSERT INTO task (id, display_id, name, folder, created_at) VALUES ('qid::task:01a25518-857b-77ed-8d33-7757ed0d3378', '', 'fix-login', '/t/b', 'now')":         "CHECK constraint failed",
		"INSERT INTO task (id, display_id, name, folder, created_at) VALUES ('qid::task:01a25518-857b-77ed-8d33-7757ed0d3378', 'k7wq2m3x', 'fix-login', '/t/b', 'now')": "UNIQUE constraint failed: task.display_id",
		"INSERT INTO task (id, name, folder, created_at) VALUES ('qid::task:01a25518-857b-77ed-8d33-7757ed0d3378', 'fix-login', '/t/b', 'now')":                         "NOT NULL constraint failed: task.display_id",
	} {
		if _, err := st.DB.Exec(insert); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s = %v, want %s", insert, err, want)
		}
	}

	for _, index := range []string{"worktree_name", "pane_session", "agent_open_pane", "agent_pane"} {
		if !indexExists(st, index) {
			t.Errorf("no index %s", index)
		}
	}
	var sqlText string
	if err := st.DB.QueryRow("SELECT sql FROM sqlite_master WHERE name = 'agent_open_pane'").Scan(&sqlText); err != nil ||
		!strings.Contains(sqlText, "UNIQUE") || !strings.Contains(sqlText, "WHERE ended_at IS NULL") {
		t.Errorf("agent_open_pane = %q, %v; want unique over open agents", sqlText, err)
	}
	var leftover int
	if err := st.DB.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE name LIKE '%\\_new' ESCAPE '\\' OR name = 'legacy_id'").Scan(&leftover); err != nil || leftover != 0 {
		t.Errorf("tables left from the rebuild = %d, %v; want none", leftover, err)
	}
}

// Migration 17's fixtures name each row by a short key: its id is
// qid::<entity>:<key>, and a time hh:mm is on 2026-12-11.
func id17(entity, key string) string { return "qid::" + entity + ":" + key }
func at17(hhmm string) string        { return "2026-12-11T" + hhmm + ":00.000000000Z" }

// task17 inserts task key, called name, created at hhmm.
func task17(key, name, hhmm string) string {
	return fmt.Sprintf("INSERT INTO task (id, display_id, name, folder, created_at) VALUES ('%s', '%08s', '%s', '/t/%s', '%s')",
		id17("task", key), key, name, key, at17(hhmm))
}

// pane17 inserts task key's session and its pane, both live.
func pane17(pane, task string) string {
	return fmt.Sprintf("INSERT INTO session (id, key, tmux_name) VALUES ('%[1]s', '%[1]s', '%[2]s');"+
		"INSERT INTO pane (id, display_id, session_id, tmux_pane, created_at) VALUES ('%[3]s', '%08[4]s', '%[1]s', '%%1', '%[5]s')",
		id17("task", task), task, id17("pane", pane), pane, at17("08:00"))
}

// event17 inserts an event at hhmm. An empty taskID, repo, actorTask or
// actorPane is NULL.
func event17(hhmm, kind, task, taskID, repo, actor, actorTask, actorPane string) string {
	return fmt.Sprintf(`INSERT INTO event (at, kind, task, task_id, repo, actor, actor_task, actor_pane)
		VALUES ('%s', '%s', '%s', NULLIF('%s', ''), NULLIF('%s', ''), '%s', NULLIF('%s', ''), NULLIF('%s', ''))`,
		at17(hhmm), kind, task, taskID, repo, actor, actorTask, actorPane)
}

// worktree17 inserts worktree key, of repo, as a member of task.
func worktree17(key, repo, task string) string {
	return fmt.Sprintf(`INSERT INTO worktree (id, display_id, repo, repo_name, name, path, created_at)
		VALUES ('%[1]s', '%08[2]s', 'github.com/x/%[3]s', '%[3]s', '%[4]s', '/t/%[4]s/%[3]s', '%[5]s');
		INSERT INTO task_member (worktree_id, task_id) VALUES ('%[1]s', '%[6]s')`,
		id17("worktree", key), key, repo, task, at17("09:00"), id17("task", task))
}

// parents maps each task's key to its parent's key, or "" for none.
func parents(t *testing.T, st *Store) map[string]string {
	t.Helper()
	return readPairs(t, st.DB, "SELECT substr(id, 11), COALESCE(substr(parent_id, 11), '') FROM task")
}

func TestMigration17Schema(t *testing.T) {
	p := testPath(t)
	openAt(t, p, 16).Close()
	st := openAt(t, p, 17)
	defer st.Close()

	id, display := "id|TEXT|0||1", "display_id|TEXT|1||0"
	wantColumns(t, st.DB, "task", []string{id, display,
		"name|TEXT|1||0", "folder|TEXT|1||0", "about|TEXT|0||0", "migrate_rebuild|INTEGER|1|0|0",
		"migrate_finish|INTEGER|1|0|0", "migrate_name|TEXT|0||0", "created_at|TEXT|1||0",
		"parent_id|TEXT|0||0", "done_reason|TEXT|0||0", "done_at|TEXT|0||0"})
	wantColumns(t, st.DB, "worktree", []string{id, display,
		"repo|TEXT|1||0", "repo_name|TEXT|1||0", "name|TEXT|1||0", "path|TEXT|1||0", "archived|INTEGER|1|0|0",
		"adopted|INTEGER|1|0|0", "missing|INTEGER|1|0|0", "created_at|TEXT|1||0", "last_activity_at|TEXT|0||0",
		"added_by|TEXT|0||0"})

	fks := readPairs(t, st.DB, `SELECT "from", "table" || '(' || "to" || ') ' || on_delete FROM pragma_foreign_key_list('task')`)
	if want := map[string]string{"parent_id": "task(id) SET NULL"}; fmt.Sprint(fks) != fmt.Sprint(want) {
		t.Errorf("task's foreign keys = %v, want %v", fks, want)
	}
	for _, index := range []string{"task_parent", "pane_tmux_pane"} {
		if !indexExists(st, index) {
			t.Errorf("no index %s", index)
		}
	}

	execAll(t, st, task17("P", "P", "09:00"), task17("C", "C", "10:00"),
		"UPDATE task SET parent_id = '"+id17("task", "P")+"' WHERE id = '"+id17("task", "C")+"'",
		"DELETE FROM task WHERE id = '"+id17("task", "P")+"'")
	if got := parents(t, st); fmt.Sprint(got) != fmt.Sprint(map[string]string{"C": ""}) {
		t.Errorf("after deleting P, parents = %v, want C's parent cleared", got)
	}
	noViolations(t, st)
}

func TestMigration17FindsEachAgentMadeTasksParent(t *testing.T) {
	p := testPath(t)
	st := openAt(t, p, 16)
	P, U, C, R, D, X := id17("task", "P"), id17("task", "U"), id17("task", "C"), id17("task", "R"), id17("task", "D"), id17("task", "X")
	E := id17("task", "E")
	execAll(t, st,
		task17("P", "P", "09:00"), task17("U", "U", "09:10"), task17("C", "C", "10:00"),
		task17("R", "R", "11:00"), task17("D", "D", "12:00"), task17("E", "E", "08:30"),
		pane17("p", "P"),
		// X is removed: only events name it.
		event17("08:00", "task_created", "X", X, "", "user", "", ""),
		// P was called P0 until 11:30.
		event17("09:00", "task_created", "P0", P, "", "user", "", ""),
		event17("09:10", "task_created", "U", U, "", "user", "", ""),
		// C's actor_task is P's later name, which no event before C bears:
		// only its pane finds P.
		event17("10:00", "task_created", "C", C, "", "agent", "P", id17("pane", "p")),
		// R's agent ran in P while it was called P0, in a pane that's gone.
		event17("11:00", "task_created", "R", R, "", "agent", "P0", id17("pane", "gone")),
		event17("11:30", "task_renamed", "P", P, "", "user", "", ""),
		event17("12:00", "task_created", "D", D, "", "agent", "X", ""),
		// E says an agent in P made it, but E is older than P.
		event17("12:30", "task_created", "E", E, "", "agent", "P", id17("pane", "p")))
	st.Close()

	st = openAt(t, p, 17)
	defer st.Close()
	want := map[string]string{"P": "", "U": "", "C": "P", "R": "P", "D": "", "E": ""}
	if got := parents(t, st); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("parents = %v, want %v", got, want)
	}
	noViolations(t, st)
}

func TestMigration17TakesTheParentByItsNameAtTheTime(t *testing.T) {
	p := testPath(t)
	st := openAt(t, p, 16)
	C, X, Y := id17("task", "C"), id17("task", "X"), id17("task", "Y")
	// Y is older than C, so only the name at the time keeps it from being
	// C's parent.
	execAll(t, st,
		task17("Y", "N", "09:45"), task17("C", "C", "10:00"),
		// Removed task X was called N until 09:30.
		event17("09:00", "task_created", "N", X, "", "user", "", ""),
		event17("09:30", "task_renamed", "X1", X, "", "user", "", ""),
		event17("09:45", "task_created", "Y0", Y, "", "user", "", ""),
		event17("10:00", "task_created", "C", C, "", "agent", "N", ""),
		// Y has been called N since 10:30.
		event17("10:30", "task_renamed", "N", Y, "", "user", "", ""))
	st.Close()

	st = openAt(t, p, 17)
	defer st.Close()
	want := map[string]string{"Y": "", "C": ""}
	if got := parents(t, st); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("parents = %v, want %v: C's parent was X, now removed", got, want)
	}
	noViolations(t, st)
}

func TestMigration17RecordsWhoAddedEachWorktree(t *testing.T) {
	p := testPath(t)
	st := openAt(t, p, 16)
	T, P := id17("task", "T"), id17("task", "P")
	paneT, paneP := id17("pane", "pt"), id17("pane", "pp")
	added := func(hhmm, task, taskID, repo, actor, actorTask, actorPane string) string {
		return event17(hhmm, "worktree_added", task, taskID, repo, actor, actorTask, actorPane)
	}
	execAll(t, st,
		task17("P", "P", "08:00"), task17("T", "T", "09:00"),
		pane17("pp", "P"), pane17("pt", "T"),
		event17("08:00", "task_created", "P", P, "", "user", "", ""),
		worktree17("w1", "r1", "T"), worktree17("w2", "r2", "T"), worktree17("w3", "r3", "T"),
		worktree17("w4", "r4", "T"), worktree17("w5", "r5", "T"), worktree17("w6", "r6", "T"),
		worktree17("w7", "r7", "T"), worktree17("w8", "r8", "T"), worktree17("w9", "r9", "T"),
		// w1: T's own agent.
		added("10:00", "T", T, "r1", "agent", "T", paneT),
		// w2: an agent of P, in P's pane.
		added("10:00", "T", T, "r2", "agent", "P", paneP),
		// w3: the user, typing in T's pane.
		added("10:00", "T", T, "r3", "user", "T", paneT),
		// w4: no event of T's; another task added the same repo.
		added("10:00", "P", P, "r4", "agent", "P", paneP),
		// w5: T's agent, then the user.
		added("10:00", "T", T, "r5", "agent", "T", paneT),
		added("11:00", "T", T, "r5", "user", "", ""),
		// w6: T's agent while T was called T0.
		added("10:00", "T0", T, "r6", "agent", "T0", paneT),
		// w7: an agent of a task nothing else names, with no pane.
		added("10:00", "T", T, "r7", "agent", "Z", ""),
		// w8: an agent whose actor_task names another task, in a pane of
		// T's session. Names are unique, so it acted from another task.
		added("10:00", "T", T, "r8", "agent", "T9", paneT),
		// w9: an agent of P with no pane: P's name finds it.
		added("10:00", "T", T, "r9", "agent", "P", ""))
	st.Close()

	st = openAt(t, p, 17)
	defer st.Close()
	for _, c := range []struct {
		worktree, kind, taskID, pane string
		keys                         int
	}{
		{"w1", "agent", T, paneT, 3},
		{"w2", "agent", P, paneP, 3},
		{"w3", "user", "", "", 1},
		{"w5", "user", "", "", 1},
		{"w6", "agent", T, paneT, 3},
		{"w7", "agent", "", "", 1},
		{"w8", "agent", "", paneT, 2},
		{"w9", "agent", P, "", 2},
	} {
		var kind, taskID, pane sql.NullString
		var keys int
		if err := st.DB.QueryRow(`SELECT added_by ->> '$.kind', added_by ->> '$.task_id', added_by ->> '$.pane',
			(SELECT COUNT(*) FROM json_each(added_by)) FROM worktree WHERE id = ?`, id17("worktree", c.worktree)).
			Scan(&kind, &taskID, &pane, &keys); err != nil {
			t.Fatal(err)
		}
		if kind.String != c.kind || taskID.String != c.taskID || pane.String != c.pane || keys != c.keys {
			t.Errorf("%s's added_by: kind %q, task_id %q, pane %q, %d keys; want %q, %q, %q, %d keys",
				c.worktree, kind.String, taskID.String, pane.String, keys, c.kind, c.taskID, c.pane, c.keys)
		}
	}
	var addedBy sql.NullString
	if err := st.DB.QueryRow("SELECT added_by FROM worktree WHERE id = ?", id17("worktree", "w4")).Scan(&addedBy); err != nil || addedBy.Valid {
		t.Errorf("w4's added_by = %v, %v; want NULL", addedBy, err)
	}
	noViolations(t, st)
}

// Of two events at the same time, the one with the higher id is the newer.
// Each pair below is written in both orders, so the test fails if the
// earlier event won the tie in any of migration 17's three lookups.
func TestMigration17BreaksTiesByTheLaterEvent(t *testing.T) {
	p := testPath(t)
	st := openAt(t, p, 16)
	P, X, Y, T := id17("task", "P"), id17("task", "X"), id17("task", "Y"), id17("task", "T")
	paneP := id17("pane", "p")
	created := func(task, taskID, actor, actorTask, actorPane string) string {
		return event17("10:00", "task_created", task, taskID, "", actor, actorTask, actorPane)
	}
	added := func(repo, actor, actorTask, actorPane string) string {
		return event17("10:00", "worktree_added", "T", T, repo, actor, actorTask, actorPane)
	}
	execAll(t, st,
		task17("P", "P", "08:00"), task17("X", "X", "08:00"), task17("Y", "Y", "08:00"), task17("T", "T", "08:00"),
		task17("C1", "C1", "10:00"), task17("C2", "C2", "10:00"), task17("C3", "C3", "10:00"), task17("C4", "C4", "10:00"),
		pane17("p", "P"),
		worktree17("w1", "r1", "T"), worktree17("w2", "r2", "T"),
		// The newest task_created decides the parent: C1's is the user's,
		// C2's an agent's in P.
		created("C1", id17("task", "C1"), "agent", "P", paneP),
		created("C1", id17("task", "C1"), "user", "", ""),
		created("C2", id17("task", "C2"), "user", "", ""),
		created("C2", id17("task", "C2"), "agent", "P", paneP),
		// N was X's name, then Y's, at the same time; M was Y's, then X's.
		event17("09:00", "task_renamed", "N", X, "", "user", "", ""),
		event17("09:00", "task_renamed", "N", Y, "", "user", "", ""),
		event17("09:00", "task_renamed", "M", Y, "", "user", "", ""),
		event17("09:00", "task_renamed", "M", X, "", "user", "", ""),
		created("C3", id17("task", "C3"), "agent", "N", ""),
		created("C4", id17("task", "C4"), "agent", "M", ""),
		// The newest worktree_added decides added_by: w1's is the user's,
		// w2's an agent's in P.
		added("r1", "agent", "P", paneP),
		added("r1", "user", "", ""),
		added("r2", "user", "", ""),
		added("r2", "agent", "P", paneP))
	st.Close()

	st = openAt(t, p, 17)
	defer st.Close()
	got := parents(t, st)
	for child, want := range map[string]string{"C1": "", "C2": "P", "C3": "Y", "C4": "X"} {
		if got[child] != want {
			t.Errorf("%s's parent = %q, want %q", child, got[child], want)
		}
	}
	addedBy := readPairs(t, st.DB, "SELECT substr(id, 15), COALESCE(added_by, '') FROM worktree")
	want := map[string]string{"w1": `{"kind":"user"}`, "w2": `{"kind":"agent","task_id":"` + P + `","pane":"` + paneP + `"}`}
	if fmt.Sprint(addedBy) != fmt.Sprint(want) {
		t.Errorf("added_by = %v, want %v", addedBy, want)
	}
	noViolations(t, st)
}

// pending18 inserts a pending notification in pane key, owned by agent key
// or by the setup run whose id is run. An empty agent or run is NULL.
func pending18(agent, run, pane string) string {
	return fmt.Sprintf(`INSERT INTO pending_notification (agent_id, setup_run_id, pane_id, status_since, due_at)
		VALUES (NULLIF('%s', 'qid::agent:'), NULLIF('%s', ''), '%s', '%s', '%s')`,
		id17("agent", agent), run, id17("pane", pane), at17("10:00"), at17("10:01"))
}

// pendings maps each pending notification's pane key to its owner: agent
// key, or run and the setup run's id.
func pendings(t *testing.T, st *Store) map[string]string {
	t.Helper()
	return readPairs(t, st.DB, `SELECT substr(pane_id, 11), COALESCE(substr(agent_id, 12), 'run ' || setup_run_id)
		FROM pending_notification`)
}

func TestMigration18Schema(t *testing.T) {
	p := testPath(t)
	openAt(t, p, 17).Close()
	st := openAt(t, p, 18)
	defer st.Close()

	wantColumns(t, st.DB, "pending_notification", []string{
		"agent_id|TEXT|0||0", "setup_run_id|INTEGER|0||0", "pane_id|TEXT|1||0",
		"status_since|TEXT|1||0", "due_at|TEXT|1||0"})
	fks := readPairs(t, st.DB, `SELECT "from", "table" || '(' || "to" || ') ' || on_delete
		FROM pragma_foreign_key_list('pending_notification')`)
	wantFKs := map[string]string{
		"agent_id":     "agent(id) CASCADE",
		"setup_run_id": "setup_run(id) CASCADE",
		"pane_id":      "pane(id) CASCADE",
	}
	if fmt.Sprint(fks) != fmt.Sprint(wantFKs) {
		t.Errorf("pending_notification's foreign keys = %v, want %v", fks, wantFKs)
	}
	if !indexExists(st, "pending_notification_due") {
		t.Error("no index pending_notification_due")
	}

	// Task T's panes p, q and r; agent a in p and agent b in r; worktree
	// w's setup run 1 in q.
	newPane := func(key string) string {
		return fmt.Sprintf("INSERT INTO pane (id, display_id, session_id, created_at) VALUES ('%s', '%08s', '%s', '%s')",
			id17("pane", key), key, id17("task", "T"), at17("08:00"))
	}
	newAgent := func(key, pane string) string {
		return fmt.Sprintf("INSERT INTO agent (id, display_id, task_id, pane_id, harness, started_at) VALUES ('%s', '%08s', '%s', '%s', 'claude', '%s')",
			id17("agent", key), key, id17("task", "T"), id17("pane", pane), at17("08:00"))
	}
	execAll(t, st, task17("T", "T", "08:00"), pane17("p", "T"), newPane("q"), newPane("r"),
		newAgent("a", "p"), newAgent("b", "r"), worktree17("w", "repo", "T"),
		"INSERT INTO setup_run (id, worktree_id, started_at, log_path, pane_id) VALUES (1, '"+id17("worktree", "w")+"', '"+at17("09:00")+"', '/l', '"+id17("pane", "q")+"')",
		pending18("a", "", "p"), pending18("", "1", "q"), pending18("b", "", "r"))

	for insert, want := range map[string]string{
		pending18("", "", "p"):   "CHECK constraint failed",
		pending18("a", "1", "p"): "CHECK constraint failed",
		pending18("a", "", "q"):  "UNIQUE constraint failed: pending_notification.agent_id",
		pending18("", "1", "p"):  "UNIQUE constraint failed: pending_notification.setup_run_id",
	} {
		if _, err := st.DB.Exec(insert); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s = %v, want %s", insert, err, want)
		}
	}

	// Deleting a row's agent, setup run or pane deletes the row, and no
	// other. Deleting pane r keeps agent b, whose pane_id is set to NULL.
	for _, step := range []struct{ del, want string }{
		{"DELETE FROM agent WHERE id = '" + id17("agent", "a") + "'", "map[q:run 1 r:b]"},
		{"DELETE FROM setup_run WHERE id = 1", "map[r:b]"},
		{"DELETE FROM pane WHERE id = '" + id17("pane", "r") + "'", "map[]"},
	} {
		execAll(t, st, step.del)
		if got := fmt.Sprint(pendings(t, st)); got != step.want {
			t.Errorf("after %s, pending notifications = %s, want %s", step.del, got, step.want)
		}
	}
	if n := count(t, st, "agent"); n != 1 {
		t.Errorf("%d agents left, want b", n)
	}
	noViolations(t, st)
}

// run19 inserts workflow run key, of task, in state.
func run19(key, task, state string) string {
	return fmt.Sprintf(`INSERT INTO workflow_run (id, display_id, workflow, version, task_id, task, caller, state, started_at, updated_at)
		VALUES ('%s', '%08s', 'add', 1, '%s', '%s', '{"kind":"user"}', '%s', '%s', '%s')`,
		id17("run", key), key, id17("task", task), task, state, at17("09:00"), at17("09:00"))
}

// activity19 inserts run key's activity seq, of kind.
func activity19(run string, seq int, kind string) string {
	return fmt.Sprintf(`INSERT INTO workflow_activity (run_id, seq, name, kind, state)
		VALUES ('%s', %d, 'step%d', '%s', 'pending')`, id17("run", run), seq, seq, kind)
}

// lock19 gives task's lock to run key.
func lock19(task, run string) string {
	return fmt.Sprintf("INSERT INTO workflow_lock (key, run_id) VALUES ('%s', '%s')", id17("task", task), id17("run", run))
}

func TestMigration19AddsTheWorkflowTables(t *testing.T) {
	p := testPath(t)
	st := openAt(t, p, 18)
	execAll(t, st, task17("T", "T", "08:00"), event17("08:00", "task_created", "T", id17("task", "T"), "", "user", "", ""))
	st.Close()

	st, err := openAtPath(p, 19)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	before := filepath.Join(BackupDir(p), "wisp-before-19.db")
	if n, _ := schemaOf(t, before); n != 18 {
		t.Errorf("wisp-before-19.db is at migration %d, want 18", n)
	}

	wantColumns(t, st.DB, "workflow_run", []string{
		"id|TEXT|0||1", "display_id|TEXT|1||0",
		"workflow|TEXT|1||0", "version|INTEGER|1||0",
		"task_id|TEXT|1||0", "task|TEXT|1||0",
		"input|TEXT|0||0", "caller|TEXT|1||0", "env|TEXT|0||0",
		"state|TEXT|1||0", "pivot|INTEGER|0||0", "reason|TEXT|0||0", "parked_seq|INTEGER|0||0", "error|TEXT|0||0",
		"makes_task|INTEGER|1|0|0",
		"owner_pid|INTEGER|0||0", "owner_started|TEXT|0||0", "epoch|INTEGER|1|0|0", "cancel|INTEGER|1|0|0", "undo|INTEGER|1|0|0",
		"started_at|TEXT|1||0", "updated_at|TEXT|1||0", "ended_at|TEXT|0||0"})
	wantColumns(t, st.DB, "workflow_activity", []string{
		"run_id|TEXT|1||1", "seq|INTEGER|1||2", "name|TEXT|1||0", "kind|TEXT|1||0", "args|TEXT|0||0",
		"state|TEXT|1||0", "attempts|INTEGER|1|0|0", "output|TEXT|0||0", "error|TEXT|0||0",
		"started_at|TEXT|0||0", "finished_at|TEXT|0||0"})
	wantColumns(t, st.DB, "workflow_lock", []string{"key|TEXT|0||1", "run_id|TEXT|1||0"})
	if !columnExists(st, "event", "run_id") {
		t.Error("event has no run_id")
	}
	var runID sql.NullString
	if err := st.DB.QueryRow("SELECT run_id FROM event").Scan(&runID); err != nil || runID.Valid {
		t.Errorf("the old event's run_id = %v, %v; want NULL", runID, err)
	}
	for _, table := range []string{"workflow_activity", "workflow_lock"} {
		fks := readPairs(t, st.DB, `SELECT "from", "table" || '(' || "to" || ') ' || on_delete
			FROM pragma_foreign_key_list('`+table+`')`)
		if want := "map[run_id:workflow_run(id) CASCADE]"; fmt.Sprint(fks) != want {
			t.Errorf("%s's foreign keys = %v, want %s", table, fks, want)
		}
	}

	execAll(t, st, run19("r", "T", "running"), activity19("r", 1, "local"), lock19("T", "r"))
	for insert, want := range map[string]string{
		strings.Replace(run19("x", "T", "running"), "qid::run:", "qid::task:", 1): "CHECK constraint failed",
		run19("x", "T", "sleeping"):                                              "CHECK constraint failed",
		strings.Replace(run19("x", "T", "running"), "'0000000x'", "'x'", 1):      "CHECK constraint failed",
		activity19("r", 2, "remote"):                                             "CHECK constraint failed",
		strings.Replace(activity19("r", 2, "local"), "'pending'", "'asleep'", 1): "CHECK constraint failed",
		activity19("r", 1, "local"):                                              "UNIQUE constraint failed",
		lock19("T", "r"):                                                         "UNIQUE constraint failed",
		activity19("gone", 1, "local"):                                           "FOREIGN KEY constraint failed",
		// One unfinished run per task; unfinished is exactly a NULL ended_at.
		run19("x", "T", "parked"):    "UNIQUE constraint failed",
		run19("y", "U", "completed"): "CHECK constraint failed",
		ended19("z", "U", "running"): "CHECK constraint failed",
	} {
		if _, err := st.DB.Exec(insert); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s = %v, want %s", insert, err, want)
		}
	}
	// An ended run doesn't count against its task's one unfinished run.
	execAll(t, st, ended19("e", "T", "failed"), run19("f", "U", "running"))
	var where string
	if err := st.DB.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'index' AND name = 'workflow_run_unfinished_task'`).
		Scan(&where); err != nil || !strings.Contains(where, "WHERE ended_at IS NULL") {
		t.Errorf("workflow_run_unfinished_task = %q, %v; want a partial index on unfinished runs", where, err)
	}
	noViolations(t, st)
}

// ended19 inserts workflow run key, of task, in state, ended.
func ended19(key, task, state string) string {
	return strings.Replace(strings.Replace(run19(key, task, state), "started_at, updated_at)", "started_at, updated_at, ended_at)", 1),
		"')", "', '"+at17("09:30")+"')", 1)
}

// A run outlives its task (task_id has no foreign key); deleting the run
// deletes its activities and its lock, and no other run's.
func TestDeletingARunDeletesItsActivitiesAndLock(t *testing.T) {
	st := openAt(t, testPath(t), 19)
	defer st.Close()
	execAll(t, st, task17("T", "T", "08:00"),
		run19("r", "T", "running"), activity19("r", 1, "local"), activity19("r", 2, "checked"), lock19("T", "r"),
		run19("s", "U", "parked"), activity19("s", 1, "unchecked"), lock19("U", "s"),
		"DELETE FROM task WHERE id = '"+id17("task", "T")+"'")
	if n := count(t, st, "workflow_run"); n != 2 {
		t.Errorf("%d runs after their task was deleted, want 2", n)
	}
	execAll(t, st, "DELETE FROM workflow_run WHERE id = '"+id17("run", "r")+"'")
	for table, want := range map[string]int{"workflow_run": 1, "workflow_activity": 1, "workflow_lock": 1} {
		if n := count(t, st, table); n != want {
			t.Errorf("%s has %d rows, want %d: run s's", table, n, want)
		}
	}
	noViolations(t, st)
}

// task19 inserts a task at 19, with a real qid (n) and its display id,
// and its migrate progress: rebuild, finish and name ("" for NULL).
func task19(n uint64, name, folder string, rebuild, finish bool, migrateName string) (qid.Qid, string) {
	id := qidtest.ID[qid.Task](n).Qid()
	return id, fmt.Sprintf(`INSERT INTO task (id, display_id, name, folder, migrate_rebuild, migrate_finish, migrate_name, created_at)
		VALUES ('%s', '%s', '%s', '%s', %t, %t, NULLIF('%s', ''), '%s')`,
		id, id.DisplayID(), name, folder, rebuild, finish, migrateName, at17("08:00"))
}

// Migration 20 turns each task's migrate progress into a parked migrate
// run (Decision 21), locks the task with it, and drops the three
// columns. A run's qid is the run's own, made from the task's display id
// and the migration's time (finding 31). A task with no progress gets no
// run, and nor does one an unfinished run holds already.
func TestMigration20ConvertsTheProgressColumns(t *testing.T) {
	p := testPath(t)
	st := openAt(t, p, 19)
	a, insertA := task19(1, "A", "/t/A", true, true, "")                    // finish, rebuild: records moved
	e, insertE := task19(5, "E", "/t/E", false, true, "E")                  // finish, no session ran
	b, insertB := task19(2, "backend/B", "/old/backend/B", true, false, "") // rebuild only, a lone worktree
	c, insertC := task19(3, "C", "/old/C", false, false, "C2")              // name only
	d, insertD := task19(4, "D", "/old/D", false, false, "")                // none
	f, insertF := task19(6, "F", "/old/F", true, false, "F")                // held by an unfinished run of its own
	g, insertG := task19(7, "G", "/old/G", false, true, "")                 // its lock held by another task's run
	w := qidtest.ID[qid.Worktree](1).Qid()
	execAll(t, st, insertA, insertE, insertB, insertC, insertD, insertF, insertG,
		run19("g", "Z", "parked"),
		fmt.Sprintf("INSERT INTO workflow_lock (key, run_id) VALUES ('%s', '%s')", g, id17("run", "g")),
		fmt.Sprintf(`INSERT INTO worktree (id, display_id, repo, repo_name, name, path, created_at)
			VALUES ('%s', '%s', 'github.com/acme/backend', 'backend', 'B', '/old/backend/B', '%s')`, w, w.DisplayID(), at17("08:00")),
		fmt.Sprintf(`INSERT INTO task_member (worktree_id, task_id) VALUES ('%s', '%s')`, w, b),
		strings.NewReplacer("'"+id17("task", "F")+"'", "'"+string(f)+"'").Replace(run19("f", "F", "parked")),
		fmt.Sprintf("INSERT INTO workflow_lock (key, run_id) VALUES ('%s', '%s')", f, id17("run", "f")))
	st.Close()

	st, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	if n, _ := schemaOf(t, preMigrationBackup(p)); n != 19 {
		t.Errorf("the backup before migrating is at migration %d, want 19", n)
	}
	for _, col := range []string{"migrate_rebuild", "migrate_finish", "migrate_name"} {
		if columnExists(st, "task", col) {
			t.Errorf("task still has %s", col)
		}
	}
	const reason = "converted from a wisp migrate that was cut short"
	plan := "stop:checked,move:checked,repair:checked,links:unchecked,records:local,settings:checked,rebuild:checked"
	for _, want := range []struct {
		task      qid.Qid
		name      string // the input's name
		parkedSeq int
		states    string
		stop      string // stop's output
	}{
		{a, "A", 6, "done,done,done,done,done,pending,pending", `{"stopped":true}`},
		{e, "E", 6, "done,done,done,done,done,pending,pending", `{"stopped":false}`},
		{b, "B", 2, "done,pending,pending,pending,pending,pending,pending", `{"stopped":true}`},
		{c, "C2", 1, "pending,pending,pending,pending,pending,pending,pending", ""},
	} {
		var id, display, workflow, input, caller, state, gotReason, started, updated string
		var version, pivot, parkedSeq, epoch, cancel, undo int
		var env, owner, ended sql.NullString
		err := st.DB.QueryRow(`SELECT id, display_id, workflow, version, input, caller, env, state, pivot, reason, parked_seq,
				owner_pid, epoch, cancel, undo, started_at, updated_at, ended_at
			FROM workflow_run WHERE task_id = ?`, string(want.task)).
			Scan(&id, &display, &workflow, &version, &input, &caller, &env, &state, &pivot, &gotReason, &parkedSeq,
				&owner, &epoch, &cancel, &undo, &started, &updated, &ended)
		if err != nil {
			t.Fatalf("the run of %s: %v", want.name, err)
		}
		q, err := qid.Parse(id)
		if err != nil || q.Entity() != "run" || display != want.task.DisplayID() {
			t.Errorf("%s's run is %s (%v), display id %s; want a run qid with the task's display id %s", want.name, id, err, display, want.task.DisplayID())
		}
		if workflow != "migrate" || version != 1 || state != "parked" || pivot != 5 || gotReason != reason || parkedSeq != want.parkedSeq {
			t.Errorf("%s's run is %s v%d %s, pivot %d, reason %q, parked at %d; want migrate v1 parked, pivot 5, reason %q, parked at %d",
				want.name, workflow, version, state, pivot, gotReason, parkedSeq, reason, want.parkedSeq)
		}
		if wantInput := fmt.Sprintf(`{"task_id":"%s","name":"%s"}`, want.task, want.name); input != wantInput {
			t.Errorf("%s's input = %s, want %s", want.name, input, wantInput)
		}
		if caller != `{"kind":"user"}` || env.Valid || owner.Valid || ended.Valid || epoch != 0 || cancel != 0 || undo != 0 {
			t.Errorf("%s's run: caller %s, env %v, owner %v, ended %v, epoch %d, cancel %d, undo %d; want the user, no env, owner or end, all 0",
				want.name, caller, env, owner, ended, epoch, cancel, undo)
		}
		if _, err := time.Parse(time.RFC3339Nano, started); err != nil || started != updated {
			t.Errorf("%s's run started %q, updated %q (%v); want one time", want.name, started, updated, err)
		}
		var names, states string
		var stop sql.NullString
		if err := st.DB.QueryRow(`SELECT group_concat(name || ':' || kind, ','), group_concat(state, ','),
				(SELECT output FROM workflow_activity WHERE run_id = ? AND seq = 1)
			FROM (SELECT * FROM workflow_activity WHERE run_id = ? ORDER BY seq)`, id, id).Scan(&names, &states, &stop); err != nil {
			t.Fatal(err)
		}
		if names != plan || states != want.states || stop.String != want.stop {
			t.Errorf("%s's activities = %s %s, stop's output %q; want %s %s, %q", want.name, names, states, stop.String, plan, want.states, want.stop)
		}
		var lock string
		if err := st.DB.QueryRow("SELECT run_id FROM workflow_lock WHERE key = ?", string(want.task)).Scan(&lock); err != nil || lock != id {
			t.Errorf("%s's lock is held by %q (%v), want its run %s", want.name, lock, err, id)
		}
	}
	for _, none := range []qid.Qid{d} {
		var n int
		if err := st.DB.QueryRow("SELECT count(*) FROM workflow_run WHERE task_id = ?", string(none)).Scan(&n); err != nil || n != 0 {
			t.Errorf("D has %d runs (%v), want none", n, err)
		}
	}
	// A task another unfinished run holds keeps that run, and gets an
	// ended migrate run as a trace of the progress dropped, holding nothing.
	for _, want := range []struct {
		task       qid.Qid
		name, lock string // the input's name, and the run that holds its lock
		progress   string
	}{
		{f, "F", id17("run", "f"), `rebuild, name "F"`},
		{g, "G", id17("run", "g"), "finish"},
	} {
		var id, display, state, input, gotReason, ended string
		var parkedSeq sql.NullInt64
		err := st.DB.QueryRow(`SELECT id, display_id, state, input, reason, parked_seq, ended_at
			FROM workflow_run WHERE task_id = ? AND workflow = 'migrate'`, string(want.task)).
			Scan(&id, &display, &state, &input, &gotReason, &parkedSeq, &ended)
		if err != nil {
			t.Fatalf("%s's trace: %v", want.name, err)
		}
		wantReason := "not converted: another unfinished run held the task, so the progress of a wisp migrate cut short (" +
			want.progress + ") was dropped; backups/wisp-before-20.db keeps it"
		if state != "cancelled" || ended == "" || parkedSeq.Valid || gotReason != wantReason || display != want.task.DisplayID() {
			t.Errorf("%s's trace is %s, ended %q, parked at %v, display id %s, reason %q; want cancelled, ended, not parked, %s, %q",
				want.name, state, ended, parkedSeq, display, gotReason, want.task.DisplayID(), wantReason)
		}
		if wantInput := fmt.Sprintf(`{"task_id":"%s","name":"%s"}`, want.task, want.name); input != wantInput {
			t.Errorf("%s's trace's input = %s, want %s", want.name, input, wantInput)
		}
		// Its progress is in its reason alone: a cancelled run did nothing.
		var states string
		var outputs int
		if err := st.DB.QueryRow(`SELECT group_concat(state, ','), count(output) FROM (SELECT * FROM workflow_activity WHERE run_id = ? ORDER BY seq)`, id).
			Scan(&states, &outputs); err != nil || states != "pending,pending,pending,pending,pending,pending,pending" || outputs != 0 {
			t.Errorf("%s's trace's activities are %s with %d outputs (%v), want seven pending, none", want.name, states, outputs, err)
		}
		var lock string
		if err := st.DB.QueryRow("SELECT run_id FROM workflow_lock WHERE key = ?", string(want.task)).Scan(&lock); err != nil || lock != want.lock {
			t.Errorf("%s's lock is held by %q (%v), want %s still", want.name, lock, err, want.lock)
		}
	}
	if n := count(t, st, "workflow_run"); n != 8 {
		t.Errorf("%d runs, want 8: four converted, the two that held F and G, and their traces", n)
	}
	noViolations(t, st)
}

// A database behind this build is refused with a conflict that says what to
// run, and is left as it was, byte for byte: no migration, no backup, not
// even its journal mode.
func TestOpenCurrentRefusesADatabaseBehind(t *testing.T) {
	p := testPath(t)
	st, err := openAtPath(p, 19)
	if err != nil {
		t.Fatal(err)
	}
	// As sqlite3 leaves a database it made: not in WAL mode.
	if _, err := st.DB.Exec("PRAGMA journal_mode = DELETE"); err != nil {
		t.Fatal(err)
	}
	st.Close()
	before, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}

	got, err := OpenCurrent(p)
	if err == nil {
		got.Close()
		t.Fatal("OpenCurrent opened a database at 19")
	}
	want := fmt.Sprintf("wisp.db is at schema 19; this wisp needs %d: wisp daemon status", Schema())
	if errs.CodeOf(err) != errs.Conflict || err.Error() != want {
		t.Errorf("err = %v (code %q), want conflict %q", err, errs.CodeOf(err), want)
	}
	var behind *BehindError
	if !errors.As(err, &behind) || behind.At != 19 || behind.Needs != Schema() {
		t.Errorf("err = %#v, want a *BehindError at 19 needing %d", err, Schema())
	}
	if after, err := os.ReadFile(p); err != nil || string(after) != string(before) {
		t.Errorf("OpenCurrent changed the database (%v)", err)
	}
	if n, _ := schemaOf(t, p); n != 19 {
		t.Errorf("the database is at %d after OpenCurrent, want 19", n)
	}
	if _, err := os.Stat(filepath.Join(BackupDir(p), "wisp-before-20.db")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("OpenCurrent made a backup before migrating: %v", err)
	}
}

// No database at all is as far behind as one can be, and OpenCurrent
// doesn't make one.
func TestOpenCurrentRefusesNoDatabaseAndMakesNone(t *testing.T) {
	p := testPath(t)
	_, err := OpenCurrent(p)
	want := fmt.Sprintf("wisp.db is at schema 0; this wisp needs %d: wisp daemon status", Schema())
	if errs.CodeOf(err) != errs.Conflict || err == nil || err.Error() != want {
		t.Errorf("err = %v (code %q), want conflict %q", err, errs.CodeOf(err), want)
	}
	if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("OpenCurrent made %s: %v", p, err)
	}
}

func TestOpenCurrentOpensACurrentDatabase(t *testing.T) {
	p := testPath(t)
	st, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	st.Close()

	st, err = OpenCurrent(p)
	if err != nil {
		t.Fatalf("OpenCurrent: %v", err)
	}
	defer st.Close()
	if _, err := st.DB.Exec("INSERT INTO task (id, display_id, name, folder, created_at) VALUES ('qid::task:01a25518-857b-77ed-8d33-7757ed0d3377', 'k7wq2m3x', 'a', '/a', 'now')"); err != nil {
		t.Errorf("writing through OpenCurrent's store: %v", err)
	}
	var fk int
	if err := st.DB.QueryRow("PRAGMA foreign_keys").Scan(&fk); err != nil || fk != 1 {
		t.Errorf("foreign_keys = %d (%v), want Open's settings", fk, err)
	}
}

// A database a newer build migrated is refused as Open refuses it.
func TestOpenCurrentRefusesADatabaseAheadAsOpenDoes(t *testing.T) {
	p := testPath(t)
	st, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec("INSERT INTO migration (id, name, applied_at) VALUES (999, 'newer', 'now')"); err != nil {
		t.Fatal(err)
	}
	st.Close()

	_, openErr := Open(p)
	_, currentErr := OpenCurrent(p)
	if openErr == nil || currentErr == nil || currentErr.Error() != openErr.Error() {
		t.Errorf("OpenCurrent = %v, want Open's %v", currentErr, openErr)
	}
}

func TestSchemaIsWhatOpenMigratesTo(t *testing.T) {
	st, err := Open(testPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var newest int
	if err := st.DB.QueryRow("SELECT MAX(id) FROM migration").Scan(&newest); err != nil {
		t.Fatal(err)
	}
	if Schema() != newest {
		t.Errorf("Schema() = %d, want %d, the newest migration Open applied", Schema(), newest)
	}
}

// OpenCurrent's connections open the file read-write but never create it:
// one that went between its check and its open isn't made again, empty.
func TestOpenCurrentsConnectionsNeverMakeTheFile(t *testing.T) {
	p := testPath(t)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", currentDSN(p))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Ping(); err == nil {
		t.Error("a connection opened a missing database")
	}
	if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the connection made %s: %v", p, err)
	}
}

// OpenCurrent only reads: it opens while another wisp holds the write lock,
// without waiting for it.
func TestOpenCurrentReadsWithoutTheWriteLock(t *testing.T) {
	p := testPath(t)
	writer, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	tx, err := writer.DB.Begin() // BEGIN IMMEDIATE: the write lock
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()

	st, err := OpenCurrent(p)
	if err != nil {
		t.Fatalf("OpenCurrent while another holds the write lock: %v", err)
	}
	st.Close()
}

func TestMigration21AddsTokenHash(t *testing.T) {
	p := testPath(t)
	st := openAt(t, p, 20)
	a := qidtest.ID[qid.Agent](1)
	execAll(t, st, task17("T", "T", "08:00"), fmt.Sprintf(
		`INSERT INTO agent (id, display_id, task_id, harness, started_at) VALUES ('%s', '%s', '%s', 'claude', '%s')`,
		a, a.DisplayID(), id17("task", "T"), at17("08:00")))
	st.Close()

	st = openAt(t, p, 21)
	defer st.Close()

	if n, _ := schemaOf(t, filepath.Join(BackupDir(p), "wisp-before-21.db")); n != 20 {
		t.Errorf("wisp-before-21.db is at migration %d, want 20", n)
	}
	if !columnExists(st, "agent", "token_hash") {
		t.Fatal("agent has no token_hash")
	}
	var hash sql.NullString
	if err := st.DB.QueryRow(`SELECT token_hash FROM agent WHERE id = ?`, string(a)).Scan(&hash); err != nil {
		t.Fatal(err)
	}
	if hash.Valid {
		t.Errorf("an existing agent's token_hash = %q, want NULL", hash.String)
	}
}

func TestTwoAgentsCantShareAHash(t *testing.T) {
	st, err := Open(testPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	execAll(t, st, task17("T", "T", "08:00"))
	insert := func(n uint64, hash string) error {
		a := qidtest.ID[qid.Agent](n)
		_, err := st.DB.Exec(`INSERT INTO agent (id, display_id, task_id, harness, started_at, token_hash) VALUES (?, ?, ?, 'claude', ?, NULLIF(?, ''))`,
			string(a), a.DisplayID(), id17("task", "T"), at17("08:00"), hash)
		return err
	}
	if err := insert(1, "aa"); err != nil {
		t.Fatal(err)
	}
	if err := insert(2, "aa"); err == nil {
		t.Error("a second agent took the first one's token_hash")
	}
	// Agents with no hash don't collide.
	if err := insert(3, ""); err != nil {
		t.Error(err)
	}
	if err := insert(4, ""); err != nil {
		t.Errorf("two agents with no token_hash: %v", err)
	}
}

// oldEvent is an event row as migration 21 has it. An empty field is NULL.
type oldEvent struct {
	id                                             int64
	hhmm, kind, task, taskID, repo                 string
	actor, actorTask, actorPane, detail, runID, at string // at overrides hhmm
}

func (e oldEvent) insert() string {
	at := e.at
	if at == "" {
		at = at17(e.hhmm)
	}
	q := func(s string) string {
		if s == "" {
			return "NULL"
		}
		return "'" + strings.ReplaceAll(s, "'", "''") + "'"
	}
	return fmt.Sprintf(`INSERT INTO event (id, at, kind, task, task_id, repo, actor, actor_task, actor_pane, detail, run_id)
		VALUES (%d, %s, %s, '%s', %s, %s, %s, %s, %s, %s, %s)`,
		e.id, q(at), q(e.kind), strings.ReplaceAll(e.task, "'", "''"), q(e.taskID), q(e.repo), q(e.actor),
		q(e.actorTask), q(e.actorPane), q(e.detail), q(e.runID))
}

// newEvent is an event row as migration 22 makes it, its JSON read back.
type newEvent struct {
	id, typ, partition, producedAt string
	seq, schema                    int64
	payload, source                map[string]any
}

func readEvents(t *testing.T, st *Store) []newEvent {
	t.Helper()
	return readEventsWhere(t, st, "1")
}

// readEventsWhere reads the events where holds, in seq order.
func readEventsWhere(t *testing.T, st *Store, where string) []newEvent {
	t.Helper()
	rows, err := st.DB.Query(`SELECT id, seq, type, schema, partition_key, payload, produced_at, source FROM event WHERE ` + where + ` ORDER BY seq`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []newEvent
	for rows.Next() {
		var e newEvent
		var payload, source string
		if err := rows.Scan(&e.id, &e.seq, &e.typ, &e.schema, &e.partition, &payload, &e.producedAt, &source); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(payload), &e.payload); err != nil {
			t.Fatalf("event %d's payload %q: %v", e.seq, payload, err)
		}
		if err := json.Unmarshal([]byte(source), &e.source); err != nil {
			t.Fatalf("event %d's source %q: %v", e.seq, source, err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// eventIDPattern is a qid of an event.
var eventIDPattern = regexp.MustCompile(`^qid::event:[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

// Migration 22 rebuilds event as the design's envelope (Decision 17), one
// row per old row: seq is the old id, type the old kind, payload the old
// detail with task, task_id and repo added, and source who wrote it, with
// the agent open in the actor's pane at the time when the actor was an
// agent (F19). Each key is left out when it has no value.
func TestMigration22ConvertsEveryEvent(t *testing.T) {
	p := testPath(t)
	st := openAt(t, p, 21)
	tk, pane, run := id17("task", "T"), id17("pane", "P"), qidtest.ID[qid.Run](1).Qid()
	ended, open := qidtest.ID[qid.Agent](1), qidtest.ID[qid.Agent](2)
	agent := func(a qid.Of[qid.Agent], started, endedAt string) string {
		end := "NULL"
		if endedAt != "" {
			end = "'" + at17(endedAt) + "'"
		}
		return fmt.Sprintf(`INSERT INTO agent (id, display_id, task_id, pane_id, harness, started_at, ended_at)
			VALUES ('%s', '%s', '%s', '%s', 'claude', '%s', %s)`, a, a.DisplayID(), tk, pane, at17(started), end)
	}
	execAll(t, st, task17("T", "T", "08:00"), pane17("P", "T"),
		// The pane's agents: one from 08:00 to 09:00, none until 09:30, then one still open.
		agent(ended, "08:00", "09:00"), agent(open, "09:30", ""))

	// One of each of the 14 kinds. The ids skip, and the times don't follow
	// them, so seq can only be the old id.
	olds := []oldEvent{
		{id: 3, hhmm: "08:10", kind: "task_created", task: "T", taskID: tk, actor: "user"},
		{id: 5, hhmm: "08:20", kind: "worktree_added", task: "T", taskID: tk, repo: "backend", actor: "agent", actorTask: "T", actorPane: pane, runID: string(run)},
		{id: 6, hhmm: "09:10", kind: "worktree_removed", task: "T", taskID: tk, repo: "backend", actor: "agent", actorTask: "T", actorPane: pane},
		{id: 8, hhmm: "09:40", kind: "task_archived", task: "T", taskID: tk, actor: "agent", actorTask: "T", actorPane: pane, runID: string(run)},
		{id: 9, hhmm: "08:30", kind: "task_resumed", task: "T", taskID: tk, actor: "user", actorPane: pane},
		{id: 12, hhmm: "09:50", kind: "task_renamed", task: "T", taskID: tk, actor: "user", detail: `{"from":"T0","to":"T"}`},
		{id: 13, hhmm: "10:00", kind: "task_removed", task: "T", actor: "user"},
		{id: 14, hhmm: "10:01", kind: "setup_finished", task: "T", taskID: tk, repo: "backend", actor: "user", detail: `{"exit":0,"seconds":1.5}`},
		{id: 15, hhmm: "10:02", kind: "about_set", task: "T", taskID: tk, actor: "agent", actorTask: "T", detail: `{"about":"an outcome"}`},
		{id: 16, hhmm: "10:03", kind: "done_marked", task: "T", taskID: tk, actor: "agent", actorTask: "T", actorPane: pane, detail: `{"reason":"merged"}`},
		{id: 17, hhmm: "10:04", kind: "done_cleared", task: "T", taskID: tk, actor: "user"},
		{id: 18, hhmm: "10:05", kind: "hook_blocked", task: "T", taskID: tk, repo: "backend", actor: "agent", actorTask: "T", actorPane: pane,
			detail: `{"event":"PreToolUse","tool":"Edit","hook":"h","repo":"backend","target":"a.go"}`},
		{id: 19, hhmm: "10:06", kind: "router_error", task: "", actor: "agent", detail: `{"event":"PreToolUse","error":"bad input"}`},
		{id: 21, hhmm: "10:07", kind: "migrated", task: "T", taskID: tk, actor: "user", detail: `{"from":"T0","from_folder":"/a","to_folder":"/b"}`},
	}
	for _, e := range olds {
		execAll(t, st, e.insert())
	}
	st.Close()

	st = openAt(t, p, 22)
	defer st.Close()
	if n, _ := schemaOf(t, filepath.Join(BackupDir(p), "wisp-before-22.db")); n != 21 {
		t.Errorf("wisp-before-22.db is at migration %d, want 21", n)
	}

	type obj = map[string]any
	want := []struct {
		partition       string
		payload, source obj
	}{
		{tk, obj{"task": "T", "task_id": tk}, obj{"kind": "user"}},
		{tk, obj{"task": "T", "task_id": tk, "repo": "backend"},
			obj{"kind": "agent", "task": "T", "pane": pane, "run_id": string(run), "agent_id": string(ended)}},
		// No agent was open in the pane at 09:10.
		{tk, obj{"task": "T", "task_id": tk, "repo": "backend"}, obj{"kind": "agent", "task": "T", "pane": pane}},
		{tk, obj{"task": "T", "task_id": tk}, obj{"kind": "agent", "task": "T", "pane": pane, "run_id": string(run), "agent_id": string(open)}},
		// The user acting in an agent's pane is not the agent.
		{tk, obj{"task": "T", "task_id": tk}, obj{"kind": "user", "pane": pane}},
		{tk, obj{"task": "T", "task_id": tk, "from": "T0", "to": "T"}, obj{"kind": "user"}},
		{"", obj{"task": "T"}, obj{"kind": "user"}},
		{tk, obj{"task": "T", "task_id": tk, "repo": "backend", "exit": 0.0, "seconds": 1.5}, obj{"kind": "user"}},
		// An agent with no pane has no agent_id.
		{tk, obj{"task": "T", "task_id": tk, "about": "an outcome"}, obj{"kind": "agent", "task": "T"}},
		{tk, obj{"task": "T", "task_id": tk, "reason": "merged"}, obj{"kind": "agent", "task": "T", "pane": pane, "agent_id": string(open)}},
		{tk, obj{"task": "T", "task_id": tk}, obj{"kind": "user"}},
		{tk, obj{"task": "T", "task_id": tk, "repo": "backend", "event": "PreToolUse", "tool": "Edit", "hook": "h", "target": "a.go"},
			obj{"kind": "agent", "task": "T", "pane": pane, "agent_id": string(open)}},
		// A router error before the router knew the task has no task.
		{"", obj{"event": "PreToolUse", "error": "bad input"}, obj{"kind": "agent"}},
		{tk, obj{"task": "T", "task_id": tk, "from": "T0", "from_folder": "/a", "to_folder": "/b"}, obj{"kind": "user"}},
	}
	got := readEvents(t, st)
	if len(got) != len(olds) {
		t.Fatalf("%d events after migrating, want %d", len(got), len(olds))
	}
	for i, g := range got {
		o, w := olds[i], want[i]
		at, _ := time.Parse(time.RFC3339Nano, at17(o.hhmm))
		if g.seq != o.id || g.typ != o.kind || g.schema != 1 || g.producedAt != at17(o.hhmm) || g.partition != w.partition {
			t.Errorf("%s: seq %d, type %s, schema %d, produced_at %s, partition_key %q; want %d, %s, 1, %s, %q",
				o.kind, g.seq, g.typ, g.schema, g.producedAt, g.partition, o.id, o.kind, at17(o.hhmm), w.partition)
		}
		if !eventIDPattern.MatchString(g.id) || g.id != string(qid.FromSeq[qid.Event](o.id, at)) {
			t.Errorf("%s: id %q, want qid.FromSeq(%d, %s)", o.kind, g.id, o.id, at17(o.hhmm))
		}
		if !reflect.DeepEqual(g.payload, w.payload) {
			t.Errorf("%s: payload %v, want %v", o.kind, g.payload, w.payload)
		}
		if !reflect.DeepEqual(g.source, w.source) {
			t.Errorf("%s: source %v, want %v", o.kind, g.source, w.source)
		}
	}
	// The new rows take seq on from the old ids.
	var top int64
	if err := st.DB.QueryRow("SELECT MAX(seq) FROM event").Scan(&top); err != nil || top != 21 {
		t.Errorf("MAX(seq) = %d (%v), want 21", top, err)
	}
}

// A detail that isn't a JSON object is kept, as text, under "detail"; a
// time that doesn't parse dates the id at the Unix epoch. Neither fails
// the migration (F1).
func TestMigration22KeepsAPlainTextDetail(t *testing.T) {
	p := testPath(t)
	st := openAt(t, p, 21)
	olds := []oldEvent{
		{id: 1, hhmm: "08:00", kind: "about_set", task: "T", actor: "user", detail: "not json"},
		{id: 2, hhmm: "08:01", kind: "about_set", task: "T", actor: "user", detail: `[1,2]`},
		{id: 3, hhmm: "08:02", kind: "about_set", task: "T", actor: "user", detail: `"quoted"`},
		{id: 4, at: "yesterday", kind: "about_set", task: "T", actor: "user", detail: `{"about":"x"}`},
		{id: 5, at: "", hhmm: "08:04", kind: "about_set", task: "T", actor: "user"},
	}
	for _, e := range olds {
		execAll(t, st, e.insert())
	}
	st.Close()

	st, err := Open(p)
	if err != nil {
		t.Fatalf("migrating: %v", err)
	}
	defer st.Close()
	got := readEvents(t, st)
	if len(got) != len(olds) {
		t.Fatalf("%d events, want %d", len(got), len(olds))
	}
	type obj = map[string]any
	for i, want := range []obj{
		{"task": "T", "detail": "not json"},
		{"task": "T", "detail": "[1,2]"},
		{"task": "T", "detail": `"quoted"`},
		{"task": "T", "about": "x"},
		{"task": "T"},
	} {
		if !reflect.DeepEqual(got[i].payload, want) {
			t.Errorf("event %d: payload %v, want %v", got[i].seq, got[i].payload, want)
		}
	}
	if want := string(qid.FromSeq[qid.Event](4, time.Unix(0, 0))); got[3].id != want || got[3].producedAt != "yesterday" {
		t.Errorf("the event at %q: id %s, want %s at the epoch, and its at kept", got[3].producedAt, got[3].id, want)
	}
}

func TestMigration22Schema(t *testing.T) {
	p := testPath(t)
	openAt(t, p, 21).Close()
	st, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	wantColumns(t, st.DB, "event", []string{"id|TEXT|1||1", "seq|INTEGER|1||0", "type|TEXT|1||0",
		"schema|INTEGER|1|1|0", "partition_key|TEXT|1|''|0", "payload|TEXT|1|'{}'|0", "produced_at|TEXT|1||0",
		"source|TEXT|1|'{}'|0"})
	wantColumns(t, st.DB, "event_consumer", []string{"consumer|TEXT|1||1", "last_event_id|TEXT|0||0",
		"last_seq|INTEGER|1|0|0", "failing_since|TEXT|0||0", "error|TEXT|0||0"})
	wantColumns(t, st.DB, "hook_inbox", []string{"id|TEXT|1||1", "harness|TEXT|1||0", "applied_at|TEXT|1||0"})
	for _, index := range []string{"event_type", "event_partition"} {
		var n int
		if err := st.DB.QueryRow("SELECT count(*) FROM sqlite_master WHERE type = 'index' AND name = ?", index).Scan(&n); err != nil || n != 1 {
			t.Errorf("index %s: %d (%v), want it", index, n, err)
		}
	}
	// seq is unique: two events can't share a place.
	execAll(t, st, `INSERT INTO event (id, seq, type, produced_at) VALUES ('qid::event:a', 1, 'x', 'now')`)
	if _, err := st.DB.Exec(`INSERT INTO event (id, seq, type, produced_at) VALUES ('qid::event:b', 1, 'x', 'now')`); err == nil {
		t.Error("two events took seq 1")
	}
}

// Each new table's key is never NULL, and an event's id is an event's
// qid, as pane's and workflow_run's ids are theirs.
func TestMigration22RefusesAMissingOrMalformedKey(t *testing.T) {
	st, err := Open(testPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, q := range []string{
		`INSERT INTO event (id, seq, type, produced_at) VALUES (NULL, 1, 'x', 'now')`,
		`INSERT INTO event (id, seq, type, produced_at) VALUES ('qid::task:a', 2, 'x', 'now')`,
		`INSERT INTO event (id, seq, type, produced_at) VALUES ('17', 3, 'x', 'now')`,
		`INSERT INTO event_consumer (consumer) VALUES (NULL)`,
		`INSERT INTO hook_inbox (id, harness, applied_at) VALUES (NULL, 'claude', 'now')`,
	} {
		if _, err := st.DB.Exec(q); err == nil {
			t.Errorf("%s succeeded, want it refused", q)
		}
	}
	execAll(t, st,
		`INSERT INTO event (id, seq, type, produced_at) VALUES ('qid::event:a', 1, 'x', 'now')`,
		`INSERT INTO event_consumer (consumer) VALUES ('status/notify')`,
		`INSERT INTO hook_inbox (id, harness, applied_at) VALUES ('0193b1c2-0000-7000-8000-000000000001', 'claude', 'now')`)
}

// fixture23 makes p a database at migration 22 with real-shaped rows that
// name setup runs, and returns each setup run's qid by its old id. Task T
// has worktrees b (backend) and f (frontend), a setup window's pane q and
// agent a's pane p. Setup runs 1 and 3 are b's, in q; run 4 is f's, with
// no pane, begun in the same millisecond as 3. Run 2 was pruned and run
// 11 removed with its worktree: only the history and the log name them.
//
//   - status: run 3's needs you, and agent a's working;
//   - status_history: two rows of run 3 and one of run 1, in q; one of
//     the gone run 11, in q; and one of agent a;
//   - pending_notification: run 3's, in q;
//   - add run R, parked, whose setup:backend output names run 3,
//     setup:frontend run 4, and setup:api the gone run 2; and add run E,
//     completed, whose setup:backend output names run 1;
//   - status.changed events: one of run 3, one of agent a, one of the
//     gone run 11;
//   - run 5, begun at 10:00 with an id an earlier, deleted run had: a
//     history row and a status.changed event of each, the earlier's
//     before 10:00 and the later's after;
//   - in R, a setup:x output that isn't JSON and a setup:y output with no
//     run, and a status.changed event whose payload isn't JSON.
func fixture23(t *testing.T, p string) map[int64]string {
	t.Helper()
	st := openAt(t, p, 22)
	defer st.Close()
	run := func(id int64, wt, at, pane string) string {
		paneCol := "NULL"
		if pane != "" {
			paneCol = "'" + id17("pane", pane) + "'"
		}
		return fmt.Sprintf(`INSERT INTO setup_run (id, worktree_id, started_at, finished_at, exit_code, log_path, lockfile_hashes, pane_id)
			VALUES (%d, '%s', '%s', '%s', %d, '/logs/setup-%d.log', '{"uv.lock":"ab"}', %s)`,
			id, id17("worktree", wt), at, at, id%2, id, paneCol)
	}
	history := func(agent string, run int64, pane, at, from, to string) string {
		agentCol, runCol := "NULL", "NULL"
		if agent != "" {
			agentCol = "'" + id17("agent", agent) + "'"
		}
		if run != 0 {
			runCol = fmt.Sprint(run)
		}
		return fmt.Sprintf(`INSERT INTO status_history (agent_id, setup_run_id, pane_id, task, at, from_status, to_status, reason, origin)
			VALUES (%s, %s, '%s', 'T', '%s', NULLIF('%s', ''), NULLIF('%s', ''), NULL, 'setup')`,
			agentCol, runCol, id17("pane", pane), at, from, to)
	}
	activity := func(runKey string, seq int, name, output string) string {
		return fmt.Sprintf(`INSERT INTO workflow_activity (run_id, seq, name, kind, state, attempts, output)
			VALUES ('%s', %d, '%s', 'local', 'done', 1, '%s')`, id17("run", runKey), seq, name, output)
	}
	changedAt := func(seq int64, key, payload, at string) string {
		return fmt.Sprintf(`INSERT INTO event (id, seq, type, partition_key, payload, produced_at, source)
			VALUES ('%s', %d, 'status.changed', '%s', '%s', '%s', '{"kind":"system"}')`,
			qid.FromSeq[qid.Event](seq, time.Unix(0, 0)), seq, key, payload, at)
	}
	changed := func(seq int64, key, payload string) string { return changedAt(seq, key, payload, at17("10:00")) }
	runChange := func(run int64) string {
		return `{"pane_id":"` + id17("pane", "q") + `","setup_run_id":` + fmt.Sprint(run) + `,"from":"","to":"working","reason":"","source":"setup","notify":false}`
	}
	threeAt, threeLater := "2026-12-11T09:10:00.123456000Z", "2026-12-11T09:10:00.123987000Z"
	execAll(t, st, task17("T", "T", "08:00"), pane17("p", "T"),
		fmt.Sprintf("INSERT INTO pane (id, display_id, session_id, created_at) VALUES ('%s', '0000000q', '%s', '%s')",
			id17("pane", "q"), id17("task", "T"), at17("08:00")),
		fmt.Sprintf("INSERT INTO agent (id, display_id, task_id, pane_id, harness, started_at) VALUES ('%s', '0000000a', '%s', '%s', 'claude', '%s')",
			id17("agent", "a"), id17("task", "T"), id17("pane", "p"), at17("08:00")),
		worktree17("b", "backend", "T"), worktree17("f", "frontend", "T"),
		run(1, "b", at17("09:00"), "q"), run(3, "b", threeAt, "q"), run(4, "f", threeLater, ""),
		"INSERT INTO status (agent_id, setup_run_id, status, reason, since) VALUES (NULL, 3, 'needs_you', 'setup failed', '"+at17("09:11")+"')",
		"INSERT INTO status (agent_id, setup_run_id, status, since) VALUES ('"+id17("agent", "a")+"', NULL, 'working', '"+at17("09:12")+"')",
		history("", 1, "q", at17("09:00"), "", "working"),
		history("", 3, "q", at17("09:10"), "", "working"),
		history("", 3, "q", at17("09:11"), "working", "needs_you"),
		history("", 11, "q", at17("08:30"), "", "working"),
		history("a", 0, "p", at17("09:12"), "", "working"),
		pending18("", "3", "q"),
		run19("R", "T", "parked"),
		activity("R", 1, "setup:backend", `{"run":3,"took_block":true}`),
		activity("R", 2, "setup:frontend", `{"run":4,"took_block":false}`),
		activity("R", 3, "setup:api", `{"run":2,"took_block":false}`),
		activity("R", 4, "windows", `{"resumed":true}`),
		ended19("E", "T", "completed"),
		activity("E", 1, "setup:backend", `{"run":1,"took_block":true}`),
		changed(1, "3", `{"pane_id":"`+id17("pane", "q")+`","setup_run_id":3,"from":"working","to":"needs_you","reason":"setup failed","source":"setup","notify":true}`),
		changed(2, id17("agent", "a"), `{"pane_id":"`+id17("pane", "p")+`","agent_id":"`+id17("agent", "a")+`","from":"","to":"working","reason":"","source":"hook","notify":false}`),
		changed(3, "11", `{"pane_id":"`+id17("pane", "q")+`","setup_run_id":11,"from":"","to":"working","reason":"","source":"setup","notify":false}`),
		run(5, "b", at17("10:00"), ""),
		history("", 5, "q", at17("09:30"), "", "working"),
		history("", 5, "q", at17("10:05"), "working", "needs_you"),
		changedAt(4, "5", runChange(5), at17("09:30")),
		changedAt(5, "5", runChange(5), at17("10:05")),
		changed(6, "x", `not json`),
		activity("R", 5, "setup:x", `not json`),
		activity("R", 6, "setup:y", `{"took_block":false}`),
	)
	ids := map[int64]string{}
	for old, at := range map[int64]string{1: at17("09:00"), 3: threeAt, 4: threeLater, 5: at17("10:00")} {
		when, err := time.Parse(time.RFC3339Nano, at)
		if err != nil {
			t.Fatal(err)
		}
		q, err := qid.FromEntitySeq("setup_run", old, when)
		if err != nil {
			t.Fatal(err)
		}
		ids[old] = string(q)
	}
	return ids
}

// Migration 23 gives each setup run a qid, wisp_seq_qid of its old id and
// started_at (F1), keeping the old id as its seq (F2), and every reference
// to a run names the same run by its qid: status, status_history,
// pending_notification, an unfinished add run's setup outputs and a
// status.changed event's payload and partition key (F3, F4).
func TestMigration23GivesSetupRunsQids(t *testing.T) {
	p := testPath(t)
	ids := fixture23(t, p)
	st, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if n, _ := schemaOf(t, filepath.Join(BackupDir(p), "wisp-before-23.db")); n != 22 {
		t.Errorf("wisp-before-23.db is at migration %d, want 22", n)
	}

	// Each run keeps its row, in its rowid order, under its qid.
	rows, err := st.DB.Query(`SELECT id, display_id, seq, worktree_id, started_at, finished_at, exit_code, log_path,
		lockfile_hashes, COALESCE(pane_id, ''), script IS NULL FROM setup_run ORDER BY rowid`)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for rows.Next() {
		var id, display, wt, started, finished, log, hashes, pane string
		var seq, exit int64
		var noScript bool
		if err := rows.Scan(&id, &display, &seq, &wt, &started, &finished, &exit, &log, &hashes, &pane, &noScript); err != nil {
			t.Fatal(err)
		}
		if id != ids[seq] || display != qid.Qid(id).DisplayID() || !noScript {
			t.Errorf("run %d: id %s, display_id %s, script NULL %v; want %s, %s, NULL", seq, id, display, noScript, ids[seq], qid.Qid(id).DisplayID())
		}
		got = append(got, fmt.Sprintf("%d %s %s %s %d %s %s %s", seq, wt[len("qid::worktree:"):], started, finished, exit, log, hashes, pane))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	want := []string{
		"1 b " + at17("09:00") + " " + at17("09:00") + " 1 /logs/setup-1.log {\"uv.lock\":\"ab\"} " + id17("pane", "q"),
		"3 b 2026-12-11T09:10:00.123456000Z 2026-12-11T09:10:00.123456000Z 1 /logs/setup-3.log {\"uv.lock\":\"ab\"} " + id17("pane", "q"),
		"4 f 2026-12-11T09:10:00.123987000Z 2026-12-11T09:10:00.123987000Z 0 /logs/setup-4.log {\"uv.lock\":\"ab\"} ",
		"5 b " + at17("10:00") + " " + at17("10:00") + " 1 /logs/setup-5.log {\"uv.lock\":\"ab\"} ",
	}
	if !slices.Equal(got, want) {
		t.Errorf("setup runs:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// Runs 3 and 4 began in one millisecond, and still differ.
	if ids[3] == ids[4] || qid.Qid(ids[3]).Time() != qid.Qid(ids[4]).Time() {
		t.Errorf("runs 3 and 4: %s and %s, want two ids of one millisecond", ids[3], ids[4])
	}

	if got := readPairs(t, st.DB, `SELECT COALESCE(agent_id, setup_run_id), status FROM status`); !maps.Equal(got, map[string]string{
		ids[3]: "needs_you", id17("agent", "a"): "working"}) {
		t.Errorf("statuses = %v", got)
	}
	if got := readPairs(t, st.DB, `SELECT at, COALESCE(agent_id, setup_run_id, '') FROM status_history`); !maps.Equal(got, map[string]string{
		at17("09:00"): ids[1], at17("09:10"): ids[3], at17("09:11"): ids[3], at17("08:30"): "", at17("09:12"): id17("agent", "a"),
		// Run 5's id was an earlier run's: the row from before run 5 began
		// is that run's, which is gone.
		at17("09:30"): "", at17("10:05"): ids[5]}) {
		t.Errorf("status_history owners = %v", got)
	}
	if got := readPairs(t, st.DB, `SELECT pane_id, setup_run_id FROM pending_notification`); !maps.Equal(got, map[string]string{
		id17("pane", "q"): ids[3]}) {
		t.Errorf("pending notifications = %v", got)
	}

	// The parked add run's setup outputs name the runs' qids; the one whose
	// run is gone names none. Other outputs, and an ended run's, stay.
	outputs := readPairs(t, st.DB, `SELECT substr(run_id, 10) || ' ' || name, output FROM workflow_activity`)
	for key, want := range map[string]string{
		"R setup:backend":  `{"run":"` + ids[3] + `","took_block":true}`,
		"R setup:frontend": `{"run":"` + ids[4] + `","took_block":false}`,
		"R setup:api":      `{"took_block":false}`,
		"R windows":        `{"resumed":true}`,
		"R setup:x":        `not json`,
		"R setup:y":        `{"took_block":false}`,
		"E setup:backend":  `{"run":1,"took_block":true}`,
	} {
		if outputs[key] != want {
			t.Errorf("%s's output = %s, want %s", key, outputs[key], want)
		}
	}

	type obj = map[string]any
	var payload6, key6 string
	if err := st.DB.QueryRow(`SELECT payload, partition_key FROM event WHERE seq = 6`).Scan(&payload6, &key6); err != nil ||
		payload6 != "not json" || key6 != "x" {
		t.Errorf("the event that isn't JSON = %q, key %q, %v; want it as it was", payload6, key6, err)
	}
	events := readEventsWhere(t, st, "seq <> 6")
	wantEvents := []struct {
		partition string
		payload   obj
	}{
		{ids[3], obj{"pane_id": id17("pane", "q"), "setup_run": ids[3], "from": "working", "to": "needs_you",
			"reason": "setup failed", "source": "setup", "notify": true}},
		{id17("agent", "a"), obj{"pane_id": id17("pane", "p"), "agent_id": id17("agent", "a"), "from": "", "to": "working",
			"reason": "", "source": "hook", "notify": false}},
		// Run 11 is gone: its change names no run.
		{"", obj{"pane_id": id17("pane", "q"), "from": "", "to": "working", "reason": "", "source": "setup", "notify": false}},
		// The earlier run with run 5's id is gone too; run 5's own change
		// names it.
		{"", obj{"pane_id": id17("pane", "q"), "from": "", "to": "working", "reason": "", "source": "setup", "notify": false}},
		{ids[5], obj{"pane_id": id17("pane", "q"), "setup_run": ids[5], "from": "", "to": "working", "reason": "", "source": "setup", "notify": false}},
	}
	if len(events) != len(wantEvents) {
		t.Fatalf("%d events, want %d", len(events), len(wantEvents))
	}
	for i, w := range wantEvents {
		if events[i].partition != w.partition || !reflect.DeepEqual(events[i].payload, w.payload) {
			t.Errorf("event %d: partition %q, payload %v; want %q, %v", events[i].seq, events[i].partition, events[i].payload, w.partition, w.payload)
		}
	}
	noViolations(t, st)
}

// After migration 23, nothing names a setup run that isn't there: not a
// status, a history row, a pending notification, an unfinished add run's
// setup output or a status.changed event (F4). A history row of a run
// that was gone already keeps its pane and statuses, and names no run.
func TestMigration23LeavesNoDanglingReference(t *testing.T) {
	p := testPath(t)
	fixture23(t, p)
	st, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, q := range []string{
		`SELECT count(*) FROM status WHERE setup_run_id IS NOT NULL AND setup_run_id NOT IN (SELECT id FROM setup_run)`,
		`SELECT count(*) FROM status_history WHERE setup_run_id IS NOT NULL AND setup_run_id NOT IN (SELECT id FROM setup_run)`,
		`SELECT count(*) FROM pending_notification WHERE setup_run_id IS NOT NULL AND setup_run_id NOT IN (SELECT id FROM setup_run)`,
		`SELECT count(*) FROM workflow_activity a JOIN workflow_run r ON r.id = a.run_id
			WHERE r.workflow = 'add' AND r.ended_at IS NULL AND a.name LIKE 'setup:%' AND json_valid(a.output)
			AND CASE WHEN json_valid(a.output) THEN a.output ->> '$.run' NOT IN (SELECT id FROM setup_run) END`,
		`SELECT count(*) FROM event WHERE type = 'status.changed'
			AND CASE WHEN json_valid(payload) THEN json_type(payload, '$.setup_run_id') IS NOT NULL
				OR payload ->> '$.setup_run' NOT IN (SELECT id FROM setup_run) END`,
		`SELECT count(*) FROM pragma_foreign_key_check`,
	} {
		var n int
		if err := st.DB.QueryRow(q).Scan(&n); err != nil || n != 0 {
			t.Errorf("%s = %d, %v; want 0", q, n, err)
		}
	}
	// The gone run's history row is kept.
	var n int
	if err := st.DB.QueryRow(`SELECT count(*) FROM status_history WHERE at = ? AND pane_id = ? AND to_status = 'working'`,
		at17("08:30"), id17("pane", "q")).Scan(&n); err != nil || n != 1 {
		t.Errorf("the gone run's history row: %d, %v; want it kept", n, err)
	}
}

func TestMigration23Schema(t *testing.T) {
	p := testPath(t)
	openAt(t, p, 22).Close()
	st, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	wantColumns(t, st.DB, "setup_run", []string{"id|TEXT|1||1", "display_id|TEXT|1||0", "seq|INTEGER|1||0",
		"worktree_id|TEXT|1||0", "started_at|TEXT|1||0", "finished_at|TEXT|0||0", "exit_code|INTEGER|0||0",
		"log_path|TEXT|1||0", "lockfile_hashes|TEXT|0||0", "pane_id|TEXT|0||0", "script|TEXT|0||0"})
	wantColumns(t, st.DB, "status", []string{"agent_id|TEXT|0||0", "setup_run_id|TEXT|0||0", "status|TEXT|1||0",
		"reason|TEXT|0||0", "since|TEXT|1||0", "seen|INTEGER|1|1|0"})
	wantColumns(t, st.DB, "status_history", []string{"id|INTEGER|0||1", "agent_id|TEXT|0||0", "setup_run_id|TEXT|0||0",
		"pane_id|TEXT|0||0", "task|TEXT|0||0", "at|TEXT|1||0", "from_status|TEXT|0||0", "to_status|TEXT|0||0",
		"reason|TEXT|0||0", "origin|TEXT|1||0"})
	wantColumns(t, st.DB, "pending_notification", []string{"agent_id|TEXT|0||0", "setup_run_id|TEXT|0||0",
		"pane_id|TEXT|1||0", "status_since|TEXT|1||0", "due_at|TEXT|1||0"})
	// F17: 7b.40's calls in flight, in this migration so one backup covers
	// both; typed, its key never NULL, and its flags 0 or 1 (fix round 1).
	wantColumns(t, st.DB, "tool_call", []string{"agent_id|TEXT|1||1", "session_id|TEXT|1||0", "tool_use_id|TEXT|1||2",
		"started_at|TEXT|1||0", "until|TEXT|0||0", "approved|INTEGER|1|0|0", "background|INTEGER|1|0|0"})
	for table, want := range map[string]map[string]string{
		"setup_run":            {"worktree_id": "worktree(id) CASCADE"},
		"status":               {"agent_id": "agent(id) CASCADE", "setup_run_id": "setup_run(id) CASCADE"},
		"pending_notification": {"agent_id": "agent(id) CASCADE", "setup_run_id": "setup_run(id) CASCADE", "pane_id": "pane(id) CASCADE"},
	} {
		fks := readPairs(t, st.DB, `SELECT "from", "table" || '(' || "to" || ') ' || on_delete FROM pragma_foreign_key_list('`+table+`')`)
		if !maps.Equal(fks, want) {
			t.Errorf("%s's foreign keys = %v, want %v", table, fks, want)
		}
	}
	for _, index := range []string{"setup_run_worktree", "setup_run_pane", "status_history_agent", "status_history_at", "status_history_pane",
		"pending_notification_due"} {
		if !indexExists(st, index) {
			t.Errorf("no index %s", index)
		}
	}

	// A run's id is a setup run's qid, its display id 8 characters, and its
	// seq its own.
	tk := id17("task", "T")
	execAll(t, st, task17("T", "T", "08:00"), worktree17("w", "repo", "T"))
	insert := func(id, display string, seq int) error {
		_, err := st.DB.Exec(`INSERT INTO setup_run (id, display_id, seq, worktree_id, started_at, log_path) VALUES (?, ?, ?, ?, ?, '/l')`,
			id, display, seq, id17("worktree", "w"), at17("09:00"))
		return err
	}
	one := qidtest.ID[qid.SetupRun](1)
	if err := insert(string(one), one.DisplayID(), 1); err != nil {
		t.Fatal(err)
	}
	for name, err := range map[string]error{
		"an integer id":      insert("2", "aaaaaaac", 2),
		"a task's id":        insert(tk, "aaaaaaad", 3),
		"a long display id":  insert(string(qidtest.ID[qid.SetupRun](4)), "aaaaaaaee", 4),
		"a seq taken":        insert(string(qidtest.ID[qid.SetupRun](5)), qidtest.ID[qid.SetupRun](5).DisplayID(), 1),
		"a display id taken": insert(string(qidtest.ID[qid.SetupRun](6)), one.DisplayID(), 6),
	} {
		if err == nil {
			t.Errorf("%s was taken", name)
		}
	}

	callIn := func(agent, session, toolUse, started any, approved, background any) error {
		_, err := st.DB.Exec(`INSERT INTO tool_call (agent_id, session_id, tool_use_id, started_at, approved, background)
			VALUES (?, ?, ?, ?, ?, ?)`, agent, session, toolUse, started, approved, background)
		return err
	}
	call := func(agent, toolUse any, approved, background any) error {
		return callIn(agent, "s", toolUse, at17("09:00"), approved, background)
	}
	if err := call("a", "toolu_1", 0, 1); err != nil {
		t.Fatal(err)
	}
	for name, err := range map[string]error{
		"a NULL agent":       call(nil, "toolu_2", 0, 0),
		"a NULL tool use":    call("a", nil, 0, 0),
		"a key taken":        call("a", "toolu_1", 1, 0),
		"approved 2":         call("a", "toolu_3", 2, 0),
		"background NULL":    call("a", "toolu_4", 0, nil),
		"approved as text 1": call("a", "toolu_5", "yes", 0),
		"a NULL session":     callIn("a", nil, "toolu_6", at17("09:00"), 0, 0),
		"a NULL start":       callIn("a", "s", "toolu_7", nil, 0, 0),
	} {
		if err == nil {
			t.Errorf("tool_call took %s", name)
		}
	}
}
