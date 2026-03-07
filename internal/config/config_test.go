package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadReposSection(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.toml")

	content := `
worktree_dir = "~/worktrees"

[repos."github.com/acme/frontend"]
setup_commands = ["npm install"]

[repos."github.com/acme/api"]
setup_commands = ["go mod download", "cp .env.example .env"]
`
	if err := os.WriteFile(configPath, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadFromPath(configPath)
	if err != nil {
		t.Fatalf("LoadFromPath() error: %v", err)
	}

	if len(cfg.Repos) != 2 {
		t.Fatalf("expected 2 repos, got %d", len(cfg.Repos))
	}

	fe, ok := cfg.Repos["github.com/acme/frontend"]
	if !ok {
		t.Fatal("missing repo github.com/acme/frontend")
	}
	if len(fe.SetupCommands) != 1 || fe.SetupCommands[0] != "npm install" {
		t.Errorf("frontend setup_commands = %v, want [npm install]", fe.SetupCommands)
	}

	api, ok := cfg.Repos["github.com/acme/api"]
	if !ok {
		t.Fatal("missing repo github.com/acme/api")
	}
	if len(api.SetupCommands) != 2 {
		t.Errorf("api setup_commands length = %d, want 2", len(api.SetupCommands))
	}
}

func TestLoadNoReposSection(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.toml")

	content := `worktree_dir = "~/worktrees"`
	if err := os.WriteFile(configPath, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadFromPath(configPath)
	if err != nil {
		t.Fatalf("LoadFromPath() error: %v", err)
	}

	if cfg.Repos != nil && len(cfg.Repos) != 0 {
		t.Errorf("expected nil or empty repos, got %v", cfg.Repos)
	}
}
