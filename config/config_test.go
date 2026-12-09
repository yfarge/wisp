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
	wantDir := filepath.Join(home, ".wisp", "tasks")
	if cfg.TasksDir != wantDir {
		t.Errorf("TasksDir = %q, want %q", cfg.TasksDir, wantDir)
	}
	if cfg.OldRoot != "" {
		t.Errorf("OldRoot = %q, want empty", cfg.OldRoot)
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

	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if _, err := io.Copy(&buf, r); err != nil {
		t.Fatal(err)
	}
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

	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if _, err := io.Copy(&buf, r); err != nil {
		t.Fatal(err)
	}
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
	if err := os.WriteFile(path, []byte("[[windows]]\nname = \"claude\"\n\n[[windows]]\nname = \"shell\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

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
	if err := os.WriteFile(path, []byte("[restore]\nallow = [\"claude\", \"aider\"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, _ = LoadFromPath(path)
	if strings.Join(cfg.Restore.Allow, ",") != "claude,aider" {
		t.Errorf("configured allow = %q", cfg.Restore.Allow)
	}
	if err := os.WriteFile(path, []byte("[restore]\nallow = [\"aider\"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, _ = LoadFromPath(path)
	if strings.Join(cfg.Restore.Allow, ",") != "aider" {
		t.Errorf("a shorter allow list = %q, want just aider", cfg.Restore.Allow)
	}
}

func TestRepoHooksAreARepoOwnHooksOrNone(t *testing.T) {
	cfg := &Config{Repos: map[string]RepoConfig{"github.com/acme/app": {Hooks: map[string][]string{"before-worktree-remove": {"./drop.sh"}}}}}
	if got := cfg.RepoHooks("github.com/acme/app"); len(got["before-worktree-remove"]) != 1 {
		t.Errorf("RepoHooks(app) = %v", got)
	}
	if got := cfg.RepoHooks("github.com/acme/other"); got != nil {
		t.Errorf("RepoHooks(other) = %v, want none", got)
	}
}

func TestTasksDirDefaultsUnderDotWisp(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cfg, err := LoadFromPath(filepath.Join(home, "none.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.TasksDir != filepath.Join(home, ".wisp", "tasks") {
		t.Errorf("TasksDir = %q", cfg.TasksDir)
	}
}

func TestTasksDirIsRead(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(home, "config.toml")
	if err := os.WriteFile(path, []byte("tasks_dir = \"~/work\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.TasksDir != filepath.Join(home, "work") {
		t.Errorf("TasksDir = %q", cfg.TasksDir)
	}
}

func TestWorktreeDirIsOnlyTheOldRoot(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(home, "config.toml")
	if err := os.WriteFile(path, []byte("worktree_dir = \"~/worktrees\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.OldRoot != filepath.Join(home, "worktrees") {
		t.Errorf("OldRoot = %q", cfg.OldRoot)
	}
	if cfg.TasksDir != filepath.Join(home, ".wisp", "tasks") {
		t.Errorf("TasksDir = %q, want the default", cfg.TasksDir)
	}
}

func TestTaskSettingsIsReadWithTheHomeExpanded(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(home, "config.toml")
	if err := os.WriteFile(path, []byte("[task]\nsettings = \"~/work/.claude/settings.json\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Task.Settings != filepath.Join(home, "work/.claude/settings.json") {
		t.Errorf("Settings = %q", cfg.Task.Settings)
	}
}

func TestClaudeSettingsIsIgnoredWithAWarning(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(home, "config.toml")
	if err := os.WriteFile(path, []byte("[task]\nclaude_settings = \"~/work/.claude/settings.json\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	old := os.Stderr
	r, w, _ := os.Pipe()
	os.Stderr = w
	cfg, err := LoadFromPath(path)
	w.Close()
	os.Stderr = old
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if _, err := io.Copy(&buf, r); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if !strings.Contains(out, "claude_settings") || !strings.Contains(out, "[task] settings") {
		t.Errorf("stderr = %q, want a warning naming claude_settings and [task] settings", out)
	}
	if strings.Contains(out, "unknown config key") {
		t.Errorf("claude_settings still decodes, so it isn't unknown: %q", out)
	}
	if cfg.Task.Settings != "" {
		t.Errorf("Settings = %q, want empty", cfg.Task.Settings)
	}
}

func TestMoveDirMovesTheConfigAndItsOwnPaths(t *testing.T) {
	base := t.TempDir()
	old, nw := filepath.Join(base, "ws"), filepath.Join(base, "wisp")
	if err := os.MkdirAll(filepath.Join(old, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, "scripts", "backend.sh"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, "config.toml"), []byte(
		"setup = [\"~/.config/ws/scripts/backend.sh\", \""+old+"/scripts/x.sh\", \"~/.config/wsx/y\"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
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

func loadWarning(t *testing.T, content string) (*Config, string) {
	t.Helper()
	configPath := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(configPath, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	oldStderr := os.Stderr
	r, w, _ := os.Pipe()
	os.Stderr = w
	cfg, err := LoadFromPath(configPath)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if _, err := io.Copy(&buf, r); err != nil {
		t.Fatal(err)
	}
	os.Stderr = oldStderr
	if err != nil {
		t.Fatal(err)
	}
	return cfg, buf.String() + "|" + configPath
}

func TestAnOldHookNameStillRunsItsHookAndWarnsOnce(t *testing.T) {
	cfg, out := loadWarning(t, `
[hooks]
before-workspace-remove = ["echo global"]
[repos."github.com/acme/app".hooks]
before-workspace-remove = ["./drop.sh"]
after-workspace-create = ["./up.sh"]
after-workspace-remove = ["a"]
before-workspace-create = ["b"]
after-workspace-rename = ["c"]
`)
	h := cfg.RepoHooks("github.com/acme/app")
	if len(h["before-worktree-remove"]) != 1 || h["before-worktree-remove"][0] != "./drop.sh" ||
		h["after-worktree-ready"][0] != "./up.sh" || h["after-worktree-remove"][0] != "a" ||
		h["before-worktree-create"][0] != "b" || h["after-worktree-rename"][0] != "c" {
		t.Errorf("repo hooks = %v", h)
	}
	if len(cfg.Hooks["before-worktree-remove"]) != 1 {
		t.Errorf("global hooks = %v", cfg.Hooks)
	}
	path := out[strings.LastIndex(out, "|")+1:]
	want := "wisp: config: before-workspace-remove is now before-worktree-remove; rename it in " + path
	if strings.Count(out, want) != 1 {
		t.Errorf("want one %q in:\n%s", want, out)
	}
	if !strings.Contains(out, "after-workspace-create is now after-worktree-ready") {
		t.Errorf("no warning for after-workspace-create:\n%s", out)
	}
}

func TestANewHookNameWinsOverTheOldOne(t *testing.T) {
	cfg, out := loadWarning(t, `
[repos."github.com/acme/app".hooks]
before-workspace-remove = ["old"]
before-worktree-remove = ["new"]
`)
	h := cfg.RepoHooks("github.com/acme/app")["before-worktree-remove"]
	if len(h) != 1 || h[0] != "new" {
		t.Errorf("hooks = %v, want the new one only", h)
	}
	if !strings.Contains(out, "before-workspace-remove is ignored") {
		t.Errorf("want a warning that the old one is ignored:\n%s", out)
	}
}

func TestAnUnknownHookKeyWarns(t *testing.T) {
	_, out := loadWarning(t, `
[repos."github.com/acme/app".hooks]
before-worktree-remvoe = ["x"]
`)
	if !strings.Contains(out, "unknown hook before-worktree-remvoe") {
		t.Errorf("want a warning about the typo:\n%s", out)
	}
}
