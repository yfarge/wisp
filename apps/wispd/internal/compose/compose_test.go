package compose

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/gateway/process"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

type logs []string

func (l *logs) logf(format string, args ...any) { *l = append(*l, fmt.Sprintf(format, args...)) }

func TestLoadConfigDecodesEachSectionAndLogsTheWarnings(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "config.toml")
	if err := os.WriteFile(path, []byte("tasks_dir = \"~/tasks\"\nbogus = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var l logs
	cfg, err := LoadConfig(path, home, l.logf)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(home, "tasks"); cfg.Task.TasksDir != want {
		t.Errorf("Task.TasksDir = %q, want %q", cfg.Task.TasksDir, want)
	}
	if want := `wisp: warning: unknown config key "bogus"`; len(l) != 1 || l[0] != want {
		t.Errorf("logged %q, want [%q]", l, want)
	}
}

func TestLoadConfigWithNoFileIsTheDefaults(t *testing.T) {
	home := t.TempDir()
	var l logs
	cfg, err := LoadConfig(filepath.Join(home, "none.toml"), home, l.logf)
	if err != nil || cfg.Task.TasksDir == "" || len(l) != 0 {
		t.Errorf("LoadConfig = %+v, %v, logged %q; want the defaults, quietly", cfg.Task, err, l)
	}
}

func TestOpenMigratesAndSaysSo(t *testing.T) {
	p := filepath.Join(t.TempDir(), "wisp.db")
	var l logs
	st, err := Open(p, l.logf)
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	if want := fmt.Sprintf("wispd: migrating wisp.db to %d", sqlite.Schema()); len(l) != 1 || l[0] != want {
		t.Errorf("logged %q, want [%q]", l, want)
	}

	l = nil
	st, err = Open(p, l.logf)
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	if len(l) != 0 {
		t.Errorf("opening a current store logged %q, want nothing", l)
	}
}

func TestOpenRefusesADamagedDatabase(t *testing.T) {
	p := filepath.Join(t.TempDir(), "wisp.db")
	if err := os.WriteFile(p, []byte(strings.Repeat("not a database ", 10)), 0o600); err != nil {
		t.Fatal(err)
	}
	var l logs
	if _, err := Open(p, l.logf); err == nil || !strings.Contains(err.Error(), "is damaged or is not a SQLite database") {
		t.Errorf("Open = %v, want the damaged-database error", err)
	}
}

// No pane, or no socket, is no session, and tmux isn't asked.
func TestPaneSessionOfNoPaneIsNone(t *testing.T) {
	for _, c := range [][2]string{{"", ""}, {"/tmp/tmux-501/default", ""}, {"", "%1"}} {
		if s := PaneSession(c[0], c[1]); s != "" {
			t.Errorf("PaneSession(%q, %q) = %q, want none", c[0], c[1], s)
		}
	}
}

// tmuxServer points tmux at a server of this test's own (tmux -L), which
// no other test or run shares, and ends it, and only it, when the test
// ends.
func tmuxServer(t *testing.T) {
	t.Helper()
	label := fmt.Sprintf("wisp-compose-%d-%s", os.Getpid(), strings.ReplaceAll(t.Name(), "/", "-"))
	t.Setenv("WISP_TMUX_SOCKET", label)
	dir := os.Getenv("TMUX_TMPDIR")
	if dir == "" {
		dir = "/tmp"
	}
	t.Cleanup(func() {
		if err := tmux.KillServer(); err != nil && !errors.Is(err, tmux.ErrNoServer) {
			t.Errorf("ending the test's tmux server: %v", err)
		}
		_ = os.Remove(filepath.Join(dir, fmt.Sprintf("tmux-%d", os.Getuid()), label))
	})
}

// A pane's session is found on wispd's own tmux server, and only for a
// caller of that server: pane ids repeat across servers.
func TestPaneSessionIsAskedOfWispdsOwnServer(t *testing.T) {
	tmuxServer(t)
	if err := tmux.CreateSession("s1", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	out, err := tmux.DisplayMessage("s1", "#{pane_id}\t#{socket_path}")
	if err != nil {
		t.Fatal(err)
	}
	pane, socket, _ := strings.Cut(out, "\t")
	if s := PaneSession(socket, pane); s != "s1" {
		t.Errorf("PaneSession(its socket, %s) = %q, want s1", pane, s)
	}
	if s := PaneSession(socket+"-other", pane); s != "" {
		t.Errorf("PaneSession(another socket, %s) = %q, want none", pane, s)
	}
	if s := PaneSession(socket, "%9999"); s != "" {
		t.Errorf("PaneSession(its socket, an unknown pane) = %q, want none", s)
	}
}

// The composer's tmux errors are logged once for each distinct text in a
// row: a lasting failure isn't logged on every read.
func TestComposerLogsATmuxErrorOncePerChange(t *testing.T) {
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var l logs
	c := Composer(st, NewShared(Config{}), l.logf)
	for _, e := range []string{"a", "a", "b", "b", "a"} {
		c.Report(errors.New(e))
	}
	want := []string{
		"tmux failed; tasks read as not running: a",
		"tmux failed; tasks read as not running: b",
		"tmux failed; tasks read as not running: a",
	}
	if fmt.Sprint(l) != fmt.Sprint(want) {
		t.Errorf("logged %q, want %q", l, want)
	}
}

// A run with no owner has none alive; this process is alive.
func TestOwnerAlive(t *testing.T) {
	if live, err := OwnerAlive(run.Owner{}); live || err != nil {
		t.Errorf("no owner: %v, %v; want not alive", live, err)
	}
	started, err := process.Started(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if live, err := OwnerAlive(run.Owner{PID: os.Getpid(), Started: started}); !live || err != nil {
		t.Errorf("this process: %v, %v; want alive", live, err)
	}
}
