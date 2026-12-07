package store

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMoveStateCopiesTheDatabaseAndMovesLogsAndBackups(t *testing.T) {
	base := t.TempDir()
	old, nw := filepath.Join(base, "ws"), filepath.Join(base, "wisp")
	st, err := Open(filepath.Join(old, "ws.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec("INSERT INTO sessions (id, tmux_name, folder) VALUES ('s1', 'backend/a', '/wt/a')"); err != nil {
		t.Fatal(err)
	}
	st.Close()
	os.MkdirAll(filepath.Join(old, "logs"), 0o700)
	os.WriteFile(filepath.Join(old, "logs", "setup.log"), []byte("ok"), 0o600)
	os.MkdirAll(filepath.Join(old, "backups"), 0o700)
	os.WriteFile(filepath.Join(old, "backups", "ws-2026-12-01.db"), []byte("b"), 0o600)

	if err := MoveState(old, nw); err != nil {
		t.Fatal(err)
	}
	st, err = Open(filepath.Join(nw, "wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var name string
	if err := st.DB.QueryRow("SELECT tmux_name FROM sessions WHERE id = 's1'").Scan(&name); err != nil || name != "backend/a" {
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
	if err := MoveState(old, nw); err != nil {
		t.Error(err)
	}
}

func TestMoveStateLeavesAnExistingNewFolderAlone(t *testing.T) {
	base := t.TempDir()
	old, nw := filepath.Join(base, "ws"), filepath.Join(base, "wisp")
	os.MkdirAll(old, 0o700)
	os.WriteFile(filepath.Join(old, "ws.db"), []byte("old"), 0o600)
	os.MkdirAll(nw, 0o700)
	if err := MoveState(old, nw); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(old, "ws.db")); err != nil {
		t.Error("touched the old folder when the new one exists")
	}
	if err := MoveState(filepath.Join(base, "none"), filepath.Join(base, "new2")); err != nil {
		t.Errorf("nothing to move: %v", err)
	}
}
