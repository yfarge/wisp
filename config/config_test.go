package config

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// forgetWarnings makes the process print every warning again, for a test
// that checks what a load prints.
func forgetWarnings(t *testing.T) {
	t.Helper()
	warnedMu.Lock()
	defer warnedMu.Unlock()
	clear(warned)
}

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
after-worktree-rename = ["./global-rename.sh"]

[repos."github.com/acme/app".hooks]
after-worktree-rename = ["./rename-db.sh", "./rename-cache.sh"]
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
	cmds := cfg.Hooks["after-worktree-rename"]
	if len(cmds) != 1 || cmds[0] != "./global-rename.sh" {
		t.Errorf("global hooks = %v", cmds)
	}

	repo, ok := cfg.Repos["github.com/acme/app"]
	if !ok {
		t.Fatal("missing repo config")
	}
	repoCmds := repo.Hooks["after-worktree-rename"]
	if len(repoCmds) != 2 || repoCmds[0] != "./rename-db.sh" {
		t.Errorf("repo hooks = %v", repoCmds)
	}
}

func TestLoadWarnsOnUnknownKeys(t *testing.T) {
	forgetWarnings(t)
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

teardown = ["echo bye"]

[[windows]]
name = "editor"
command = "nvim"

[hooks]
after-worktree-rename = ["echo hello"]

[repos."github.com/acme/app"]
teardown = ["./drop-db.sh"]

[repos."github.com/acme/app".hooks]
after-worktree-rename = ["./rename-db.sh"]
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

// Teardown comes through Config as setup does, with the old remove hooks
// after it.
func TestLoadTeardown(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	content := `
teardown = ["echo global"]

[hooks]
before-worktree-remove = ["global-old"]

[repos."github.com/acme/app"]
teardown = ["./drop-db.sh"]

[repos."github.com/acme/app".hooks]
before-worktree-remove = ["repo-old"]
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(cfg.TeardownFor("github.com/acme/app"), "|"); got != "echo global|./drop-db.sh|global-old|repo-old" {
		t.Errorf("TeardownFor(app) = %q, want teardown, then the old hooks, each global then repo", got)
	}
	if got := strings.Join(cfg.TeardownFor("github.com/acme/other"), "|"); got != "echo global|global-old" {
		t.Errorf("TeardownFor(other) = %q, want only the global commands", got)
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
	forgetWarnings(t)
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

func TestWarningsOrderUnchanged(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	_, out := loadWarning(t, `
bogus = 1
[task]
claude_settings = "~/s.json"
[hooks]
before-workspace-remove = ["x"]
nonsense = ["y"]
[repos."github.com/acme/app"]
stup = []
[repos."github.com/acme/app".hooks]
after-workspace-create = ["z"]
`)
	i := strings.LastIndex(out, "|")
	path := out[i+1:]
	got := strings.ReplaceAll(out[:i], path, "<path>")
	want := `wisp: warning: unknown config key "bogus"
wisp: warning: unknown config key "repos.\"github.com/acme/app\".stup"
wisp: config: before-workspace-remove is now teardown; move it to teardown = [...] at the top level, beside setup, in <path>
wisp: config: hook nonsense in [hooks] of <path> no longer runs; wisp runs only setup, teardown and after-worktree-rename
wisp: config: hook after-workspace-create in [repos.github.com/acme/app.hooks] of <path> no longer runs; wisp runs only setup, teardown and after-worktree-rename
wisp: warning: [task] claude_settings is ignored; use [task] settings
`
	if got != want {
		t.Errorf("stderr =\n%s\nwant\n%s", got, want)
	}
}

// Loading the same config twice in one run prints each warning once.
func TestLoadingTwiceWarnsOnce(t *testing.T) {
	forgetWarnings(t)
	t.Setenv("HOME", t.TempDir())
	configPath := filepath.Join(t.TempDir(), "config.toml")
	content := "twice_only_key = true\n[repos.\"github.com/acme/app\".hooks]\nbefore-worktree-remove = [\"true\"]\n"
	if err := os.WriteFile(configPath, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	oldStderr := os.Stderr
	r, w, _ := os.Pipe()
	os.Stderr = w
	_, err1 := LoadFromPath(configPath)
	_, err2 := LoadFromPath(configPath)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if _, err := io.Copy(&buf, r); err != nil {
		t.Fatal(err)
	}
	os.Stderr = oldStderr
	if err1 != nil || err2 != nil {
		t.Fatalf("LoadFromPath: %v, %v", err1, err2)
	}
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if n := strings.Count(buf.String(), line+"\n"); n != 1 {
			t.Errorf("%q printed %d times, want once:\n%s", line, n, buf.String())
		}
	}
	if !strings.Contains(buf.String(), "twice_only_key") || !strings.Contains(buf.String(), "before-worktree-remove is now teardown") {
		t.Errorf("expected both warnings once, got:\n%s", buf.String())
	}
}
