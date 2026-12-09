# ws: Workspace Orchestrator CLI — Implementation Plan

> **For agentic workers:** REQUIRED: Use superpowers:subagent-driven-development (if subagents available) or superpowers:executing-plans to implement this plan. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Rewrite the `wt` CLI as `ws`, anchoring on a persistent workspace record instead of branch names.

**Architecture:** Clean rewrite in the same repo. Flat package structure (no `internal/`). Workspace records stored as JSON files at `~/.config/ws/workspaces/<name>.json`. Config-driven hooks replace the gRPC plugin system. Go module renamed from `wt` to `ws`.

**Tech Stack:** Go 1.25, `github.com/BurntSushi/toml` (config parsing), `encoding/json` (workspace records), `os/exec` (git/tmux shells), `log/slog` (debug logging)

**Spec:** `docs/superpowers/specs/2026-03-12-ws-restructure-design.md`

**Note on workspace record:** The workspace record includes a `repo_name` field (the git directory basename, e.g., `app`) in addition to the `repo` field (the normalized remote URL). This ensures the tmux session name (`<repo_name>/<workspace_name>`) can be derived consistently by all commands — including `ws remove` and `ws list` which may run outside a git repo.

---

## Chunk 1: Core Packages (log, workspace, config)

### Task 1: Scaffold project and log package

**Files:**
- Modify: `go.mod`
- Create: `log/log.go`
- Create: `log/log_test.go`

Note: Changing the go.mod module from `wt` to `ws` will break the existing `internal/` imports. This is intentional — the old code will be deleted in a later task.

- [ ] **Step 1: Update go.mod module name**

Change the module name from `wt` to `ws`:

```
// go.mod — change first line only
module ws
```

- [ ] **Step 2: Write log package**

```go
// log/log.go
package log

import (
	"log/slog"
	"os"
)

var logger *slog.Logger

func Init(verbose bool) {
	level := slog.LevelInfo
	if verbose {
		level = slog.LevelDebug
	}
	logger = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
		Level: level,
	}))
}

func Debug(msg string, args ...any) { logger.Debug(msg, args...) }
func Info(msg string, args ...any)  { logger.Info(msg, args...) }
func Warn(msg string, args ...any)  { logger.Warn(msg, args...) }
func Error(msg string, args ...any) { logger.Error(msg, args...) }
```

- [ ] **Step 3: Write log test**

```go
// log/log_test.go
package log

import "testing"

func TestInitDoesNotPanic(t *testing.T) {
	Init(false)
	Debug("test debug")
	Info("test info")
}

func TestInitVerboseDoesNotPanic(t *testing.T) {
	Init(true)
	Debug("test debug verbose")
}
```

- [ ] **Step 4: Run test**

Run: `cd ~/worktrees/wt/restructure-wt && go test ./log/... -v`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add log/log.go log/log_test.go go.mod
git commit -m "feat: scaffold ws project with log package"
```

---

### Task 2: Workspace record CRUD

**Files:**
- Create: `workspace/workspace.go`
- Create: `workspace/workspace_test.go`

- [ ] **Step 1: Write the failing tests**

```go
// workspace/workspace_test.go
package workspace

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func testDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "ws-test")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WISP_STATE_DIR", dir)
	return dir
}

func TestSaveAndLoad(t *testing.T) {
	testDir(t)
	w := &Workspace{
		Name:         "my-feature",
		Repo:         "github.com/acme/app",
		RepoName:     "app",
		WorktreePath: "/tmp/worktrees/app/my-feature",
		CreatedAt:    time.Date(2026, 3, 12, 10, 0, 0, 0, time.UTC),
	}

	if err := Save(w); err != nil {
		t.Fatalf("Save() error: %v", err)
	}

	got, err := Load("my-feature")
	if err != nil {
		t.Fatalf("Load() error: %v", err)
	}

	if got.Name != w.Name {
		t.Errorf("Name = %q, want %q", got.Name, w.Name)
	}
	if got.Repo != w.Repo {
		t.Errorf("Repo = %q, want %q", got.Repo, w.Repo)
	}
	if got.RepoName != w.RepoName {
		t.Errorf("RepoName = %q, want %q", got.RepoName, w.RepoName)
	}
	if got.WorktreePath != w.WorktreePath {
		t.Errorf("WorktreePath = %q, want %q", got.WorktreePath, w.WorktreePath)
	}
	if !got.CreatedAt.Equal(w.CreatedAt) {
		t.Errorf("CreatedAt = %v, want %v", got.CreatedAt, w.CreatedAt)
	}
}

func TestExists(t *testing.T) {
	testDir(t)

	if Exists("nonexistent") {
		t.Error("Exists() = true for nonexistent workspace")
	}

	w := &Workspace{
		Name:         "test-ws",
		Repo:         "github.com/acme/app",
		RepoName:     "app",
		WorktreePath: "/tmp/test",
		CreatedAt:    time.Now().UTC(),
	}
	if err := Save(w); err != nil {
		t.Fatal(err)
	}

	if !Exists("test-ws") {
		t.Error("Exists() = false for saved workspace")
	}
}

func TestDelete(t *testing.T) {
	testDir(t)

	w := &Workspace{
		Name:         "to-delete",
		Repo:         "github.com/acme/app",
		RepoName:     "app",
		WorktreePath: "/tmp/test",
		CreatedAt:    time.Now().UTC(),
	}
	if err := Save(w); err != nil {
		t.Fatal(err)
	}

	if err := Delete("to-delete"); err != nil {
		t.Fatalf("Delete() error: %v", err)
	}

	if Exists("to-delete") {
		t.Error("workspace still exists after Delete()")
	}
}

func TestList(t *testing.T) {
	testDir(t)

	for _, name := range []string{"ws-a", "ws-b", "ws-c"} {
		w := &Workspace{
			Name:         name,
			Repo:         "github.com/acme/app",
			RepoName:     "app",
			WorktreePath: "/tmp/" + name,
			CreatedAt:    time.Now().UTC(),
		}
		if err := Save(w); err != nil {
			t.Fatal(err)
		}
	}

	list, err := List()
	if err != nil {
		t.Fatalf("List() error: %v", err)
	}

	if len(list) != 3 {
		t.Errorf("List() len = %d, want 3", len(list))
	}
}

