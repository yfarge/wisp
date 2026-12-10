package config

import (
	"os"
	"path/filepath"
	"testing"

	pconfig "wisp/lib/domain-platform-config/config"
)

func TestWorktreeDirIsOnlyTheOldRoot(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "config.toml")
	if err := os.WriteFile(path, []byte("worktree_dir = \"~/worktrees\"\ndefault_base_ref = \"main\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := pconfig.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	s, err := Decode(f, home)
	if err != nil {
		t.Fatal(err)
	}
	if s.OldRoot != filepath.Join(home, "worktrees") {
		t.Errorf("OldRoot = %q", s.OldRoot)
	}
	if s.DefaultBaseRef != "main" {
		t.Errorf("DefaultBaseRef = %q", s.DefaultBaseRef)
	}
}

func TestNoOldRootOrBaseRefByDefault(t *testing.T) {
	f, err := pconfig.Load(filepath.Join(t.TempDir(), "none.toml"))
	if err != nil {
		t.Fatal(err)
	}
	s, err := Decode(f, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if s != (Section{}) {
		t.Errorf("Section = %+v, want empty", s)
	}
}
