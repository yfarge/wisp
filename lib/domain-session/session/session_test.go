package session

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

var (
	task1 = qid.Qid(qidtest.ID[qid.Task](1))
	task2 = qid.Qid(qidtest.ID[qid.Task](2))
)

func testStore(t *testing.T) *sqlite.Store {
	t.Helper()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "ws.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func TestCreateGivesTheSessionItsKeyAsItsID(t *testing.T) {
	st := testStore(t)
	id, err := Create(st.DB, task1, "cache-tab")
	if err != nil || id != task1 {
		t.Fatalf("Create = %q, %v; want T1", id, err)
	}
	got, err := Get(st, id)
	if err != nil || got != (Session{ID: task1, Key: task1, Name: "cache-tab"}) {
		t.Errorf("Get = %+v, %v", got, err)
	}
}

func TestCreateRefusesATakenTmuxName(t *testing.T) {
	st := testStore(t)
	if _, err := Create(st.DB, task1, "cache-tab"); err != nil {
		t.Fatal(err)
	}
	if _, err := Create(st.DB, task2, "cache-tab"); err == nil || !strings.Contains(err.Error(), "cache-tab") {
		t.Errorf("a second session called cache-tab: %v, want it refused", err)
	}
	if all, _ := All(st); len(all) != 1 {
		t.Errorf("sessions = %+v, want only T1", all)
	}
}

func TestRenameChangesOnlyTheTmuxName(t *testing.T) {
	st := testStore(t)
	id, _ := Create(st.DB, task1, "cache-tab")
	if err := SetStopped(st.DB, id, true); err != nil {
		t.Fatal(err)
	}
	if err := Rename(st.DB, id, "fix-login"); err != nil {
		t.Fatal(err)
	}
	if got, _ := Get(st, id); got != (Session{ID: task1, Key: task1, Name: "fix-login", Stopped: true}) {
		t.Errorf("after the rename: %+v", got)
	}
	if err := Rename(st.DB, qid.Qid("none"), "move-docs"); err == nil {
		t.Error("renaming a session that doesn't exist succeeded")
	}
}

func TestSetStoppedAndGet(t *testing.T) {
	st := testStore(t)
	id, _ := Create(st.DB, task1, "cache-tab")
	if got, _ := Get(st, id); got.Stopped {
		t.Error("a new session is stopped")
	}
	if err := SetStopped(st.DB, id, true); err != nil {
		t.Fatal(err)
	}
	if got, _ := Get(st, id); !got.Stopped {
		t.Error("not stopped after SetStopped(true)")
	}
	if err := SetStopped(st.DB, id, false); err != nil {
		t.Fatal(err)
	}
	if got, _ := Get(st, id); got.Stopped {
		t.Error("still stopped after SetStopped(false)")
	}
	if got, err := Get(st, qid.Qid("none")); err != nil || got != (Session{}) {
		t.Errorf("Get of no session = %+v, %v; want the zero Session", got, err)
	}
}

