package client

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaultPathsFollowXDGStateHome(t *testing.T) {
	home, state := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", state)
	p, err := DefaultPaths()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(state, "wisp")
	want := Paths{
		Dir:    dir,
		Socket: filepath.Join(dir, "wispd.sock"),
		Lock:   filepath.Join(dir, "wispd.lock"),
		Spool:  filepath.Join(dir, "spool"),
		Log:    filepath.Join(dir, "logs", "wispd.log"),
		DB:     filepath.Join(dir, "wisp.db"),
	}
	if p != want {
		t.Errorf("DefaultPaths = %+v, want %+v", p, want)
	}
}

func TestDefaultPathsFallBackToLocalState(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", "")
	want := filepath.Join(home, ".local", "state", "wisp")
	p, err := DefaultPaths()
	if err != nil {
		t.Fatal(err)
	}
	if p.Dir != want {
		t.Errorf("Dir = %q, want %q", p.Dir, want)
	}
}

func TestDefaultPathsFailWithoutAHomeFolder(t *testing.T) {
	t.Setenv("HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	if _, err := DefaultPaths(); err == nil {
		t.Error("DefaultPaths succeeded with no HOME and no XDG_STATE_HOME")
	}
}

func TestCheckRefusesASocketPathOverTheLimit(t *testing.T) {
	ok := PathsIn("/tmp/wisp")
	if err := ok.Check(); err != nil {
		t.Errorf("short path: %v", err)
	}
	long := PathsIn("/" + strings.Repeat("d", MaxSocketPath))
	err := long.Check()
	if err == nil {
		t.Fatal("Check accepted a socket path over the limit")
	}
	if !strings.Contains(err.Error(), long.Socket) {
		t.Errorf("error %q doesn't name the path", err)
	}
	if !strings.Contains(err.Error(), "bytes") {
		t.Errorf("error %q doesn't give the length", err)
	}
	// Exactly at the limit passes.
	edge := PathsIn("/" + strings.Repeat("d", MaxSocketPath-len("/wispd.sock")-1))
	if len(edge.Socket) != MaxSocketPath {
		t.Fatalf("test setup: len = %d", len(edge.Socket))
	}
	if err := edge.Check(); err != nil {
		t.Errorf("path of %d bytes: %v", MaxSocketPath, err)
	}
}
