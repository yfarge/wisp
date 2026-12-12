package command

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"wisp/lib/gateway/sqlite"
)

// wisp db restore replaces the database under wispd, which holds it open
// and would keep serving what it had read: it refuses while wispd answers,
// and leaves the database as it was.
func TestDBRestoreRefusesWhileWispdAnswers(t *testing.T) {
	s := newSandbox(t, "")
	if out, err := s.wisp(s.home, "list"); err != nil { // starts wispd, which makes the database
		t.Fatalf("wisp list: %v\n%s", err, out)
	}
	db := s.path("state/wisp/wisp.db")
	backup, err := sqlite.Open(filepath.Join(sqlite.BackupDir(db), "wisp-2026-12-01.db"))
	if err != nil {
		t.Fatal(err)
	}
	backup.Close()
	before, err := os.ReadFile(db)
	if err != nil {
		t.Fatal(err)
	}

	out, err := s.wisp(s.home, "db", "restore")
	want := "wisp: wispd is running: wisp daemon uninstall, then wisp db restore, then wisp install-hooks"
	if err == nil || !strings.Contains(out, want) {
		t.Errorf("wisp db restore with wispd running: %v\n%s\nwant %q", err, out, want)
	}
	if after, err := os.ReadFile(db); err != nil || !bytes.Equal(before, after) {
		t.Errorf("the database changed (%v)", err)
	}
	kept, err := filepath.Glob(db + ".replaced-*")
	if err != nil || len(kept) != 0 {
		t.Errorf("a replaced copy was kept: %v (%v)", kept, err)
	}
}

// With wispd down, wisp db restore puts back the newest backup.
func TestDBRestoreWithWispdDownRestores(t *testing.T) {
	s := newSandbox(t, "").withoutDaemon()
	db := s.path("state/wisp/wisp.db")
	for _, p := range []string{db, filepath.Join(sqlite.BackupDir(db), "wisp-2026-12-01.db")} {
		st, err := sqlite.Open(p)
		if err != nil {
			t.Fatal(err)
		}
		st.Close()
	}

	out, err := s.wisp(s.home, "db", "restore")
	if err != nil || !strings.Contains(out, "wisp: restored "+db+" from ") {
		t.Errorf("wisp db restore with wispd down: %v\n%s", err, out)
	}
}
