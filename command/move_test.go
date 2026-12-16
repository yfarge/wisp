package command

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMoveDirMovesTheConfigAndItsOwnPaths(t *testing.T) {
	base := t.TempDir()
	old, nw := filepath.Join(base, "ws"), filepath.Join(base, "wisp")
	if err := os.MkdirAll(filepath.Join(old, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, "scripts", "backend.sh"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, "config.toml"), []byte(
		"setup = [\"~/.config/ws/scripts/backend.sh\", \""+old+"/scripts/x.sh\", \"~/.config/wsx/y\"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := moveDir(old, nw, "~/.config/ws", "~/.config/wisp"); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(nw, "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	want := "setup = [\"~/.config/wisp/scripts/backend.sh\", \"" + nw + "/scripts/x.sh\", \"~/.config/wsx/y\"]\n"
	if string(got) != want {
		t.Errorf("config.toml =\n%s\nwant\n%s", got, want)
	}
	if _, err := os.Stat(filepath.Join(nw, "scripts", "backend.sh")); err != nil {
		t.Error("scripts didn't move")
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Error("the old folder is still there")
	}
	if err := moveDir(old, nw, "~/.config/ws", "~/.config/wisp"); err != nil {
		t.Errorf("second call: %v", err)
	}
}
