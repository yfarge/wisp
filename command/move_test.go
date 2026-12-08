package command

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"wisp/store"
)

// unreadableWsState makes ws's state folder with a ws.db wisp can't copy.
func unreadableWsState(s *sandbox) {
	s.write("state/ws/ws.db", "")
	s.write("state/ws/logs/setup-1.log", "a log")
	if err := os.Chmod(s.path("state/ws/ws.db"), 0); err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() { os.Chmod(s.path("state/ws/ws.db"), 0o600) })
}

// A move from ws's state folder that fails must not leave wisp running
// on a new, empty database, with the old one never moved.
func TestAFailedMoveFromWsStopsWispBeforeItMakesAnEmptyDatabase(t *testing.T) {
	s := newSandbox(t, "")
	unreadableWsState(s)

	out, err := s.wisp(s.home, "list")
	if err == nil || !strings.Contains(out, "couldn't move ws's state") {
		t.Errorf("wisp list: %v\n%s", err, out)
	}
	if exists(s.path("state/wisp/wisp.db")) {
		t.Error("wisp made an empty database in place of the one it couldn't move")
	}
	if !exists(s.path("state/ws/ws.db")) || !exists(s.path("state/ws/logs/setup-1.log")) {
		t.Error("the old state isn't where it was")
	}
}

// Hooks and the status line run all the time: when the move fails they
// do nothing, quietly, rather than fail every agent's hook.
func TestAFailedMoveFromWsKeepsHooksQuiet(t *testing.T) {
	s := newSandbox(t, "")
	unreadableWsState(s)

	for _, args := range [][]string{{"hook", "claude", "Stop"}, {"status-line"}, {"snapshot"}} {
		if out, err := s.wisp(s.home, args...); err != nil || out != "" {
			t.Errorf("wisp %s: %v, printed %q; want nothing", strings.Join(args, " "), err, out)
		}
	}
	if exists(s.path("state/wisp")) {
		t.Error("a hook made wisp's state folder though the move failed")
	}
}

// A damaged ws.db moves as it is, with its backups, so the damaged-database
// steps work: wisp db restore puts back the newest backup.
func TestADamagedWsDatabaseCanBeRestoredFromItsBackups(t *testing.T) {
	s := newSandbox(t, "")
	backup, err := store.Open(s.path("state/ws/backups/ws-2026-12-01.db"))
	if err != nil {
		t.Fatal(err)
	}
	backup.Close()
	s.write("state/ws/ws.db", "not a database")

	out, err := s.wisp(s.home, "list")
	if err == nil || !strings.Contains(out, "damaged") || !strings.Contains(out, "wisp db restore") {
		t.Errorf("wisp list on the damaged database: %v\n%s", err, out)
	}
	if out, err := s.wisp(s.home, "db", "restore"); err != nil {
		t.Fatalf("wisp db restore: %v\n%s", err, out)
	}
	if out, err := s.wisp(s.home, "list"); err != nil {
		t.Errorf("wisp list after the restore: %v\n%s", err, out)
	}
	if exists(filepath.Join(s.home, "state", "ws")) {
		t.Error("ws's state folder is still there")
	}
}
