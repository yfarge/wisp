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

func TestLoadSetupExecAndWaitForSetup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	content := `
exec = "mise exec --"
setup = ["echo global"]

[[windows]]
name = "server"
command = "pnpm dev"
wait_for_setup = true

[repos."github.com/acme/app"]
setup = ["pnpm install", "pnpm setup:cert"]
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Exec != "mise exec --" {
		t.Errorf("Exec = %q", cfg.Exec)
	}
	if !cfg.Windows[0].WaitForSetup {
		t.Error("wait_for_setup not read")
	}
	got := strings.Join(cfg.SetupFor("github.com/acme/app"), "|")
	if got != "echo global|pnpm install|pnpm setup:cert" {
		t.Errorf("SetupFor(app) = %q, want global then repo commands", got)
	}
	if got := strings.Join(cfg.SetupFor("github.com/acme/other"), "|"); got != "echo global" {
		t.Errorf("SetupFor(other) = %q, want only the global command", got)
	}
}

func TestConfiguredWindowsReplaceTheDefaultsWhole(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	os.WriteFile(path, []byte("[[windows]]\nname = \"claude\"\n\n[[windows]]\nname = \"shell\"\n"), 0o644)

	cfg, err := LoadFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Windows) != 2 {
		t.Fatalf("windows = %+v, want 2", cfg.Windows)
	}
	for _, w := range cfg.Windows {
		if w.Command != "" {
			t.Errorf("window %q got command %q from the defaults", w.Name, w.Command)
		}
	}
}

func TestRestoreAllowDefaultsToClaudeAndOmp(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	cfg, err := LoadFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(cfg.Restore.Allow, ",") != "claude,omp" {
		t.Errorf("default allow = %q", cfg.Restore.Allow)
	}
	os.WriteFile(path, []byte("[restore]\nallow = [\"claude\", \"aider\"]\n"), 0o644)
	cfg, _ = LoadFromPath(path)
	if strings.Join(cfg.Restore.Allow, ",") != "claude,aider" {
		t.Errorf("configured allow = %q", cfg.Restore.Allow)
	}
	os.WriteFile(path, []byte("[restore]\nallow = [\"aider\"]\n"), 0o644)
	cfg, _ = LoadFromPath(path)
	if strings.Join(cfg.Restore.Allow, ",") != "aider" {
		t.Errorf("a shorter allow list = %q, want just aider", cfg.Restore.Allow)
	}
}

func TestRepoHooksAreARepoOwnHooksOrNone(t *testing.T) {
	cfg := &Config{Repos: map[string]RepoConfig{"github.com/acme/app": {Hooks: map[string][]string{"before-workspace-remove": {"./drop.sh"}}}}}
	if got := cfg.RepoHooks("github.com/acme/app"); len(got["before-workspace-remove"]) != 1 {
		t.Errorf("RepoHooks(app) = %v", got)
	}
	if got := cfg.RepoHooks("github.com/acme/other"); got != nil {
		t.Errorf("RepoHooks(other) = %v, want none", got)
	}
}

func TestTaskClaudeSettingsIsReadWithTheHomeExpanded(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	os.WriteFile(path, []byte("[task]\nclaude_settings = \"~/work/.claude/settings.json\"\n"), 0o644)
	cfg, err := LoadFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	home, _ := os.UserHomeDir()
	if cfg.Task.ClaudeSettings != filepath.Join(home, "work/.claude/settings.json") {
		t.Errorf("ClaudeSettings = %q", cfg.Task.ClaudeSettings)
	}
}

func TestMoveDirMovesTheConfigAndItsOwnPaths(t *testing.T) {
	base := t.TempDir()
	old, nw := filepath.Join(base, "ws"), filepath.Join(base, "wisp")
	os.MkdirAll(filepath.Join(old, "scripts"), 0o755)
	os.WriteFile(filepath.Join(old, "scripts", "backend.sh"), []byte("#!/bin/sh\n"), 0o755)
	os.WriteFile(filepath.Join(old, "config.toml"), []byte(
		"setup = [\"~/.config/ws/scripts/backend.sh\", \""+old+"/scripts/x.sh\", \"~/.config/wsx/y\"]\n"), 0o644)
	if err := MoveDir(old, nw, "~/.config/ws", "~/.config/wisp"); err != nil {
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
	if err := MoveDir(old, nw, "~/.config/ws", "~/.config/wisp"); err != nil {
		t.Errorf("second call: %v", err)
	}
}
