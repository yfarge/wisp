package config

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	agentconfig "wisp/lib/domain-agent/config"
	pconfig "wisp/lib/domain-platform-config/config"
	repoconfig "wisp/lib/domain-repo/config"
	sessionconfig "wisp/lib/domain-session/config"
	setupconfig "wisp/lib/domain-setup/config"
	taskconfig "wisp/lib/domain-task/config"
	worktreeconfig "wisp/lib/domain-worktree/config"
)

// The sections are owned by their domains; these names keep callers as
// they were.
type (
	Window     = sessionconfig.Window
	RepoConfig = repoconfig.RepoConfig
	Restore    = agentconfig.Restore
	Task       = taskconfig.Task
)

type Config struct {
	// TasksDir is where every task's folder lives.
	TasksDir string
	// OldRoot is the folder the old layout kept worktrees in, read from
	// worktree_dir. It has no default: empty means there is none.
	OldRoot        string
	DefaultBaseRef string
	Windows        []Window
	// Exec goes in front of every setup, teardown and hook command, such
	// as "mise exec --", so each runs with its branch's tool versions.
	Exec string
	// Setup runs in a window of its own, after the global commands.
	Setup []string
	// Teardown runs before a worktree is removed, after the global
	// commands.
	Teardown []string
	// Hooks holds after-worktree-rename, and the old remove hooks'
	// commands, which TeardownFor runs.
	Hooks   map[string][]string
	Repos   map[string]RepoConfig
	Restore Restore
	Task    Task
}

var (
	warnedMu sync.Mutex
	warned   = map[string]bool{}
)

// warnOnce writes each line of text to w unless this process has already
// printed that line, so a command that loads the config twice warns once.
func warnOnce(w io.Writer, text string) {
	warnedMu.Lock()
	defer warnedMu.Unlock()
	for _, line := range strings.SplitAfter(text, "\n") {
		if line == "" || warned[line] {
			continue
		}
		warned[line] = true
		fmt.Fprint(w, line)
	}
}

func LoadFromPath(path string) (*Config, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	f, err := pconfig.Load(path)
	if err != nil {
		return nil, err
	}
	// Each domain decodes its own section, in this order.
	task, err := taskconfig.Decode(f, home)
	if err != nil {
		return nil, err
	}
	wt, err := worktreeconfig.Decode(f, home)
	if err != nil {
		return nil, err
	}
	repo, err := repoconfig.Decode(f, home)
	if err != nil {
		return nil, err
	}
	setup, err := setupconfig.Decode(f, home)
	if err != nil {
		return nil, err
	}
	session, err := sessionconfig.Decode(f, home)
	if err != nil {
		return nil, err
	}
	agent, err := agentconfig.Decode(f, home)
	if err != nil {
		return nil, err
	}

	var warnings bytes.Buffer
	for _, key := range f.Undecoded() {
		fmt.Fprintf(&warnings, "wisp: warning: unknown config key %q\n", key)
	}
	repo.Warn(&warnings, path)
	task.WarnIgnored(&warnings)
	warnOnce(os.Stderr, warnings.String())

	return &Config{
		TasksDir:       task.TasksDir,
		OldRoot:        wt.OldRoot,
		DefaultBaseRef: wt.DefaultBaseRef,
		Windows:        session.Windows,
		Exec:           setup.Exec,
		Setup:          repo.Setup,
		Teardown:       repo.Teardown,
		Hooks:          repo.Hooks,
		Repos:          repo.Repos,
		Restore:        agent.Restore,
		Task:           task.Task,
	}, nil
}

func Load() (*Config, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	path := filepath.Join(home, ".config", "wisp", "config.toml")
	return LoadFromPath(path)
}

// SetupFor returns the setup commands for a repo: the global ones, then
// the repo's own.
func (c *Config) SetupFor(repo string) []string {
	return repoconfig.Section{Setup: c.Setup, Repos: c.Repos}.SetupFor(repo)
}

// TeardownFor returns the teardown commands for a repo: the global ones,
// then the repo's own, then the old remove hooks' commands, global then
// the repo's.
func (c *Config) TeardownFor(repo string) []string {
	return repoconfig.Section{Teardown: c.Teardown, Hooks: c.Hooks, Repos: c.Repos}.TeardownFor(repo)
}

// RepoHooks returns a repo's own hooks, or nil.
func (c *Config) RepoHooks(repo string) map[string][]string {
	return repoconfig.Section{Repos: c.Repos}.RepoHooks(repo)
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
