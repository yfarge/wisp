package picker

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"wisp/lib/common/errs"
	"wisp/lib/testkit"
)

// These tests run the real wisp binary against a sandbox (testkit): a fake
// HOME, its own state folder and a private tmux server. They never touch
// your tmux, config, state or worktrees.

func TestMain(m *testing.M) { os.Exit(testkit.Main(m)) }

// sandbox is testkit's, with the methods this package's tests add.
type sandbox struct{ *testkit.Sandbox }

// newSandbox is testkit.NewSandbox, for this package's sandbox methods.
func newSandbox(t *testing.T, config string) *sandbox {
	t.Helper()
	return &sandbox{testkit.NewSandbox(t, config)}
}

// isolatedState gives a test that runs a command in this process a HOME
// and a state folder of its own, with a wispd there (testkit.DaemonIn)
// that made the store. HOME holds .config/wisp/config.toml, whose
// tasks_dir is $HOME/tasks. Claude Code's config is under that HOME too,
// never CLAUDE_CONFIG_DIR. It clears WISP_STATE_DIR and TMUX_PANE. It
// returns HOME. It is the CLI's tests' isolatedState.
func isolatedState(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	dir := filepath.Join(home, ".config", "wisp")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	config := fmt.Sprintf("tasks_dir = %q\n", filepath.Join(home, "tasks"))
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	testkit.DaemonIn(t, home)
	t.Setenv("WISP_STATE_DIR", "")
	t.Setenv("TMUX_PANE", "") // no tmux lookups for the actor
	return home
}

// codeErr checks that err has the code code and the text want, and is
// printed after "wisp: " (not Plain).
func codeErr(t *testing.T, err error, code errs.Code, want string) {
	t.Helper()
	if err == nil {
		t.Errorf("no error, want %s %q", code, want)
		return
	}
	if got := errs.CodeOf(err); got != code {
		t.Errorf("error %q has code %q, want %q", err, got, code)
	}
	if e, ok := err.(*errs.Error); ok && e.Plain {
		t.Errorf("error %q is Plain, want it printed after wisp: ", err)
	}
	if err.Error() != want {
		t.Errorf("error %q, want %q", err, want)
	}
}

// stderrOf runs f and gives what it wrote to stderr.
func stderrOf(t *testing.T, f func()) string {
	t.Helper()
	file, err := os.Create(filepath.Join(t.TempDir(), "stderr"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	old := os.Stderr
	os.Stderr = file
	defer func() { os.Stderr = old }()
	f()
	data, err := os.ReadFile(file.Name())
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
