package sqlite

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
)

var (
	moveTaskID     = string(qidtest.ID[qid.Task](1))
	moveWorktreeID = string(qidtest.ID[qid.Worktree](1))
)

// oldState makes ws's state folder: ws.db with one session, a log and a backup.
func oldState(t *testing.T, old string) {
	t.Helper()
	st, err := Open(filepath.Join(old, "ws.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec("INSERT INTO task (id, display_id, name, folder, created_at) VALUES (?, ?, 'backend/a', '/wt/a', 'now')", moveTaskID, qid.Qid(moveTaskID).DisplayID()); err != nil {
		t.Fatal(err)
	}
	st.Close()
	if err := os.MkdirAll(filepath.Join(old, "logs"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, "logs", "setup.log"), []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(old, "backups"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, "backups", "ws-2026-12-01.db"), []byte("b"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestMoveStateCopiesTheDatabaseAndMovesLogsAndBackups(t *testing.T) {
	base := t.TempDir()
	old, nw := filepath.Join(base, "ws"), filepath.Join(base, "wisp")
	oldState(t, old)

	if damaged, err := MoveState(old, nw); err != nil || damaged {
		t.Fatalf("MoveState: damaged %v, %v", damaged, err)
	}
	st, err := Open(filepath.Join(nw, "wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var name string
	if err := st.DB.QueryRow("SELECT name FROM task WHERE id = ?", moveTaskID).Scan(&name); err != nil || name != "backend/a" {
		t.Errorf("moved database: %q, %v", name, err)
	}
	if b, _ := os.ReadFile(filepath.Join(nw, "logs", "setup.log")); string(b) != "ok" {
		t.Error("logs didn't move")
	}
	if _, err := os.Stat(filepath.Join(nw, "backups", "wisp-2026-12-01.db")); err != nil {
		t.Error("backup wasn't moved and renamed")
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Error("the old folder is still there")
	}
	// Done once: a second call changes nothing.
	if _, err := MoveState(old, nw); err != nil {
		t.Error(err)
	}
}

func TestMoveStateLeavesAnExistingNewFolderAlone(t *testing.T) {
	base := t.TempDir()
	old, nw := filepath.Join(base, "ws"), filepath.Join(base, "wisp")
	if err := os.MkdirAll(old, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, "ws.db"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(nw, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := MoveState(old, nw); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(old, "ws.db")); err != nil {
		t.Error("touched the old folder when the new one exists")
	}
	if _, err := MoveState(filepath.Join(base, "none"), filepath.Join(base, "new2")); err != nil {
		t.Errorf("nothing to move: %v", err)
	}
}

// Setup runs record their log's full path; after the move it's the moved
// log's, and files other than the database, logs and backups move too.
func TestMoveStatePointsSetupRunsAtTheMovedLogsAndKeepsOtherFiles(t *testing.T) {
	base := t.TempDir()
	old, nw := filepath.Join(base, "ws"), filepath.Join(base, "wisp")
	oldState(t, old)
	st, err := Open(filepath.Join(old, "ws.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`INSERT INTO worktree (id, display_id, repo, repo_name, name, path, created_at)
		VALUES (?, ?, 'r', 'backend', 'a', '/wt/a', 'now')`, moveWorktreeID, qid.Qid(moveWorktreeID).DisplayID()); err != nil {
		t.Fatal(err)
	}
	one, two := qidtest.ID[qid.SetupRun](1), qidtest.ID[qid.SetupRun](2)
	if _, err := st.DB.Exec(`INSERT INTO setup_run (id, display_id, seq, worktree_id, started_at, log_path)
		VALUES (?, ?, 1, ?, 'now', ?), (?, ?, 2, ?, 'now', '/elsewhere/x.log')`,
		one, one.DisplayID(), moveWorktreeID, filepath.Join(old, "logs", "setup.log"), two, two.DisplayID(), moveWorktreeID); err != nil {
		t.Fatal(err)
	}
	st.Close()
	if err := os.WriteFile(filepath.Join(old, "ws.db.replaced-20261201-101010"), []byte("an older database"), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := MoveState(old, nw); err != nil {
		t.Fatal(err)
	}
	st, err = Open(filepath.Join(nw, "wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	rows, err := st.DB.Query("SELECT log_path FROM setup_run ORDER BY seq")
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, p)
	}
	rows.Close()
	if want := filepath.Join(nw, "logs", "setup.log") + " /elsewhere/x.log"; strings.Join(paths, " ") != want {
		t.Errorf("log paths = %q, want %q", paths, want)
	}
	if b, _ := os.ReadFile(filepath.Join(nw, "ws.db.replaced-20261201-101010")); string(b) != "an older database" {
		t.Error("a database a restore replaced wasn't moved")
	}
}

// A move that fails after the database was copied leaves no new folder, so
// the next run tries again, and that run finishes the whole move.
func TestMoveStateCarriesOnAfterAFailedMove(t *testing.T) {
	base := t.TempDir()
	old, nw := filepath.Join(base, "ws"), filepath.Join(base, "wisp")
	oldState(t, old)
	logs := filepath.Join(old, "logs")
	if err := os.Chmod(logs, 0o500); err != nil { // its log can't be moved out of it
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(logs, 0o700) }) // best-effort: lets TempDir cleanup run

	if _, err := MoveState(old, nw); err == nil {
		t.Fatal("MoveState succeeded with a log it can't move")
	}
	if exists(nw) {
		t.Fatal("the new folder exists after a failed move: the next run won't try again")
	}

	if err := os.Chmod(logs, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := MoveState(old, nw); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(nw, "logs", "setup.log")); string(b) != "ok" {
		t.Error("the log wasn't moved by the second run")
	}
	if _, err := os.Stat(filepath.Join(nw, "backups", "wisp-2026-12-01.db")); err != nil {
		t.Error("the backup wasn't moved by the second run")
	}
	if _, err := os.Stat(filepath.Join(nw, "wisp.db")); err != nil {
		t.Error("the database wasn't moved")
	}
	if exists(old) || exists(nw+".moving") {
		t.Error("the old or the in-progress folder is still there")
	}
}

// A damaged ws.db can't be copied with VACUUM INTO. It moves as it is, with
// the backups, so opening it gives the damaged-database steps and those
// steps (wisp db restore) find the backups.
func TestMoveStateMovesADamagedDatabaseAsItIs(t *testing.T) {
	base := t.TempDir()
	old, nw := filepath.Join(base, "ws"), filepath.Join(base, "wisp")
	oldState(t, old)
	if err := os.WriteFile(filepath.Join(old, "ws.db"), []byte("not a database"), 0o600); err != nil {
		t.Fatal(err)
	}

	damaged, err := MoveState(old, nw)
	if err != nil {
		t.Fatal(err)
	}
	if !damaged {
		t.Error("MoveState didn't report the database damaged")
	}
	if b, _ := os.ReadFile(filepath.Join(nw, "wisp.db")); string(b) != "not a database" {
		t.Errorf("wisp.db = %q, want the damaged file as it was", b)
	}
	if _, err := Open(filepath.Join(nw, "wisp.db")); err == nil || !strings.Contains(err.Error(), "wisp db restore") {
		t.Errorf("opening the moved database: %v, want the damaged-database steps", err)
	}
	if latest, err := LatestBackup(filepath.Join(nw, "wisp.db")); err != nil || filepath.Base(latest) != "wisp-2026-12-01.db" {
		t.Errorf("newest backup = %q, %v", latest, err)
	}
}
