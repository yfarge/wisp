package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

type Window struct {
	Name    string `toml:"name"`
	Command string `toml:"command"`
}

type RepoConfig struct {
	SetupCommands []string `toml:"setup_commands"`
}

type Config struct {
	WorktreeDir    string                `toml:"worktree_dir"`
	DefaultBaseRef string                `toml:"default_base_ref"`
	Windows        []Window              `toml:"windows"`
	Repos          map[string]RepoConfig `toml:"repos"`
}

func LoadFromPath(path string) (*Config, error) {
	cfg := defaults()

	_, statErr := os.Stat(path)
	if statErr != nil && os.IsNotExist(statErr) {
		// File doesn't exist, return defaults
	} else if statErr != nil {
		return nil, statErr
	} else {
		meta, err := toml.DecodeFile(path, cfg)
		if err != nil {
			return nil, err
		}
		for _, key := range meta.Undecoded() {
			fmt.Fprintf(os.Stderr, "wt: warning: unknown config key %q\n", key)
		}
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	cfg.WorktreeDir = expandTilde(cfg.WorktreeDir, home)
	return cfg, nil
}

func Load() (*Config, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}

	path := filepath.Join(home, ".config", "wt", "config.toml")
	return LoadFromPath(path)
}

func defaults() *Config {
	return &Config{
		WorktreeDir:    "~/worktrees",
		DefaultBaseRef: "",
		Windows: []Window{
			{Name: "editor", Command: "nvim ."},
			{Name: "claude", Command: "claude"},
			{Name: "terminal", Command: ""},
		},
	}
}

func expandTilde(path string, home string) string {
	if strings.HasPrefix(path, "~/") {
		return filepath.Join(home, path[2:])
	}
	if path == "~" {
		return home
	}
	return path
}
