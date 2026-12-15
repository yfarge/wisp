package client_test

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"wisp/lib/client"
)

// An app's log is in logs/ in wispd's state folder.
func TestLogFileIsInTheStateFoldersLogs(t *testing.T) {
	p := client.PathsIn("/state/wisp")
	if got, want := p.LogFile("hook.log"), "/state/wisp/logs/hook.log"; got != want {
		t.Errorf("LogFile = %q, want %q", got, want)
	}
}

// AppLog adds a stamped line, and more under it, making the folder; it
// appends.
func TestAppLogAppendsStampedLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "logs", "hook.log")
	client.AppLog(path, "first", "")
	client.AppLog(path, "second", "  a stack\n\n")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	stamp := `\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(Z|[+-]\d\d:\d\d) `
	want := regexp.MustCompile(`^` + stamp + `first\n` + stamp + `second\na stack\n$`)
	if !want.Match(b) {
		t.Errorf("log = %q, want two stamped lines and the stack", b)
	}
	if fi, err := os.Stat(filepath.Dir(path)); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("logs/ = %v (%v), want 0700", fi.Mode(), err)
	}
}

// A log AppLog can't write is dropped: it never fails its caller.
func TestAppLogDropsWhatItCantWrite(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	client.AppLog(filepath.Join(file, "logs", "hook.log"), "lost", "") // a file where its folder would be
}

// An app's log with no Paths at hand is in the default state folder's
// logs/; with no XDG_STATE_HOME and no home folder, the folder is
// relative, as the store's is.
func TestDefaultLogFileIsInTheDefaultStateFolder(t *testing.T) {
	state := t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	if got, want := client.DefaultLogFile("hook.log"), filepath.Join(state, "wisp", "logs", "hook.log"); got != want {
		t.Errorf("DefaultLogFile = %q, want %q", got, want)
	}
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("HOME", "")
	if got, want := client.DefaultLogFile("purge.log"), filepath.Join(".local", "state", "wisp", "logs", "purge.log"); got != want {
		t.Errorf("with no home: DefaultLogFile = %q, want %q", got, want)
	}
}
