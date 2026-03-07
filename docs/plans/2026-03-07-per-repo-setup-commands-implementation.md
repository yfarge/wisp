# Per-Repo Setup Commands Implementation Plan

> **For Claude:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task.

**Goal:** Replace global `setup_commands` with per-repo sections keyed by normalized git remote URL.

**Architecture:** Add `RepoConfig` struct and `Repos` map to `Config`. Normalize remote URLs to match config keys. Detect origin remote at create-time and resolve setup commands from the matching repo section.

**Tech Stack:** Go, TOML (BurntSushi/toml)

---

### Task 1: Add NormalizeRemoteURL function with tests

**Files:**
- Create: `internal/config/remote.go`
- Create: `internal/config/remote_test.go`

**Step 1: Write the failing tests**

```go
package config

import "testing"

func TestNormalizeRemoteURL(t *testing.T) {
	tests := []struct {
		name string
		input string
		want  string
	}{
		{"https with .git", "https://github.com/acme/app.git", "github.com/acme/app"},
		{"https without .git", "https://github.com/acme/app", "github.com/acme/app"},
		{"ssh colon syntax", "git@github.com:acme/app.git", "github.com/acme/app"},
		{"ssh colon no .git", "git@github.com:acme/app", "github.com/acme/app"},
		{"ssh protocol", "ssh://git@github.com/acme/app.git", "github.com/acme/app"},
		{"ssh protocol no .git", "ssh://git@github.com/acme/app", "github.com/acme/app"},
		{"https trailing slash", "https://github.com/acme/app/", "github.com/acme/app"},
		{"already normalized", "github.com/acme/app", "github.com/acme/app"},
		{"empty string", "", ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := NormalizeRemoteURL(tt.input)
			if got != tt.want {
				t.Errorf("NormalizeRemoteURL(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}
```

**Step 2: Run test to verify it fails**

Run: `cd ~/worktrees/wt-improver && go test ./internal/config/ -run TestNormalizeRemoteURL -v`
Expected: FAIL — `NormalizeRemoteURL` not defined

**Step 3: Write minimal implementation**

```go
package config

import "strings"

// NormalizeRemoteURL strips protocol, auth, and .git suffix from a git remote URL.
// Examples:
//   "https://github.com/acme/app.git" -> "github.com/acme/app"
//   "git@github.com:acme/app.git"     -> "github.com/acme/app"
//   "ssh://git@github.com/acme/app"   -> "github.com/acme/app"
func NormalizeRemoteURL(raw string) string {
	if raw == "" {
		return ""
	}

	s := raw

	// Strip ssh:// or https:// protocol
	for _, prefix := range []string{"ssh://", "https://", "http://"} {
		s = strings.TrimPrefix(s, prefix)
	}

	// Strip user@ prefix (e.g., git@)
	if at := strings.Index(s, "@"); at != -1 {
		s = s[at+1:]
	}

	// Convert colon syntax (git@host:path) to slash
	// Only if there's a colon that's not part of a port (no slash before it)
	if colon := strings.Index(s, ":"); colon != -1 {
		// Check it's not a port (next char would be a digit or slash)
		rest := s[colon+1:]
		if !strings.HasPrefix(rest, "/") && !strings.HasPrefix(rest, "//") {
			s = s[:colon] + "/" + rest
		}
	}

	// Strip .git suffix
	s = strings.TrimSuffix(s, ".git")

	// Strip trailing slash
	s = strings.TrimRight(s, "/")

	return s
}
```

**Step 4: Run test to verify it passes**

Run: `cd ~/worktrees/wt-improver && go test ./internal/config/ -run TestNormalizeRemoteURL -v`
Expected: PASS — all 9 cases green

**Step 5: Commit**

```bash
git add internal/config/remote.go internal/config/remote_test.go
git commit -m "feat: add NormalizeRemoteURL for per-repo config matching"
```

---

### Task 2: Add RepoConfig and update Config struct with tests

**Files:**
- Modify: `internal/config/config.go:16-21` (Config struct)
- Modify: `internal/config/config.go:45-56` (defaults function)
- Create: `internal/config/config_test.go`

**Step 1: Write the failing test for config parsing**