func TestLoadNotFound(t *testing.T) {
	testDir(t)

	_, err := Load("nonexistent")
	if err == nil {
		t.Error("Load() expected error for nonexistent workspace")
	}
}

func TestValidateName(t *testing.T) {
	tests := []struct {
		name  string
		valid bool
	}{
		{"my-feature", true},
		{"feature_123", true},
		{"UPPERCASE", true},
		{"a", true},
		{"_internal", true},
		{"-flag", true},
		{"has spaces", false},
		{"has/slash", false},
		{"has.dot", false},
		{"", false},
		{"has:colon", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateName(tt.name)
			if tt.valid && err != nil {
				t.Errorf("ValidateName(%q) unexpected error: %v", tt.name, err)
			}
			if !tt.valid && err == nil {
				t.Errorf("ValidateName(%q) expected error, got nil", tt.name)
			}
		})
	}
}

func TestSessionName(t *testing.T) {
	w := &Workspace{
		Name:     "my-feature",
		RepoName: "app",
	}
	got := w.SessionName()
	if got != "app/my-feature" {
		t.Errorf("SessionName() = %q, want %q", got, "app/my-feature")
	}
}

func TestSessionNameNoRepo(t *testing.T) {
	w := &Workspace{
		Name:     "my-feature",
		RepoName: "",
	}
	got := w.SessionName()
	if got != "my-feature" {
		t.Errorf("SessionName() = %q, want %q", got, "my-feature")
	}
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./workspace/... -v`
Expected: FAIL — package does not exist yet

- [ ] **Step 3: Write minimal implementation**

```go
// workspace/workspace.go
package workspace

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

type Workspace struct {
	Name         string    `json:"name"`
	Repo         string    `json:"repo"`
	RepoName     string    `json:"repo_name"`
	WorktreePath string    `json:"worktree_path"`
	CreatedAt    time.Time `json:"created_at"`
}

// SessionName returns the tmux session name for this workspace.
func (w *Workspace) SessionName() string {
	if w.RepoName == "" {
		return w.Name
	}
	return w.RepoName + "/" + w.Name
}

var validName = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

func ValidateName(name string) error {
	if !validName.MatchString(name) {
		return fmt.Errorf("invalid workspace name '%s': must contain only alphanumeric characters, hyphens, and underscores", name)
	}
	return nil
}

// stateDir returns the directory where workspace records are stored.
// Uses WISP_STATE_DIR env var for testing, otherwise ~/.config/ws/workspaces.
func stateDir() (string, error) {
	if d := os.Getenv("WISP_STATE_DIR"); d != "" {
		return d, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "ws", "workspaces"), nil
}

func pathFor(name string) (string, error) {
	dir, err := stateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, name+".json"), nil
}

func Save(w *Workspace) error {
	dir, err := stateDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	p, err := pathFor(w.Name)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(w, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(p, data, 0644)
}

func Load(name string) (*Workspace, error) {
	p, err := pathFor(name)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, fmt.Errorf("workspace '%s' not found", name)
	}
	var w Workspace
	if err := json.Unmarshal(data, &w); err != nil {
		return nil, err
	}
	return &w, nil
}

func Exists(name string) bool {
	p, err := pathFor(name)
	if err != nil {
		return false
	}
	_, err = os.Stat(p)
	return err == nil
}

func Delete(name string) error {
	p, err := pathFor(name)
	if err != nil {
		return err
	}
	return os.Remove(p)
}

func List() ([]*Workspace, error) {
	dir, err := stateDir()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var result []*Workspace
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".json" {
			continue
		}
		name := e.Name()[:len(e.Name())-5] // strip .json
		w, err := Load(name)
		if err != nil {
			continue
		}
		result = append(result, w)
	}
	return result, nil
}
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./workspace/... -v`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add workspace/
git commit -m "feat: add workspace record CRUD package"
```

---

### Task 3: Config package with hooks schema

**Files:**
- Create: `config/config.go`
- Create: `config/config_test.go`

- [ ] **Step 1: Write the failing tests**

```go
// config/config_test.go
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
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./config/... -v -run 'TestLoadDefaults|TestLoadWithHooks|TestLoadWarnsOnUnknownKeys|TestLoadNoWarningsOnValidConfig'`
Expected: FAIL — new config types don't exist

- [ ] **Step 3: Write minimal implementation**

```go
// config/config.go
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
	Hooks map[string][]string `toml:"hooks"`
}

type Config struct {
	WorktreeDir    string                `toml:"worktree_dir"`
	DefaultBaseRef string                `toml:"default_base_ref"`
	Windows        []Window              `toml:"windows"`
	Hooks          map[string][]string   `toml:"hooks"`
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
			fmt.Fprintf(os.Stderr, "ws: warning: unknown config key %q\n", key)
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
	path := filepath.Join(home, ".config", "ws", "config.toml")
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
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./config/... -v -run 'TestLoadDefaults|TestLoadWithHooks|TestLoadWarnsOnUnknownKeys|TestLoadNoWarningsOnValidConfig'`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add config/config.go config/config_test.go
git commit -m "feat: add config package with hooks schema"
```

---

### Task 4: Carry over remote URL and repo name detection

**Files:**
- Create: `config/remote.go`
- Create: `config/remote_test.go`
- Create: `config/repo.go`
- Create: `config/repo_test.go`

- [ ] **Step 1: Write config/remote.go**

Carry over `NormalizeRemoteURL` and `DetectRemoteURL` from `internal/config/remote.go`. Remove the `SetupCommandsForRepo` method (replaced by hooks).

```go
// config/remote.go
package config

import (
	"os/exec"
	"strings"
)

