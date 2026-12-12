package compose

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/gateway/process"
	"wisp/lib/gateway/sqlite"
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

// No pane is no session, and tmux isn't asked. (A pane tmux knows needs a
// tmux server, which these tests don't start.)
func TestPaneSessionOfNoPaneIsNone(t *testing.T) {
	if s := PaneSession(""); s != "" {
		t.Errorf("PaneSession(\"\") = %q, want none", s)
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