```go
package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadReposSection(t *testing.T) {
	// Create a temp config file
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

	// Verify repos parsed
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
```

**Step 2: Run test to verify it fails**

Run: `cd ~/worktrees/wt-improver && go test ./internal/config/ -run TestLoad -v`
Expected: FAIL — `LoadFromPath` not defined, `RepoConfig` not defined, `Repos` field missing

**Step 3: Update config.go**

Update the `Config` struct — remove `SetupCommands`, add `RepoConfig` and `Repos`:

```go
type RepoConfig struct {
	SetupCommands []string `toml:"setup_commands"`
}

type Config struct {
	WorktreeDir    string                `toml:"worktree_dir"`
	DefaultBaseRef string                `toml:"default_base_ref"`
	Windows        []Window              `toml:"windows"`
	Repos          map[string]RepoConfig `toml:"repos"`
}
```

Update `defaults()` — remove `SetupCommands: nil`:

```go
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
```

Add `LoadFromPath` (extract from `Load` for testability):

```go
func LoadFromPath(path string) (*Config, error) {
	cfg := defaults()

	if _, err := os.Stat(path); os.IsNotExist(err) {
		return cfg, nil
	}

	if _, err := toml.DecodeFile(path, cfg); err != nil {
		return nil, err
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
```

**Step 4: Run test to verify it passes**

Run: `cd ~/worktrees/wt-improver && go test ./internal/config/ -run TestLoad -v`
Expected: PASS

**Step 5: Verify the whole project still compiles**

Run: `cd ~/worktrees/wt-improver && go build ./...`
Expected: FAIL — `create.go:82` references `cfg.SetupCommands` which no longer exists. This is expected and will be fixed in Task 4. For now, temporarily comment out the reference to keep it building, or proceed to Task 3 and fix in Task 4.

Actually — to keep the build green, temporarily change `create.go:82` to use an empty slice:

```go
// Run setup commands only if we just created the worktree
if !wtExisted {
	// TODO: replace with per-repo setup commands (Task 4)
}
```

Run: `cd ~/worktrees/wt-improver && go build ./...`
Expected: PASS

**Step 6: Commit**

```bash
git add internal/config/config.go internal/config/config_test.go internal/command/create.go
git commit -m "feat: add RepoConfig struct and Repos map to Config

Remove global SetupCommands field. Add LoadFromPath for testability.
Temporarily disable setup command execution (restored in next task)."
```

---

### Task 3: Add SetupCommandsForRepo method with tests

**Files:**
- Modify: `internal/config/remote.go` (add method)
- Modify: `internal/config/remote_test.go` (add tests)

**Step 1: Write the failing tests**

Add to `internal/config/remote_test.go`:

```go
func TestSetupCommandsForRepo(t *testing.T) {
	cfg := &Config{
		Repos: map[string]RepoConfig{
			"github.com/acme/frontend": {
				SetupCommands: []string{"npm install"},
			},
			"github.com/acme/api": {
				SetupCommands: []string{"go mod download"},
			},
		},
	}

	tests := []struct {
		name      string
		remoteURL string
		wantLen   int
		wantFirst string
	}{
		{"exact match", "github.com/acme/frontend", 1, "npm install"},
		{"https url", "https://github.com/acme/frontend.git", 1, "npm install"},
		{"ssh url", "git@github.com:acme/api.git", 1, "go mod download"},
		{"no match", "github.com/other/repo", 0, ""},
		{"empty url", "", 0, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := cfg.SetupCommandsForRepo(tt.remoteURL)
			if len(got) != tt.wantLen {
				t.Errorf("SetupCommandsForRepo(%q) len = %d, want %d", tt.remoteURL, len(got), tt.wantLen)
			}
			if tt.wantLen > 0 && got[0] != tt.wantFirst {
				t.Errorf("SetupCommandsForRepo(%q)[0] = %q, want %q", tt.remoteURL, got[0], tt.wantFirst)
			}
		})
	}
}

func TestSetupCommandsForRepoNilRepos(t *testing.T) {
	cfg := &Config{}
	got := cfg.SetupCommandsForRepo("https://github.com/acme/app.git")
	if got != nil {
		t.Errorf("expected nil, got %v", got)
	}
}
```

