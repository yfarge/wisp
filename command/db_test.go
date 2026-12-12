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

// A wispd launchd has loaded but that isn't answering (between starts)
// would start again during the restore, so wisp db restore refuses then
// too, and leaves the database as it was.
func TestDBRestoreRefusesWhileLaunchdHasWispdLoaded(t *testing.T) {
	s := newSandbox(t, "").withoutDaemon()
	db := s.path("state/wisp/wisp.db")
	for _, p := range []string{db, filepath.Join(sqlite.BackupDir(db), "wisp-2026-12-01.db")} {
		st, err := sqlite.Open(p)
		if err != nil {
			t.Fatal(err)
		}
		st.Close()
	}
	before, err := os.ReadFile(db)
	if err != nil {
		t.Fatal(err)
	}
	s.launchctl.Answer("print", loadedPrint(s.bin, 0), 0)

	out, err := s.wisp(s.home, "db", "restore")
	want := "wisp: launchd has wispd loaded: wisp daemon uninstall, then wisp db restore, then wisp install-hooks"
	if err == nil || !strings.Contains(out, want) {
		t.Errorf("wisp db restore with wispd loaded: %v\n%s\nwant %q", err, out, want)
	}
	if after, err := os.ReadFile(db); err != nil || !bytes.Equal(before, after) {
		t.Errorf("the database changed (%v)", err)
	}
	if kept, err := filepath.Glob(db + ".replaced-*"); err != nil || len(kept) != 0 {
		t.Errorf("a replaced copy was kept: %v (%v)", kept, err)
	}
}