// DetectRemoteURL returns the origin remote URL for the git repo in the
// current directory. Returns empty string if no remote is configured.
func DetectRemoteURL() string {
	out, err := exec.Command("git", "remote", "get-url", "origin").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// NormalizeRemoteURL converts a git remote URL (https, ssh, git@ formats)
// into a normalized form like "github.com/acme/app" for use as config keys.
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

	// Convert colon syntax (git@host:path) to slash, handling host:port/path
	if colon := strings.Index(s, ":"); colon != -1 {
		rest := s[colon+1:]
		if strings.HasPrefix(rest, "/") || strings.HasPrefix(rest, "//") {
			// Already slash-separated
		} else if slash := strings.Index(rest, "/"); slash != -1 && isNumeric(rest[:slash]) {
			// Port number: host:port/path -> host/path
			s = s[:colon] + rest[slash:]
		} else {
			// Colon syntax: host:owner/repo -> host/owner/repo
			s = s[:colon] + "/" + rest
		}
	}

	s = strings.TrimSuffix(s, ".git")
	s = strings.TrimRight(s, "/")

	return s
}

func isNumeric(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}
```

- [ ] **Step 2: Write config/remote_test.go**

```go
// config/remote_test.go
package config

import "testing"

func TestNormalizeRemoteURL(t *testing.T) {
	tests := []struct {
		name  string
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
		{"ssh with port", "ssh://git@gitlab.corp.com:2222/team/repo.git", "gitlab.corp.com/team/repo"},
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

- [ ] **Step 3: Write config/repo.go**

Note: Error message is generic — the command layer adds context.

```go
// config/repo.go
package config

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
)

// DetectRepoName returns the repository name derived from the git root
// directory basename. Works from both the main repo and worktrees.
func DetectRepoName() (string, error) {
	out, err := exec.Command("git", "rev-parse", "--path-format=absolute", "--git-common-dir").Output()
	if err != nil {
		return "", fmt.Errorf("not inside a git repository")
	}
	gitCommonDir := strings.TrimSpace(string(out))
	repoRoot := filepath.Dir(gitCommonDir)
	return filepath.Base(repoRoot), nil
}
```

- [ ] **Step 4: Write config/repo_test.go**

```go
// config/repo_test.go
package config

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestDetectRepoName(t *testing.T) {
	dir := t.TempDir()
	repoDir := filepath.Join(dir, "my-cool-app")
	if err := os.MkdirAll(repoDir, 0755); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command("git", "init")
	cmd.Dir = repoDir
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}

	origDir, _ := os.Getwd()
	defer os.Chdir(origDir)

	if err := os.Chdir(repoDir); err != nil {
		t.Fatal(err)
	}

	got, err := DetectRepoName()
	if err != nil {
		t.Fatalf("DetectRepoName() error: %v", err)
	}
	if got != "my-cool-app" {
		t.Errorf("DetectRepoName() = %q, want %q", got, "my-cool-app")
	}
}

func TestDetectRepoNameFromWorktree(t *testing.T) {
	dir := t.TempDir()
	repoDir := filepath.Join(dir, "my-app")
	if err := os.MkdirAll(repoDir, 0755); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command("git", "init")
	cmd.Dir = repoDir
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}

	cmd = exec.Command("git", "commit", "--allow-empty", "-m", "init")
	cmd.Dir = repoDir
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}

	wtDir := filepath.Join(dir, "worktrees", "test")
	cmd = exec.Command("git", "worktree", "add", "-b", "test", wtDir)
	cmd.Dir = repoDir
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}

	origDir, _ := os.Getwd()
	defer os.Chdir(origDir)

	if err := os.Chdir(wtDir); err != nil {
		t.Fatal(err)
	}

	got, err := DetectRepoName()
	if err != nil {
		t.Fatalf("DetectRepoName() error: %v", err)
	}
	if got != "my-app" {
		t.Errorf("DetectRepoName() = %q, want %q", got, "my-app")
	}
}

func TestDetectRepoNameNotGitRepo(t *testing.T) {
	dir := t.TempDir()

	origDir, _ := os.Getwd()
	defer os.Chdir(origDir)

	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}

	_, err := DetectRepoName()
	if err == nil {
		t.Fatal("expected error for non-git directory")
	}
}
```

- [ ] **Step 5: Run all config tests**

Run: `go test ./config/... -v`
Expected: PASS

- [ ] **Step 6: Commit**

```bash
git add config/remote.go config/remote_test.go config/repo.go config/repo_test.go
git commit -m "feat: carry over remote URL normalization and repo detection"
```

---

## Chunk 2: Infrastructure Packages (worktree, tmux, hook)

### Task 5: Worktree package

**Files:**
- Create: `worktree/worktree.go`
- Create: `worktree/worktree_test.go`

- [ ] **Step 1: Write the failing test**

```go
// worktree/worktree_test.go
package worktree

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestExists(t *testing.T) {
	dir := t.TempDir()
	if !Exists(dir) {
		t.Errorf("Exists(%q) = false, want true", dir)
	}
	if Exists(dir + "/nonexistent") {
		t.Error("Exists() = true for nonexistent path")
	}
}

func TestRemoveSkipsNonexistent(t *testing.T) {
	err := Remove("/tmp/definitely-does-not-exist-ws-test")
	if err != nil {
		t.Errorf("Remove() error for nonexistent path: %v", err)
	}
}

func TestCreateAndRemove(t *testing.T) {
	dir := t.TempDir()
	repoDir := filepath.Join(dir, "repo")
	if err := os.MkdirAll(repoDir, 0755); err != nil {
		t.Fatal(err)
	}

	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repoDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %s", args, out)
		}
	}
	run("init")
	run("commit", "--allow-empty", "-m", "init")

	wtPath := filepath.Join(dir, "wt-test")

	origDir, _ := os.Getwd()
	defer os.Chdir(origDir)
	os.Chdir(repoDir)

	// Create worktree with new branch
	if err := Create(wtPath, "test-branch", ""); err != nil {
		t.Fatalf("Create() error: %v", err)
	}

	if !Exists(wtPath) {
		t.Error("worktree not created")
	}

	// Remove worktree (pass wtPath as context for git to find the repo)
	if err := Remove(wtPath); err != nil {
		t.Fatalf("Remove() error: %v", err)
	}

	if Exists(wtPath) {
		t.Error("worktree still exists after Remove()")
	}
}

func TestCreateWithExistingBranch(t *testing.T) {
	dir := t.TempDir()
	repoDir := filepath.Join(dir, "repo")
	if err := os.MkdirAll(repoDir, 0755); err != nil {
		t.Fatal(err)
	}

	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repoDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %s", args, out)
		}
	}
	run("init")
	run("commit", "--allow-empty", "-m", "init")
	run("branch", "existing-branch")

	wtPath := filepath.Join(dir, "wt-existing")

	origDir, _ := os.Getwd()
	defer os.Chdir(origDir)
	os.Chdir(repoDir)

	// Create worktree checking out existing branch
	if err := Create(wtPath, "existing-branch", ""); err != nil {
		t.Fatalf("Create() error: %v", err)
	}

	if !Exists(wtPath) {
		t.Error("worktree not created for existing branch")
	}

	// Cleanup
	Remove(wtPath)
}

func TestCreateWithBaseRef(t *testing.T) {
	dir := t.TempDir()
	repoDir := filepath.Join(dir, "repo")
	if err := os.MkdirAll(repoDir, 0755); err != nil {
		t.Fatal(err)
	}

	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repoDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %s", args, out)
		}
	}
	run("init")
	run("commit", "--allow-empty", "-m", "init")

	wtPath := filepath.Join(dir, "wt-baseref")

	origDir, _ := os.Getwd()
	defer os.Chdir(origDir)
	os.Chdir(repoDir)

	// Create worktree with explicit base ref
	if err := Create(wtPath, "new-from-head", "HEAD"); err != nil {
		t.Fatalf("Create() error: %v", err)
	}

	if !Exists(wtPath) {
		t.Error("worktree not created with base ref")
	}

	// Cleanup
	Remove(wtPath)
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./worktree/... -v`
Expected: FAIL — package doesn't exist

- [ ] **Step 3: Write implementation**

Note: `Remove` uses `git -C <path>` so it works even when the caller is outside the git repo. Git resolves the parent repo from the worktree's `.git` file.

```go
// worktree/worktree.go
package worktree

import (
	"os"
	"os/exec"
)

func Exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// Create creates a git worktree at path. If branchName already exists as a
// branch, it checks it out. Otherwise, creates a new branch with -b.
// baseRef is the starting point (empty string = HEAD).
func Create(path string, branchName string, baseRef string) error {
	if Exists(path) {
		return nil
	}

	// Check if a local branch with this name already exists
	check := exec.Command("git", "rev-parse", "--verify", "refs/heads/"+branchName)
	branchExists := check.Run() == nil

	var cmd *exec.Cmd
	if branchExists {
		cmd = exec.Command("git", "worktree", "add", path, branchName)
	} else if baseRef != "" {
		cmd = exec.Command("git", "worktree", "add", "-b", branchName, path, baseRef)
	} else {
		cmd = exec.Command("git", "worktree", "add", "-b", branchName, path)
	}

	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// Remove removes a git worktree. Uses -C to operate from the worktree path
// itself, so git can resolve the parent repo without relying on the caller's
// cwd being inside a git repo.
func Remove(path string) error {
	if !Exists(path) {
		return nil
	}
	cmd := exec.Command("git", "-C", path, "worktree", "remove", "--force", path)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./worktree/... -v`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add worktree/
git commit -m "feat: add worktree package with create/remove/exists"
```

---

### Task 6: Tmux package

**Files:**
- Create: `tmux/tmux.go`
- Create: `tmux/tmux_test.go`

- [ ] **Step 1: Write tmux package**

Carry over from `internal/tmux/tmux.go` and add `SetupSession` (moved from `internal/command/session.go`):

```go
// tmux/tmux.go
package tmux

import (
	"os"
	"os/exec"
	"strings"
	"syscall"
)

func SessionExists(name string) bool {
	cmd := exec.Command("tmux", "has-session", "-t", name)
	return cmd.Run() == nil
}

func CreateSession(name string, workdir string) error {
	if SessionExists(name) {
		return nil
	}
	cmd := exec.Command("tmux", "new-session", "-d", "-s", name, "-c", workdir)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func RenameWindow(session string, name string) error {
	cmd := exec.Command("tmux", "rename-window", "-t", session+":0", name)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func CreateWindow(session string, name string, workdir string) error {
	cmd := exec.Command("tmux", "new-window", "-t", session, "-n", name, "-c", workdir)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func SendCommand(session string, window string, command string) error {
	target := session + ":" + window
	cmd := exec.Command("tmux", "send-keys", "-t", target, command, "Enter")
	return cmd.Run()
}

func SelectWindow(session string, index int) error {
	target := session + ":0"
	cmd := exec.Command("tmux", "select-window", "-t", target)
	return cmd.Run()
}

func KillSession(name string) error {
	if !SessionExists(name) {
		return nil
	}
	cmd := exec.Command("tmux", "kill-session", "-t", name)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func CurrentSession() string {
	if os.Getenv("TMUX") == "" {
		return ""
	}
	out, err := exec.Command("tmux", "display-message", "-p", "#S").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func AttachOrSwitch(name string) error {
	if os.Getenv("TMUX") != "" {
		cmd := exec.Command("tmux", "switch-client", "-t", name)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		return cmd.Run()
	}
	tmuxPath, err := exec.LookPath("tmux")
	if err != nil {
		return err
	}
	return syscall.Exec(tmuxPath, []string{"tmux", "attach-session", "-t", name}, os.Environ())
}

func SwitchToLastOrDetach() error {
	cmd := exec.Command("tmux", "switch-client", "-l")
	if cmd.Run() == nil {
		return nil
	}
	cmd = exec.Command("tmux", "detach-client")
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// WindowConfig describes a tmux window to create.
type WindowConfig struct {
	Name    string
	Command string
}

// SetupSession creates a tmux session with the given windows.
// Idempotent — if the session already exists, does nothing.
func SetupSession(sessionName, workdir string, windows []WindowConfig) error {
	existed := SessionExists(sessionName)
	if err := CreateSession(sessionName, workdir); err != nil {
		return err
	}

	if existed || len(windows) == 0 {
		return nil
	}

	first := windows[0]
	if err := RenameWindow(sessionName, first.Name); err != nil {
		return err
	}
	if first.Command != "" {
		if err := SendCommand(sessionName, first.Name, first.Command); err != nil {
			return err
		}
	}

	for _, w := range windows[1:] {
		if err := CreateWindow(sessionName, w.Name, workdir); err != nil {
			return err
		}
		if w.Command != "" {
			if err := SendCommand(sessionName, w.Name, w.Command); err != nil {
				return err
			}
		}
	}

	SelectWindow(sessionName, 0)
	return nil
}
```

- [ ] **Step 2: Write tests**

```go
// tmux/tmux_test.go
package tmux

import (
	"os"
	"testing"
)

func TestCurrentSessionOutsideTmux(t *testing.T) {
	orig := os.Getenv("TMUX")
	os.Unsetenv("TMUX")
	defer func() {
		if orig != "" {
			os.Setenv("TMUX", orig)
		}
	}()

	got := CurrentSession()
	if got != "" {
		t.Errorf("CurrentSession() = %q, want empty outside tmux", got)
	}
}

func TestSessionExistsNonexistent(t *testing.T) {
	// A random session name should not exist
	if SessionExists("ws-test-nonexistent-session-12345") {
		t.Error("SessionExists() = true for nonexistent session")
	}
}
```

- [ ] **Step 3: Run test**

Run: `go test ./tmux/... -v`
Expected: PASS

- [ ] **Step 4: Commit**

```bash
git add tmux/
git commit -m "feat: add tmux package with SetupSession"
```

---

### Task 7: Hook execution engine

**Files:**
- Create: `hook/hook.go`
- Create: `hook/hook_test.go`

- [ ] **Step 1: Write the failing tests**

```go
// hook/hook_test.go
package hook

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRunNoHooks(t *testing.T) {
	err := Run(nil, nil, "/tmp", Env{})
	if err != nil {
		t.Errorf("Run() with nil hooks: %v", err)
	}
}

func TestRunGlobalOnly(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "ran")

	global := []string{"touch " + marker}

	err := Run(global, nil, dir, Env{Name: "test"})
	if err != nil {
		t.Fatalf("Run() error: %v", err)
	}

	if _, err := os.Stat(marker); err != nil {
		t.Error("global hook did not run")
	}
}

func TestRunGlobalThenRepo(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "order.log")

	global := []string{"echo global >> " + logFile}
	repo := []string{"echo repo >> " + logFile}

	err := Run(global, repo, dir, Env{Name: "test"})
	if err != nil {
		t.Fatalf("Run() error: %v", err)
	}

	data, _ := os.ReadFile(logFile)
	got := string(data)
	if got != "global\nrepo\n" {
		t.Errorf("execution order = %q, want 'global\\nrepo\\n'", got)
	}
}

func TestRunAbortsOnFailure(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "should-not-exist")

	global := []string{
		"exit 1",
		"touch " + marker,
	}

	err := Run(global, nil, dir, Env{Name: "test"})
	if err == nil {
		t.Fatal("Run() expected error on failing hook")
	}

	if _, statErr := os.Stat(marker); statErr == nil {
		t.Error("second hook ran after first failed")
	}
}

func TestRunSetsEnvVars(t *testing.T) {
	dir := t.TempDir()
	outFile := filepath.Join(dir, "env.txt")

	global := []string{
		"echo $WISP_NAME $WISP_REPO > " + outFile,
	}

	env := Env{
		Name:         "my-ws",
		Repo:         "github.com/acme/app",
		WorktreePath: "/tmp/wt",
		SessionName:  "app/my-ws",
	}

	err := Run(global, nil, dir, env)
	if err != nil {
		t.Fatalf("Run() error: %v", err)
	}

	data, _ := os.ReadFile(outFile)
	got := string(data)
	if got != "my-ws github.com/acme/app\n" {
		t.Errorf("env vars = %q", got)
	}
}

func TestResolve(t *testing.T) {
	global := map[string][]string{
		"after-worktree-create": {"echo global"},
	}
	repo := map[string][]string{
		"after-worktree-create": {"npm install"},
	}

	g, r := Resolve("after-worktree-create", global, repo)
	if len(g) != 1 || g[0] != "echo global" {
		t.Errorf("global = %v", g)
	}
	if len(r) != 1 || r[0] != "npm install" {
		t.Errorf("repo = %v", r)
	}

	// Non-existent event returns nil
	g2, r2 := Resolve("nonexistent", global, repo)
	if g2 != nil || r2 != nil {
		t.Errorf("nonexistent event: global=%v, repo=%v", g2, r2)
	}
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./hook/... -v`
Expected: FAIL — package doesn't exist

- [ ] **Step 3: Write implementation**

Note: Iterates over both slices sequentially instead of using `append` to avoid mutating the caller's slice.

```go
// hook/hook.go
package hook

import (
	"fmt"
	"os"
	"os/exec"
)

// Env contains the environment variables passed to hook commands.
type Env struct {
	Name         string
	Repo         string
	WorktreePath string
	SessionName  string
}

// Resolve returns the global and per-repo hook commands for a given event.
func Resolve(event string, global map[string][]string, repoHooks map[string][]string) ([]string, []string) {
	return global[event], repoHooks[event]
}

// Run executes global hooks followed by repo hooks sequentially.
// If any command fails, execution stops and the error is returned.
func Run(globalCmds, repoCmds []string, workdir string, env Env) error {
	for _, cmdStr := range globalCmds {
		if err := runOne(cmdStr, workdir, env); err != nil {
			return err
		}
	}
	for _, cmdStr := range repoCmds {
		if err := runOne(cmdStr, workdir, env); err != nil {
			return err
		}
	}
	return nil
}

func runOne(cmdStr, workdir string, env Env) error {
	cmd := exec.Command("sh", "-c", cmdStr)
	cmd.Dir = workdir
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Env = append(os.Environ(),
		"WISP_NAME="+env.Name,
		"WISP_REPO="+env.Repo,
		"WISP_WORKTREE_PATH="+env.WorktreePath,
		"WISP_SESSION_NAME="+env.SessionName,
	)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("hook command failed (%s): %w", cmdStr, err)
	}
	return nil
}
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test ./hook/... -v`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add hook/
git commit -m "feat: add hook execution engine"
```

---

## Chunk 3: Commands and Entrypoint

### Task 8: Shared command helpers

**Files:**
- Create: `command/helpers.go`

- [ ] **Step 1: Write helpers**

```go
// command/helpers.go
package command

import (
	"fmt"
	"os"

	"ws/config"
	"ws/tmux"
)

func fatal(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "ws: "+format+"\n", args...)
	os.Exit(1)
}

func toTmuxWindows(windows []config.Window) []tmux.WindowConfig {
	result := make([]tmux.WindowConfig, len(windows))
	for i, w := range windows {
		result[i] = tmux.WindowConfig{Name: w.Name, Command: w.Command}
	}
	return result
}
```

- [ ] **Step 2: Verify it compiles**

Run: `go build ./command/...`
Expected: Success

- [ ] **Step 3: Commit**

```bash
git add command/helpers.go
git commit -m "feat: add shared command helpers"
```

---

### Task 9: `ws add` command

**Files:**
- Create: `command/add.go`

- [ ] **Step 1: Write implementation**

```go
// command/add.go
package command

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"ws/config"
	"ws/hook"
	"ws/log"
	"ws/tmux"
	"ws/workspace"
	"ws/worktree"
)

func RunAdd(args []string) {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: ws add <name> [base-ref]")
		os.Exit(1)
	}

	name := args[0]
	baseRef := ""
	if len(args) >= 2 {
		baseRef = args[1]
	}

	// Must be inside a git repo (spec: check this first)
	repoName, err := config.DetectRepoName()
	if err != nil {
		fatal("ws add must be run from within a git repository")
	}

	// Validate workspace name
	if err := workspace.ValidateName(name); err != nil {
		fatal("%v", err)
	}

	// Check if workspace already exists
	if workspace.Exists(name) {
		fatal("workspace '%s' already exists, use 'ws resume %s' to reconnect", name, name)
	}

	// Load config
	cfg, err := config.Load()
	if err != nil {
		fatal("failed to load config: %v", err)
	}

	// Resolve base ref: CLI arg > config default > HEAD
	if baseRef == "" {
		baseRef = cfg.DefaultBaseRef
	}

	// Detect remote URL for per-repo hooks
	remoteURL := config.DetectRemoteURL()
	repo := config.NormalizeRemoteURL(remoteURL)

	// Compute worktree path
	wtPath, err := filepath.Abs(filepath.Join(cfg.WorktreeDir, repoName, name))
	if err != nil {
		fatal("failed to resolve worktree path: %v", err)
	}

	log.Debug("creating workspace", "name", name, "repo", repo, "worktree", wtPath)

	// Resolve per-repo hooks
	var repoHooks map[string][]string
	if repo != "" {
		if rc, ok := cfg.Repos[repo]; ok {
			repoHooks = rc.Hooks
		}
	}

	// Build workspace record early — used for SessionName() and saved early for cleanup on failure
	ws := &workspace.Workspace{
		Name:         name,
		Repo:         repo,
		RepoName:     repoName,
		WorktreePath: wtPath,
		CreatedAt:    time.Now().UTC(),
	}
	sessionName := ws.SessionName()

	// Build hook env
	hookEnv := hook.Env{
		Name:         name,
		Repo:         repo,
		WorktreePath: wtPath,
		SessionName:  sessionName,
	}

	// Fire before-workspace-create
	cwd, _ := os.Getwd()
	globalCmds, repoCmds := hook.Resolve("before-workspace-create", cfg.Hooks, repoHooks)
	if err := hook.Run(globalCmds, repoCmds, cwd, hookEnv); err != nil {
		fatal("%v", err)
	}

	// Create worktree directory parent
	if err := os.MkdirAll(filepath.Dir(wtPath), 0755); err != nil {
		fatal("failed to create worktree parent: %v", err)
	}

	// Create git worktree
	if err := worktree.Create(wtPath, name, baseRef); err != nil {
		fatal("failed to create worktree: %v", err)
	}

	log.Debug("worktree created", "path", wtPath)

	// Save workspace record (early, so ws remove can clean up if a later hook fails)
	if err := workspace.Save(ws); err != nil {
		fatal("failed to save workspace record: %v", err)
	}

	// Fire after-worktree-create
	globalCmds, repoCmds = hook.Resolve("after-worktree-create", cfg.Hooks, repoHooks)
	if err := hook.Run(globalCmds, repoCmds, wtPath, hookEnv); err != nil {
		fatal("%v", err)
	}

	// Fire before-session-create
	globalCmds, repoCmds = hook.Resolve("before-session-create", cfg.Hooks, repoHooks)
	if err := hook.Run(globalCmds, repoCmds, wtPath, hookEnv); err != nil {
		fatal("%v", err)
	}

	// Create tmux session with windows
	windows := toTmuxWindows(cfg.Windows)
	if err := tmux.SetupSession(sessionName, wtPath, windows); err != nil {
		fatal("failed to create tmux session: %v", err)
	}

	// Fire after-session-create
	globalCmds, repoCmds = hook.Resolve("after-session-create", cfg.Hooks, repoHooks)
	if err := hook.Run(globalCmds, repoCmds, wtPath, hookEnv); err != nil {
		fatal("%v", err)
	}

	// Fire after-workspace-create
	globalCmds, repoCmds = hook.Resolve("after-workspace-create", cfg.Hooks, repoHooks)
	if err := hook.Run(globalCmds, repoCmds, wtPath, hookEnv); err != nil {
		fatal("%v", err)
	}

	// Attach/switch to session
	if err := tmux.AttachOrSwitch(sessionName); err != nil {
		fatal("failed to attach to tmux session: %v", err)
	}
}
```

- [ ] **Step 2: Verify it compiles**

Run: `go build ./command/...`
Expected: Success

- [ ] **Step 3: Commit**

```bash
git add command/add.go
git commit -m "feat: implement ws add command"
```

---

### Task 10: `ws remove` command

**Files:**
- Create: `command/remove.go`

- [ ] **Step 1: Write implementation**

```go
// command/remove.go
package command

import (
	"fmt"
	"os"

	"ws/config"
	"ws/hook"
	"ws/log"
	"ws/tmux"
	"ws/workspace"
	"ws/worktree"
)

func RunRemove(args []string) {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: ws remove <name>")
		os.Exit(1)
	}

	name := args[0]

	// Load workspace record
	ws, err := workspace.Load(name)
	if err != nil {
		fatal("%v", err)
	}

	// Load config for hooks
	cfg, err := config.Load()
	if err != nil {
		fatal("failed to load config: %v", err)
	}

	sessionName := ws.SessionName()

	log.Debug("removing workspace", "name", name, "session", sessionName, "worktree", ws.WorktreePath)

	// Build hook env
	hookEnv := hook.Env{
		Name:         ws.Name,
		Repo:         ws.Repo,
		WorktreePath: ws.WorktreePath,
		SessionName:  sessionName,
	}

	// Resolve per-repo hooks
	var repoHooks map[string][]string
	if ws.Repo != "" {
		if rc, ok := cfg.Repos[ws.Repo]; ok {
			repoHooks = rc.Hooks
		}
	}

	// Determine hook working directory (worktree if exists, else cwd)
	hookDir := ws.WorktreePath
	if !worktree.Exists(ws.WorktreePath) {
		hookDir, _ = os.Getwd()
	}

	// Fire before-workspace-remove
	globalCmds, repoCmds := hook.Resolve("before-workspace-remove", cfg.Hooks, repoHooks)
	if err := hook.Run(globalCmds, repoCmds, hookDir, hookEnv); err != nil {
		fatal("%v", err)
	}

	// Tmux session teardown
	if tmux.SessionExists(sessionName) {
		// Fire before-session-remove
		globalCmds, repoCmds = hook.Resolve("before-session-remove", cfg.Hooks, repoHooks)
		if err := hook.Run(globalCmds, repoCmds, hookDir, hookEnv); err != nil {
			fatal("%v", err)
		}

		// Handle session switching
		if tmux.CurrentSession() == sessionName {
			if err := tmux.SwitchToLastOrDetach(); err != nil {
				fatal("failed to switch away from session: %v", err)
			}
		}

		if err := tmux.KillSession(sessionName); err != nil {
			fatal("failed to kill tmux session: %v", err)
		}
		log.Debug("killed tmux session", "name", sessionName)

		// Fire after-session-remove
		globalCmds, repoCmds = hook.Resolve("after-session-remove", cfg.Hooks, repoHooks)
		if err := hook.Run(globalCmds, repoCmds, hookDir, hookEnv); err != nil {
			fatal("%v", err)
		}
	} else {
		log.Debug("tmux session not found, skipping", "name", sessionName)
	}

	// Remove worktree
	if worktree.Exists(ws.WorktreePath) {
		if err := worktree.Remove(ws.WorktreePath); err != nil {
			fatal("failed to remove worktree: %v", err)
		}
		log.Debug("removed worktree", "path", ws.WorktreePath)
	} else {
		log.Debug("worktree not found, skipping", "path", ws.WorktreePath)
	}

	// Delete workspace record
	if err := workspace.Delete(name); err != nil {
		fatal("failed to delete workspace record: %v", err)
	}

	// Fire after-workspace-remove
	cwd, _ := os.Getwd()
	globalCmds, repoCmds = hook.Resolve("after-workspace-remove", cfg.Hooks, repoHooks)
	if err := hook.Run(globalCmds, repoCmds, cwd, hookEnv); err != nil {
		fatal("%v", err)
	}

	fmt.Printf("ws: removed workspace '%s'\n", name)
}
```

- [ ] **Step 2: Verify it compiles**

Run: `go build ./command/...`
Expected: Success

- [ ] **Step 3: Commit**

```bash
git add command/remove.go
git commit -m "feat: implement ws remove command"
```

---

### Task 11: `ws resume` command

**Files:**
- Create: `command/resume.go`

- [ ] **Step 1: Write implementation**

```go
// command/resume.go
package command

import (
	"fmt"
	"os"

	"ws/config"
	"ws/hook"
	"ws/log"
	"ws/tmux"
	"ws/workspace"
	"ws/worktree"
)

func RunResume(args []string) {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: ws resume <name>")
		os.Exit(1)
	}

	name := args[0]

	// Load workspace record
	ws, err := workspace.Load(name)
	if err != nil {
		fatal("%v", err)
	}

	// Verify worktree exists
	if !worktree.Exists(ws.WorktreePath) {
		fatal("worktree path for workspace '%s' no longer exists at %s", name, ws.WorktreePath)
	}

	// Load config
	cfg, err := config.Load()
	if err != nil {
		fatal("failed to load config: %v", err)
	}

	sessionName := ws.SessionName()

	log.Debug("resuming workspace", "name", name, "session", sessionName, "worktree", ws.WorktreePath)

	// Create tmux session if it doesn't exist
	if !tmux.SessionExists(sessionName) {
		hookEnv := hook.Env{
			Name:         ws.Name,
			Repo:         ws.Repo,
			WorktreePath: ws.WorktreePath,
			SessionName:  sessionName,
		}

		var repoHooks map[string][]string
		if ws.Repo != "" {
			if rc, ok := cfg.Repos[ws.Repo]; ok {
				repoHooks = rc.Hooks
			}
		}

		// Fire before-session-create
		globalCmds, repoCmds := hook.Resolve("before-session-create", cfg.Hooks, repoHooks)
		if err := hook.Run(globalCmds, repoCmds, ws.WorktreePath, hookEnv); err != nil {
			fatal("%v", err)
		}

		// Create session with full window layout
		windows := toTmuxWindows(cfg.Windows)
		if err := tmux.SetupSession(sessionName, ws.WorktreePath, windows); err != nil {
			fatal("failed to create tmux session: %v", err)
		}

		// Fire after-session-create
		globalCmds, repoCmds = hook.Resolve("after-session-create", cfg.Hooks, repoHooks)
		if err := hook.Run(globalCmds, repoCmds, ws.WorktreePath, hookEnv); err != nil {
			fatal("%v", err)
		}
	}

	// Attach/switch
	if err := tmux.AttachOrSwitch(sessionName); err != nil {
		fatal("failed to attach to tmux session: %v", err)
	}
}
```

- [ ] **Step 2: Verify it compiles**

Run: `go build ./command/...`
Expected: Success

- [ ] **Step 3: Commit**

```bash
git add command/resume.go
git commit -m "feat: implement ws resume command"
```

---

### Task 12: `ws list` command

**Files:**
- Create: `command/list.go`

- [ ] **Step 1: Write implementation**

```go
// command/list.go
package command

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"text/tabwriter"

	"ws/tmux"
	"ws/workspace"
)

type listEntry struct {
	Name       string `json:"name"`
	Repo       string `json:"repo"`
	Branch     string `json:"branch"`
	Path       string `json:"path"`
	TmuxActive bool   `json:"tmux_active"`
}

func RunList(args []string) {
	jsonOutput := false
	for _, arg := range args {
		if arg == "--json" {
			jsonOutput = true
		}
	}

	workspaces, err := workspace.List()
	if err != nil {
		fatal("failed to list workspaces: %v", err)
	}

	entries := make([]listEntry, 0, len(workspaces))
	for _, ws := range workspaces {
		sessionName := ws.SessionName()
		entry := listEntry{
			Name:       ws.Name,
			Repo:       ws.Repo,
			Branch:     detectBranch(ws.WorktreePath),
			Path:       ws.WorktreePath,
			TmuxActive: tmux.SessionExists(sessionName),
		}
		entries = append(entries, entry)
	}

	if jsonOutput {
		printJSON(entries)
	} else {
		printTable(entries)
	}
}

func detectBranch(wtPath string) string {
	out, err := exec.Command("git", "-C", wtPath, "branch", "--show-current").Output()
	if err != nil {
		return "(unknown)"
	}
	return strings.TrimSpace(string(out))
}

func printTable(entries []listEntry) {
	if len(entries) == 0 {
		fmt.Println("No workspaces found.")
		return
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tREPO\tBRANCH\tPATH\tTMUX")
	for _, e := range entries {
		status := "inactive"
		if e.TmuxActive {
			status = "active"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", e.Name, e.Repo, e.Branch, e.Path, status)
	}
	w.Flush()
}

func printJSON(entries []listEntry) {
	if entries == nil {
		entries = []listEntry{}
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	enc.Encode(entries)
}
```

- [ ] **Step 2: Verify it compiles**

Run: `go build ./command/...`
Expected: Success

- [ ] **Step 3: Commit**

```bash
git add command/list.go
git commit -m "feat: implement ws list command"
```

---

### Task 13: Main entrypoint

**Files:**
- Create: `main.go` (overwrite existing)

- [ ] **Step 1: Write main.go**

```go
// main.go
package main

import (
	"fmt"
	"os"

	"ws/command"
	"ws/log"
)

func main() {
	verbose := false
	args := os.Args[1:]

	var filtered []string
	for _, a := range args {
		if a == "-v" {
			verbose = true
		} else {
			filtered = append(filtered, a)
		}
	}

	log.Init(verbose)

	if len(filtered) < 1 {
		printUsage()
		os.Exit(0)
	}

	switch filtered[0] {
	case "add":
		command.RunAdd(filtered[1:])
	case "remove":
		command.RunRemove(filtered[1:])
	case "resume":
		command.RunResume(filtered[1:])
	case "list":
		command.RunList(filtered[1:])
	case "help", "--help", "-h":
		printUsage()
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n\n", filtered[0])
		printUsage()
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Print(`ws — Workspace Orchestrator

Usage:
  ws add <name> [base-ref]
  ws remove <name>
  ws resume <name>
  ws list [--json]

Flags:
  -v         Verbose output (debug logging)

Commands:
  add        Create a workspace (worktree + tmux session)
  remove     Remove a workspace and its resources
  resume     Resume a workspace's tmux session
  list       List all workspaces

Workspaces are organized by repository:
  ~/worktrees/<repo-name>/<workspace-name>/

Sessions are named <repo>/<workspace> for cross-repo isolation.

Examples:
  ws add my-feature              # branch off HEAD (or config default)
  ws add my-feature main         # branch off main
  ws remove my-feature           # tear down workspace
  ws resume my-feature           # resume after reboot
  ws list                        # show all workspaces
  ws list --json                 # JSON output
`)
}
```

- [ ] **Step 2: Verify it compiles and builds**

Run: `go build -o /dev/null .`
Expected: Success

- [ ] **Step 3: Commit**

```bash
git add main.go
git commit -m "feat: add ws entrypoint and command routing"
```

---

### Task 14: Remove old code and clean up dependencies

**Files:**
- Delete: `internal/` (entire directory)
- Delete: `plugin/` (entire directory)
- Modify: `go.mod` (via go mod tidy)
- Modify: `go.sum` (via go mod tidy)

- [ ] **Step 1: Remove old directories**

```bash
rm -rf internal/ plugin/
```

- [ ] **Step 2: Run go mod tidy to remove unused dependencies**

Run: `go mod tidy`
Expected: Removes hashicorp/go-plugin, gRPC, protobuf, and other unused dependencies. Only `github.com/BurntSushi/toml` should remain.

- [ ] **Step 3: Verify everything compiles and tests pass**

Run: `go build ./... && go test ./... -v`
Expected: All packages compile. All tests pass. Only `BurntSushi/toml` in go.mod.

- [ ] **Step 4: Commit**

```bash
git add -A
git commit -m "chore: remove old wt code and unused dependencies"
```

---

### Task 15: Final verification

- [ ] **Step 1: Run full test suite**

Run: `go test ./... -v`
Expected: All tests pass across all packages.

- [ ] **Step 2: Build the binary**

Run: `go build -o ws .`
Expected: Produces `ws` binary.

- [ ] **Step 3: Verify help output**

Run: `./ws help`
Expected: Prints usage text with ws commands.

- [ ] **Step 4: Verify list works outside git repo**

Run: `cd /tmp && ~/worktrees/wt/restructure-wt/ws list`
Expected: Prints "No workspaces found." (validates no-git-repo-required behavior)

- [ ] **Step 5: Verify add without args**

Run: `./ws add`
Expected: Prints usage and exits with code 1.

- [ ] **Step 6: Verify remove works outside a git repo**

This validates the spec requirement that `ws remove` does not require being in a git repo.
Run a manual integration test:
1. Run `ws add` from the repo to create a test workspace
2. `cd /tmp` (outside any git repo)
3. Run `ws remove <test-workspace-name>`
4. Verify it completes without errors

- [ ] **Step 7: Clean up binary and commit**

```bash
rm ws
git add -A
git commit -m "chore: final cleanup after ws rewrite"
```