**Step 2: Run test to verify it fails**

Run: `cd ~/worktrees/wt-improver && go test ./internal/config/ -run TestSetupCommandsForRepo -v`
Expected: FAIL — `SetupCommandsForRepo` not defined

**Step 3: Write minimal implementation**

Add to `internal/config/remote.go`:

```go
// SetupCommandsForRepo returns the setup commands for the repo matching the
// given remote URL. Returns nil if no match is found.
func (c *Config) SetupCommandsForRepo(remoteURL string) []string {
	if len(c.Repos) == 0 {
		return nil
	}

	normalized := NormalizeRemoteURL(remoteURL)
	if normalized == "" {
		return nil
	}

	if repo, ok := c.Repos[normalized]; ok {
		return repo.SetupCommands
	}
	return nil
}
```

**Step 4: Run test to verify it passes**

Run: `cd ~/worktrees/wt-improver && go test ./internal/config/ -run TestSetupCommandsForRepo -v`
Expected: PASS

**Step 5: Commit**

```bash
git add internal/config/remote.go internal/config/remote_test.go
git commit -m "feat: add SetupCommandsForRepo method for per-repo resolution"
```

---

### Task 4: Add DetectRemoteURL and wire up create.go

**Files:**
- Modify: `internal/config/remote.go` (add DetectRemoteURL)
- Modify: `internal/command/create.go:80-92` (wire up)

**Step 1: Add DetectRemoteURL function**

Add to `internal/config/remote.go`:

```go
import (
	"os/exec"
	"strings"
)
```

```go
// DetectRemoteURL returns the origin remote URL for the git repo in the
// current directory. Returns empty string if no remote is configured.
func DetectRemoteURL() string {
	out, err := exec.Command("git", "remote", "get-url", "origin").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
```

**Step 2: Update create.go to use per-repo setup commands**

Replace the setup commands block in `create.go` (lines 80-92) with:

```go
	// Run setup commands only if we just created the worktree
	if !wtExisted {
		remoteURL := config.DetectRemoteURL()
		setupCmds := cfg.SetupCommandsForRepo(remoteURL)
		for _, setupCmd := range setupCmds {
			fmt.Printf("wt: running setup: %s\n", setupCmd)
			cmd := exec.Command("sh", "-c", setupCmd)
			cmd.Dir = wtPath
			cmd.Stdout = os.Stdout
			cmd.Stderr = os.Stderr
			if err := cmd.Run(); err != nil {
				fatal("setup command failed (%s): %v", setupCmd, err)
			}
		}
	}
```

**Step 3: Verify build**

Run: `cd ~/worktrees/wt-improver && go build ./...`
Expected: PASS

**Step 4: Run all tests**

Run: `cd ~/worktrees/wt-improver && go test ./... -v`
Expected: PASS

**Step 5: Commit**

```bash
git add internal/config/remote.go internal/command/create.go
git commit -m "feat: wire per-repo setup commands into create flow

DetectRemoteURL reads origin remote, SetupCommandsForRepo resolves
which commands to run. No setup commands run if repo has no match."
```

---

### Task 5: Update README

**Files:**
- Modify: `README.md:56-80` (Configuration section)

**Step 1: Update the Configuration section**

Replace the config example in README.md to show per-repo setup_commands instead of global:

```toml
worktree_dir = "~/worktrees"
default_base_ref = "main"

[[windows]]
name = "editor"
command = "nvim ."

[[windows]]
name = "claude"
command = "claude"

[[windows]]
name = "terminal"
command = ""

[repos."github.com/acme/frontend"]
setup_commands = ["npm install"]

[repos."github.com/acme/api"]
setup_commands = ["go mod download", "cp .env.example .env"]
```

Update the description text below it:

```
All fields are optional. Defaults: worktrees in `~/worktrees`, three windows (editor, claude, terminal). Setup commands are configured per-repo, keyed by normalized git remote URL (protocol and `.git` suffix stripped).
```

**Step 2: Commit**

```bash
git add README.md
git commit -m "docs: update README with per-repo setup_commands config"
```
