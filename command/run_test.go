package command

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"wisp/lib/common/errs"
)

// isolatedState is stateDir with a HOME of its own, for a test that runs a
// command in this process. HOME holds .config/wisp/config.toml, whose
// tasks_dir is $HOME/tasks, followed by any toml given. Claude Code's
// config is under that HOME too, never CLAUDE_CONFIG_DIR. It returns HOME.
func isolatedState(t *testing.T, toml ...string) string {
	t.Helper()
	stateDir(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	dir := filepath.Join(home, ".config", "wisp")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	config := fmt.Sprintf("tasks_dir = %q\n", filepath.Join(home, "tasks")) + strings.Join(toml, "\n")
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	return home
}

// usageErr checks that err is a usage text, printed as it is: code usage,
// Plain, and the text want.
func usageErr(t *testing.T, err error, want string) {
	t.Helper()
	e, ok := err.(*errs.Error)
	switch {
	case !ok:
		t.Errorf("error %v (%T), want the usage text %q", err, err, want)
	case e.Code != errs.Usage || !e.Plain:
		t.Errorf("error %q has code %q, Plain %v; want usage, Plain", e, e.Code, e.Plain)
	case e.Error() != want:
		t.Errorf("usage text %q, want %q", e, want)
	}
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

// stdoutOf is what f prints on stdout, as stderrOf is for stderr.
func stdoutOf(t *testing.T, f func()) string {
	t.Helper()
	file, err := os.Create(filepath.Join(t.TempDir(), "stdout"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	old := os.Stdout
	os.Stdout = file
	defer func() { os.Stdout = old }()
	f()
	data, err := os.ReadFile(file.Name())
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// The helpers above read an error as cli.Message and cli.ExitCode do.
func TestUsageErrAndCodeErrReadTheErrorAsTheAppDoes(t *testing.T) {
	usageErr(t, errs.UsageText("usage: wisp x"), "usage: wisp x")
	codeErr(t, fmt.Errorf("x: %w", errs.New(errs.NotFound, "no task called %s", "y")), errs.NotFound, "x: no task called y")
}
