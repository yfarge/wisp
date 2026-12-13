package command

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"wisp/lib/gateway/sqlite"
)

// unreadableWsState makes ws's state folder with a ws.db wisp can't copy.
func unreadableWsState(s *sandbox) {
	s.write("state/ws/ws.db", "")
	s.write("state/ws/logs/setup-1.log", "a log")
	if err := os.Chmod(s.path("state/ws/ws.db"), 0); err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() { _ = os.Chmod(s.path("state/ws/ws.db"), 0o600) }) // best-effort: lets TempDir cleanup run
}

// A move from ws's state folder that fails must not leave wisp running
// on a new, empty database, with the old one never moved.
func TestAFailedMoveFromWsStopsWispBeforeItMakesAnEmptyDatabase(t *testing.T) {
	s := newSandbox(t, "").withoutDaemon()
	unreadableWsState(s)

	// wispd moves it before it opens the store, and doesn't start.
	daemon := exec.Command(s.bin, "_daemon")
	daemon.Env = s.daemonEnv()
	checkDaemonEnv(t, daemon.Env)
	log, err := daemon.CombinedOutput()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatalf("wisp _daemon didn't start: %v", err)
	}
	if code := daemon.ProcessState.ExitCode(); code != 1 || !strings.Contains(string(log), "wispd couldn't start: couldn't move ws's state") {
		t.Errorf("wisp _daemon: exit %d (%v), want 1 and the reason in its log:\n%s", code, err, log)
	}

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
	s := newSandbox(t, "").withoutDaemon()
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

// Damage the database doesn't show when it's opened still gets the
// recovery steps, not a bare SQLite error from whatever ran into it: wispd
// checks the whole database before it serves, and a command that finds it
// down shows the end of its log, which has them.
func TestACommandExplainsDamageAnywhereInTheDatabase(t *testing.T) {
	s := newSandbox(t, "")
	p := s.path("state/wisp/wisp.db")
	st, err := sqlite.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec("INSERT INTO session (id, key, tmux_name) VALUES (?, ?, 'a')", fakeTask(1), fakeTask(1)); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 200; i++ {
		id := fakePane(uint64(i + 1))
		if _, err := st.DB.Exec("INSERT INTO pane (id, display_id, session_id, window, created_at) VALUES (?, ?, ?, ?, 'now')", id, displayOf(id), fakeTask(1), strings.Repeat("x", 500)); err != nil {
			t.Fatal(err)
		}
	}
	st.Close()
	f, err := os.OpenFile(p, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	fi, _ := f.Stat()
	if _, err := f.WriteAt([]byte(strings.Repeat("\xff", 4096)), fi.Size()-3*4096); err != nil { // a page of panes
		t.Fatal(err)
	}
	f.Close()

	s.wispdFailsToStart()
	out, err := s.wisp(s.home, "info", "a")
	if err == nil || !strings.Contains(out, "wisp db restore") {
		t.Errorf("wisp info on a damaged database: %v\n%s", err, out)
	}
}

// A damaged ws.db moves as it is, with its backups, so the damaged-database
// steps work: wisp db restore puts back the newest backup.
func TestADamagedWsDatabaseCanBeRestoredFromItsBackups(t *testing.T) {
	s := newSandbox(t, "")
	backup, err := sqlite.Open(s.path("state/ws/backups/ws-2026-12-01.db"))
	if err != nil {
		t.Fatal(err)
	}
	backup.Close()
	s.write("state/ws/ws.db", "not a database")

	s.wispdFailsToStart() // it moves ws's state, then finds it damaged
	out, err := s.wisp(s.home, "list")
	if err == nil || !strings.Contains(out, "damaged") || !strings.Contains(out, "wisp db restore") {
		t.Errorf("wisp list on the damaged database: %v\n%s", err, out)
	}
	if out, err := s.wisp(s.home, "db", "restore"); err != nil {
		t.Fatalf("wisp db restore: %v\n%s", err, out)
	}
	s.noDaemon = false // launchd starts it again
	if out, err := s.wisp(s.home, "list"); err != nil {
		t.Errorf("wisp list after the restore: %v\n%s", err, out)
	}
	if exists(filepath.Join(s.home, "state", "ws")) {
		t.Error("ws's state folder is still there")
	}
}
