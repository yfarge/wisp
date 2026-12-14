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
	var warnings bytes.Buffer
	s, err := Decode(path, home, &warnings)
	if err != nil {
		return nil, err
	}
	warnOnce(os.Stderr, warnings.String())

	return &Config{
		TasksDir:       s.Task.TasksDir,
		OldRoot:        s.Worktree.OldRoot,
		DefaultBaseRef: s.Worktree.DefaultBaseRef,
		Windows:        s.Session.Windows,
		Exec:           s.Setup.Exec,
		Setup:          s.Repo.Setup,
		Teardown:       s.Repo.Teardown,
		Hooks:          s.Repo.Hooks,
		Repos:          s.Repo.Repos,
		Restore:        s.Agent.Restore,
		Task:           s.Task.Task,
	}, nil
}

// Sections is each domain's section of config.toml.
type Sections struct {
	Task     taskconfig.Section
	Worktree worktreeconfig.Section
	Repo     repoconfig.Section
	Setup    setupconfig.Section
	Session  sessionconfig.Section
	Agent    agentconfig.Section
}

// Decode reads config.toml at path, a missing file as an empty one: each
// domain decodes its own section, in this order, with home for ~. Once all
// have, it writes its warnings to warn, a line each: unknown keys, and keys
// a section ignores.
func Decode(path, home string, warn io.Writer) (Sections, error) {
	f, err := pconfig.Load(path)
	if err != nil {
		return Sections{}, err
	}
	var s Sections
	if s.Task, err = taskconfig.Decode(f, home); err != nil {
		return Sections{}, err
	}
	if s.Worktree, err = worktreeconfig.Decode(f, home); err != nil {
		return Sections{}, err
	}
	if s.Repo, err = repoconfig.Decode(f, home); err != nil {
		return Sections{}, err
	}
	if s.Setup, err = setupconfig.Decode(f, home); err != nil {
		return Sections{}, err
	}
	if s.Session, err = sessionconfig.Decode(f, home); err != nil {
		return Sections{}, err
	}
	if s.Agent, err = agentconfig.Decode(f, home); err != nil {
		return Sections{}, err
	}
	for _, key := range f.Undecoded() {
		fmt.Fprintf(warn, "wisp: warning: unknown config key %q\n", key)
	}
	s.Repo.Warn(warn, path)
	s.Task.WarnIgnored(warn)
	return s, nil
}

func Load() (*Config, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	path := filepath.Join(home, ".config", "wisp", "config.toml")
	return LoadFromPath(path)
}

// Sections is c split back into each domain's section, for the domains'
// code a command calls, until 7b.32 has every command read the sections.
func (c *Config) Sections() Sections {
	return Sections{
		Task:     taskconfig.Section{TasksDir: c.TasksDir, Task: c.Task},
		Worktree: worktreeconfig.Section{OldRoot: c.OldRoot, DefaultBaseRef: c.DefaultBaseRef},
		Repo:     repoconfig.Section{Setup: c.Setup, Teardown: c.Teardown, Hooks: c.Hooks, Repos: c.Repos},
		Setup:    setupconfig.Section{Exec: c.Exec},
		Session:  sessionconfig.Section{Windows: c.Windows},
		Agent:    agentconfig.Section{Restore: c.Restore},
	}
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
