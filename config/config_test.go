package config

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadDefaults(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.toml")
	// No file — should return defaults

	cfg, err := LoadFromPath(configPath)
	if err != nil {
		t.Fatalf("LoadFromPath() error: %v", err)
	}

	home, _ := os.UserHomeDir()
	wantDir := filepath.Join(home, "worktrees")
	if cfg.WorktreeDir != wantDir {
		t.Errorf("WorktreeDir = %q, want %q", cfg.WorktreeDir, wantDir)
	}
	if cfg.DefaultBaseRef != "" {
		t.Errorf("DefaultBaseRef = %q, want empty", cfg.DefaultBaseRef)
	}
	if len(cfg.Windows) != 3 {
		t.Errorf("Windows len = %d, want 3", len(cfg.Windows))
	}
}

func TestLoadWithHooks(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.toml")

	content := `
worktree_dir = "~/worktrees"

[hooks]
after-worktree-create = ["git config user.email 'work@me.com'"]

[repos."github.com/acme/app".hooks]
after-worktree-create = ["npm install", "cp .env.example .env"]
`
	if err := os.WriteFile(configPath, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadFromPath(configPath)
	if err != nil {
		t.Fatalf("LoadFromPath() error: %v", err)
	}

	if len(cfg.Hooks) == 0 {
		t.Fatal("expected global hooks")
	}
	cmds := cfg.Hooks["after-worktree-create"]
	if len(cmds) != 1 || cmds[0] != "git config user.email 'work@me.com'" {
		t.Errorf("global hooks = %v", cmds)
	}

	repo, ok := cfg.Repos["github.com/acme/app"]
	if !ok {
		t.Fatal("missing repo config")
	}
	repoCmds := repo.Hooks["after-worktree-create"]
	if len(repoCmds) != 2 || repoCmds[0] != "npm install" {
		t.Errorf("repo hooks = %v", repoCmds)
	}
}

func TestLoadWarnsOnUnknownKeys(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.toml")

	content := `
worktree_dir = "~/worktrees"
unknown_key = true
`
	if err := os.WriteFile(configPath, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	oldStderr := os.Stderr
	r, w, _ := os.Pipe()
	os.Stderr = w

	_, err := LoadFromPath(configPath)

	w.Close()
	var buf bytes.Buffer
	io.Copy(&buf, r)
	os.Stderr = oldStderr

	if err != nil {
		t.Fatalf("LoadFromPath() error: %v", err)
	}

	if !strings.Contains(buf.String(), "unknown_key") {
		t.Errorf("expected warning about unknown_key, got: %q", buf.String())
	}
}

func TestLoadNoWarningsOnValidConfig(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.toml")

	content := `
worktree_dir = "~/worktrees"
default_base_ref = "main"

[[windows]]
name = "editor"
command = "nvim"

[hooks]
after-worktree-create = ["echo hello"]

[repos."github.com/acme/app".hooks]
after-worktree-create = ["npm install"]
`
	if err := os.WriteFile(configPath, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	oldStderr := os.Stderr
	r, w, _ := os.Pipe()
	os.Stderr = w

	_, err := LoadFromPath(configPath)

	w.Close()
	var buf bytes.Buffer
	io.Copy(&buf, r)
	os.Stderr = oldStderr

	if err != nil {
		t.Fatalf("LoadFromPath() error: %v", err)
	}
	if buf.Len() != 0 {
		t.Errorf("expected no warnings, got: %q", buf.String())
	}
}
