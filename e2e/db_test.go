package e2e

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"wisp/lib/client"
	"wisp/lib/gateway/sqlite"
)

// wisp db restore replaces the database under wispd, which holds it open
// and would keep serving what it had read: it refuses while wispd answers,
// and leaves the database as it was.
func TestDBRestoreRefusesWhileWispdAnswers(t *testing.T) {
	s := newSandbox(t, "")
	if out, err := s.Wisp(s.Home, "list"); err != nil { // starts wispd, which makes the database
		t.Fatalf("wisp list: %v\n%s", err, out)
	}
	db := s.Path("state/wisp/wisp.db")
	backup, err := sqlite.Open(filepath.Join(sqlite.BackupDir(db), "wisp-2026-12-01.db"))
	if err != nil {
		t.Fatal(err)
	}
	backup.Close()
	before, err := os.ReadFile(db)
	if err != nil {
		t.Fatal(err)
	}

	out, err := s.Wisp(s.Home, "db", "restore")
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
	s := newSandbox(t, "").WithoutDaemon()
	db := s.Path("state/wisp/wisp.db")
	for _, p := range []string{db, filepath.Join(sqlite.BackupDir(db), "wisp-2026-12-01.db")} {
		st, err := sqlite.Open(p)
		if err != nil {
			t.Fatal(err)
		}
		st.Close()
	}

	out, err := s.Wisp(s.Home, "db", "restore")
	if err != nil || !strings.Contains(out, "wisp: restored "+db+" from ") {
		t.Errorf("wisp db restore with wispd down: %v\n%s", err, out)
	}
}

// A wispd launchd has loaded but that isn't answering (between starts)
// would start again during the restore, so wisp db restore refuses then
// too, and leaves the database as it was.
func TestDBRestoreRefusesWhileLaunchdHasWispdLoaded(t *testing.T) {
	s := newSandbox(t, "").WithoutDaemon()
	db := s.Path("state/wisp/wisp.db")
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
	s.Launchctl.Answer("print", loadedPrint(s.Bin, 0), 0)

	out, err := s.Wisp(s.Home, "db", "restore")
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

// With wispd down, wisp db restore holds wispd's lock while it restores,
// so a wispd launchd starts meanwhile waits for it (7b-5 F14), and
// releases it after. A lock already held, by a wispd that is starting and
// doesn't answer yet or by another restore, refuses the restore, and
// leaves the database as it was.
func TestDBRestoreWithWispdDownHoldsItsLock(t *testing.T) {
	s := newSandbox(t, "").WithoutDaemon()
	db := s.Path("state/wisp/wisp.db")
	lock := s.Path("state/wisp/wispd.lock")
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

	held, err := client.HoldLock(lock)
	if err != nil {
		t.Fatal(err)
	}
	out, err := s.Wisp(s.Home, "db", "restore")
	want := "wisp: wispd's lock " + lock + " is held (a wispd starting or stopping, or another wisp db restore): wait for it to finish and run wisp db restore again; if wispd keeps starting, wisp daemon uninstall first"
	if err == nil || !strings.Contains(out, want) {
		t.Errorf("wisp db restore under a held lock: %v\n%s\nwant %q", err, out, want)
	}
	if after, err := os.ReadFile(db); err != nil || !bytes.Equal(before, after) {
		t.Errorf("the database changed (%v)", err)
	}
	if kept, err := filepath.Glob(db + ".replaced-*"); err != nil || len(kept) != 0 {
		t.Errorf("a replaced copy was kept: %v (%v)", kept, err)
	}
	if err := held.Release(); err != nil {
		t.Fatal(err)
	}

	during := filepath.Join(t.TempDir(), "during")
	out, err = s.WispWith([]string{"WISP_TEST_DURING_RESTORE=" + during}, s.Home, "db", "restore")
	if err != nil || !strings.Contains(out, "wisp: restored "+db+" from ") {
		t.Fatalf("wisp db restore with wispd down: %v\n%s", err, out)
	}
	if got, err := os.ReadFile(during); err != nil || string(got) != "held" {
		t.Errorf("wispd's lock during the restore: %q (%v), want held", got, err)
	}
	again, err := client.HoldLock(lock)
	if err != nil {
		t.Fatalf("wispd's lock after the restore: %v, want it released", err)
	}
	_ = again.Release()
}

// loadedPrint is launchctl print's output for a loaded agent running program.
func loadedPrint(program string, pid int) string {
	return fmt.Sprintf("gui/501/dev.wisp.daemon = {\n\tstate = running\n\tprogram = %s\n\tpid = %d\n\tlast exit code = (never exited)\n}\n", program, pid)
}
