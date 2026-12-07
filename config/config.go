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
	// WaitForSetup holds the command until setup succeeds (dev servers,
	// test watchers).
	WaitForSetup bool `toml:"wait_for_setup"`
}

type RepoConfig struct {
	Setup []string            `toml:"setup"`
	Hooks map[string][]string `toml:"hooks"`
}

// Restore says which resume commands run when a session is rebuilt.
type Restore struct {
	// Allow lists the programs whose recorded resume commands run; any
	// other command is typed at the prompt without running.
	Allow []string `toml:"allow"`
}

// Task configures task folders.
type Task struct {
	// ClaudeSettings is a hand-written Claude Code settings file linked
	// into each task folder as .claude/settings.json, so the repos'
	// guardrails apply to a Claude started there.
	ClaudeSettings string `toml:"claude_settings"`
}

type Config struct {
	WorktreeDir    string   `toml:"worktree_dir"`
	DefaultBaseRef string   `toml:"default_base_ref"`
	Windows        []Window `toml:"windows"`
	// Exec goes in front of every setup command and lifecycle hook, such
	// as "mise exec --", so each runs with its branch's tool versions.
	Exec string `toml:"exec"`
	// Setup runs in a window of its own, after the global commands.
	Setup   []string              `toml:"setup"`
	Hooks   map[string][]string   `toml:"hooks"`
	Repos   map[string]RepoConfig `toml:"repos"`
	Restore Restore               `toml:"restore"`
	Task    Task                  `toml:"task"`
}

func LoadFromPath(path string) (*Config, error) {
	cfg := defaults()

	_, statErr := os.Stat(path)
	if statErr != nil && os.IsNotExist(statErr) {
		// File doesn't exist, return defaults
	} else if statErr != nil {
		return nil, statErr
	} else {
		// Decode onto no windows: the decoder fills an existing slice in
		// place, so a window without a command would get a default's.
		defaultWindows := cfg.Windows
		cfg.Windows = nil
		meta, err := toml.DecodeFile(path, cfg)
		if err != nil {
			return nil, err
		}
		if !meta.IsDefined("windows") {
			cfg.Windows = defaultWindows
		}
		for _, key := range meta.Undecoded() {
			fmt.Fprintf(os.Stderr, "wisp: warning: unknown config key %q\n", key)
		}
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	cfg.WorktreeDir = expandTilde(cfg.WorktreeDir, home)
	if cfg.Task.ClaudeSettings != "" {
		cfg.Task.ClaudeSettings = expandTilde(cfg.Task.ClaudeSettings, home)
	}
	return cfg, nil
}

func Load() (*Config, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	path := filepath.Join(home, ".config", "wisp", "config.toml")
	return LoadFromPath(path)
}

func defaults() *Config {
	return &Config{
		WorktreeDir:    "~/worktrees",
		Restore:        Restore{Allow: []string{"claude", "omp"}},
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

// SetupFor returns the setup commands for a repo: the global ones, then
// the repo's own.
func (c *Config) SetupFor(repo string) []string {
	cmds := append([]string{}, c.Setup...)
	if rc, ok := c.Repos[repo]; ok {
		cmds = append(cmds, rc.Setup...)
	}
	return cmds
}

// RepoHooks returns a repo's own lifecycle hooks, or nil.
func (c *Config) RepoHooks(repo string) map[string][]string {
	if rc, ok := c.Repos[repo]; ok && repo != "" {
		return rc.Hooks
	}
	return nil
}

// MoveDir moves the config folder from oldDir (ws's, before it was renamed
// wisp) to newDir, once, and points config.toml's paths into the old
// folder at the new one: both the absolute form and the ~ form (oldTilde,
// newTilde). A newDir that exists is left alone.
func MoveDir(oldDir, newDir, oldTilde, newTilde string) error {
	if _, err := os.Stat(newDir); err == nil {
		return nil
	}
	if _, err := os.Stat(oldDir); err != nil {
		return nil
	}
	if err := os.Rename(oldDir, newDir); err != nil {
		return err
	}
	path := filepath.Join(newDir, "config.toml")
	b, err := os.ReadFile(path)
	if err != nil {
		return nil // no config
	}
	s := string(b)
	for _, r := range [][2]string{{oldDir, newDir}, {oldTilde, newTilde}} {
		s = strings.ReplaceAll(s, r[0]+"/", r[1]+"/")
	}
	if s == string(b) {
		return nil
	}
	return os.WriteFile(path, []byte(s), 0o644)
}
