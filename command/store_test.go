package command

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wisp/lib/common/errs"
	"wisp/lib/gateway/launchd/launchdtest"
	"wisp/lib/gateway/sqlite/sqlitetest"
	"wisp/lib/testkit"
)

// A command waits for wispd, which migrated the store when it started.
// wispd answering, nothing kicks launchd.
func TestACommandWaitsForWispd(t *testing.T) {
	d := testkit.Daemon(t)
	if _, err := daemon(context.Background()); err != nil {
		t.Fatalf("daemon: %v", err)
	}
	if n := d.Fake.Kicked(); n != 0 {
		t.Errorf("launchctl kickstart ran %d times, want none: %v", n, d.Fake.Calls())
	}
}

// With wispd down, a command kicks launchd once, waits, and fails with the
// end of wispd's log (Decision 1). It never makes the store.
func TestACommandWithWispdDownKicksAndFails(t *testing.T) {
	state, p := testkit.DaemonState(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", state)
	f := launchdtest.NewFake(t)
	r, err := defaultReach()
	if err != nil {
		t.Fatal(err)
	}
	r.wait = 100 * time.Millisecond // nothing starts wispd: no need to wait 2 s for it

	if _, err = r.daemon(context.Background()); err == nil {
		t.Fatal("daemon reached a wispd with wispd down")
	}
	if errs.CodeOf(err) != errs.Internal || !strings.HasPrefix(err.Error(), "wispd isn't answering (") ||
		!strings.Contains(err.Error(), "the end of "+p.Log+":") {
		t.Errorf("err = %v (code %q), want Decision 1's internal error with the log's tail", err, errs.CodeOf(err))
	}
	if n := f.Kicked(); n != 1 {
		t.Errorf("launchctl kickstart ran %d times, want once: %v", n, f.Calls())
	}
	if _, err := os.Stat(p.DB); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the command made the store: %v", err)
	}
}

// A hook never opens the store, even one behind this build: with wispd
// down it spools its event and kicks wispd, which migrates the store when
// it starts, and stops quietly: exit 0, no output, the store as it was.
func TestAHookWithADatabaseBehindStopsQuietly(t *testing.T) {
	s := newSandbox(t, "").WithoutDaemon()
	pane := s.wispSessionPane()
	db := s.Path("state/wisp/wisp.db")
	if err := os.MkdirAll(filepath.Dir(db), 0o700); err != nil {
		t.Fatal(err)
	}
	sqlitetest.At19(t, db)
	before, err := os.ReadFile(db)
	if err != nil {
		t.Fatal(err)
	}

	stdout, stderr, code := s.WispSplit("hook", s.Home, append([]string{"TMUX_PANE=" + pane}, realBudget...), `{"session_id":"C"}`, "hook", "claude", "Stop")
	if code != 0 || stdout != "" || stderr != "" {
		t.Errorf("wisp hook claude Stop = %d, stdout %q, stderr %q; want 0 and nothing", code, stdout, stderr)
	}
	s.Launchctl.WaitCalls(1)
	if n := s.Launchctl.Kicked(); n != 1 {
		t.Errorf("launchctl kickstart ran %d times, want once: %v", n, s.Launchctl.Calls())
	}
	if n := len(s.spooled()); n != 1 {
		t.Errorf("spool/new holds %d envelopes, want the hook's", n)
	}
	if after, err := os.ReadFile(db); err != nil || string(after) != string(before) {
		t.Errorf("the hook changed wisp.db (%v)", err)
	}
	if got := s.Run(s.Home, "sqlite3", db, "SELECT MAX(id) FROM migration"); got != "19" {
		t.Errorf("wisp.db is at %s, want 19", got)
	}
	if _, err := os.Stat(s.Path("state/wisp/backups")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the hook made backups: %v", err)
	}
}

// The test build's WISP_FORBID_STORE=1 fails every open of the store:
// wispd's Open, so it never starts. A test can then show a command never
// opened the store itself: with it in a command's environment, the
// command's reads go through wispd, which opens the store without it.
func TestForbidStoreFailsEveryOpen(t *testing.T) {
	const forbidden = "wisp test: this process may not open the store"
	home := t.TempDir()
	state, _ := testkit.DaemonState(t)
	d := testkit.StartDaemon(t, append(testkit.WispdEnv(home, state), "WISP_FORBID_STORE=1"))
	if code := d.ExitCode(t); code != 1 {
		t.Errorf("wisp _daemon with the store forbidden exited %d, want 1", code)
	}
	if log := d.Log(); !strings.Contains(log, forbidden) {
		t.Errorf("wisp _daemon's log lacks %q:\n%s", forbidden, log)
	}
}

// wisp explain reads through wispd (GET /v1/explain/{ref}): with the store
// forbidden to it, it says wispd's answer, and wispd goes on serving.
func TestExplainReadsThroughWispd(t *testing.T) {
	w := testkit.Daemon(t)
	cmd := exec.Command(testkit.Wisp(t), "explain", "nosuch")
	cmd.Env = append(os.Environ(), "WISP_FORBID_STORE=1") // testkit.Daemon's HOME, XDG_STATE_HOME and PATH
	out, err := cmd.CombinedOutput()
	var exit interface{ ExitCode() int }
	if !errors.As(err, &exit) || exit.ExitCode() != 1 || strings.TrimSpace(string(out)) != "wisp: no task called nosuch" {
		t.Errorf("wisp explain nosuch with the store forbidden: %v\n%s\nwant exit 1 and wisp: no task called nosuch", err, out)
	}
	if !testkit.Healthy(w.Socket) {
		t.Error("wispd stopped answering")
	}
}