func TestDeleteTakesTheSnapshotWithIt(t *testing.T) {
	st := testStore(t)
	id, _ := Create(st.DB, task1, "cache-tab")
	keep, _ := Create(st.DB, task2, "fix-login")
	for _, sid := range []qid.Qid{id, keep} {
		if _, err := st.DB.Exec(`INSERT INTO snapshot (session_id, layout, taken_at) VALUES (?, '{}', ?)`, sid, sqlite.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if err := Delete(st.DB, id); err != nil {
		t.Fatal(err)
	}
	if got, _ := Get(st, id); got.ID != "" {
		t.Errorf("the session is still there: %+v", got)
	}
	var n int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM snapshot WHERE session_id = ?`, id).Scan(&n); err != nil || n != 0 {
		t.Errorf("its snapshot is still there (%d, %v)", n, err)
	}
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM snapshot WHERE session_id = ?`, keep).Scan(&n); err != nil || n != 1 {
		t.Errorf("the other session's snapshot went too (%d, %v)", n, err)
	}
}

func TestNoSessionIsNotFound(t *testing.T) {
	st := testStore(t)
	err := SetStopped(st.DB, task1, true)
	if !errors.Is(err, ErrNoSession) {
		t.Fatalf("SetStopped of no session: %v, want ErrNoSession", err)
	}
	if got := errs.CodeOf(err); got != errs.NotFound {
		t.Errorf("CodeOf = %q, want not_found", got)
	}
	if want := "no session " + string(task1); err.Error() != want {
		t.Errorf("text = %q, want %q", err.Error(), want)
	}
}

func TestAllInReadsEverySessionInTheTransaction(t *testing.T) {
	st := testStore(t)
	tx, err := st.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := Create(tx, task1, "cache-tab"); err != nil {
		t.Fatal(err)
	}
	if _, err := Create(tx, task2, "fix-login"); err != nil {
		t.Fatal(err)
	}
	got, err := AllIn(tx)
	if err != nil {
		t.Fatal(err)
	}
	want := []Session{{ID: task1, Key: task1, Name: "cache-tab"}, {ID: task2, Key: task2, Name: "fix-login"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("AllIn = %+v, want %+v", got, want)
	}
}

// sandboxServer points tmux at a server of this test's own, which no other
// test or run shares. tmux leaves the server's socket file behind when it
// exits, so the test removes it at its end, after newSession's sessions end.
func sandboxServer(t *testing.T) {
	t.Helper()
	label := fmt.Sprintf("wisp-session-%d-%s", os.Getpid(), t.Name())
	t.Setenv("WISP_TMUX_SOCKET", label)
	dir := os.Getenv("TMUX_TMPDIR")
	if dir == "" {
		dir = "/tmp"
	}
	socket := filepath.Join(dir, fmt.Sprintf("tmux-%d", os.Getuid()), label)
	t.Cleanup(func() { _ = os.Remove(socket) }) // none when no server started
}

// newSession starts a detached session whose first window is named window,
// and ends it when the test ends. Once every session ends, the server exits.
func newSession(t *testing.T, name, window string) {
	t.Helper()
	if _, err := tmux.NewSession(tmux.NewSessionOptions{Name: name, Window: window, Dir: t.TempDir(), Format: "#{window_id}"}); err != nil {
		t.Fatalf("new session %s: %v", name, err)
	}
	t.Cleanup(func() {
		if err := tmux.KillSession(name); err != nil {
			t.Errorf("kill session %s: %v", name, err)
		}
	})
}

func TestRunningListsWindowsInOrder(t *testing.T) {
	sandboxServer(t)
	newSession(t, "a", "x")
	y, err := tmux.NewWindow("a", "y", t.TempDir(), "#{window_id}")
	if err != nil {
		t.Fatal(err)
	}
	newSession(t, "b", "z")

	got, err := Running()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || len(got["b"]) != 1 {
		t.Fatalf("Running = %+v, want sessions a and b", got)
	}
	a := got["a"]
	if len(a) != 2 || a[0].Index != 0 || a[0].Name != "x" || a[1].Index != 1 || a[1].Name != "y" || a[1].ID != y {
		t.Errorf("a's windows = %+v, want 0 x, then 1 y (%s)", a, y)
	}
	if a[0].ID == "" || !strings.HasPrefix(a[0].ID, "@") {
		t.Errorf("a's first window id = %q, want @N", a[0].ID)
	}
}

func TestRunningWithNoServerIsEmpty(t *testing.T) {
	t.Setenv("WISP_TMUX_SOCKET", fmt.Sprintf("wisp-no-server-%d-%s", os.Getpid(), t.Name()))
	got, err := Running()
	if err != nil || len(got) != 0 {
		t.Errorf("Running = %+v, %v; want an empty map and no error", got, err)
	}
	if got == nil {
		t.Error("Running gave a nil map, want an empty one")
	}
}

// Without a UTF-8 locale (launchd, env -i, a run-shell hook), tmux prints a
// format's tabs as _. A running session must still read as running.
func TestRunningWithoutAUTF8Locale(t *testing.T) {
	sandboxServer(t)
	newSession(t, "a", "x")
	for _, k := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
		t.Setenv(k, "") // restores the value at the end
		if err := os.Unsetenv(k); err != nil {
			t.Fatal(err)
		}
	}
	got, err := Running()
	if err != nil {
		t.Fatal(err)
	}
	if a := got["a"]; len(a) != 1 || a[0].Name != "x" {
		t.Errorf("Running = %+v, want session a with window x", got)
	}
}

// tmux printing windows that don't parse, as it does when it escapes a
// format's tabs, is an error, so Gather reports it rather than reading
// nothing as running.
func TestOutputWhereNoWindowParsesIsAnError(t *testing.T) {
	if _, err := parseWindows("a_@1_0_x\nb_@2_0_y\n"); err == nil {
		t.Error("parseWindows of lines with no tabs: no error")
	}
	got, err := parseWindows("")
	if err != nil || len(got) != 0 {
		t.Errorf("parseWindows(\"\") = %+v, %v; want an empty map and no error", got, err)
	}
	got, err = parseWindows("a\t@1\t0\tx\n")
	if err != nil || len(got["a"]) != 1 {
		t.Errorf("parseWindows of one window = %+v, %v; want session a", got, err)
	}
}

// A task session's window is a repo's when it's named repo:window.
func TestIsRepoWindow(t *testing.T) {
	for _, c := range []struct {
		window, repo string
		want         bool
	}{
		{"backend:server", "backend", true},
		{"backend:setup", "backend", true},
		{"backend", "backend", false},
		{"backend-api:server", "backend", false},
		{"frontend:server", "backend", false},
		{"claude", "backend", false},
	} {
		if got := IsRepoWindow(c.window, c.repo); got != c.want {
			t.Errorf("IsRepoWindow(%q, %q) = %v, want %v", c.window, c.repo, got, c.want)
		}
	}
}
