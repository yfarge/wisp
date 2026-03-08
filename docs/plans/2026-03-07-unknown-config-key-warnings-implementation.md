# Unknown Config Key Warnings Implementation Plan

> **For Claude:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task.

**Goal:** Warn users when their `config.toml` contains unknown keys (e.g., a top-level `setup_commands` that is silently ignored).

**Architecture:** Capture the `toml.MetaData` return value from `toml.DecodeFile` (currently discarded as `_`), iterate `meta.Undecoded()` to find keys that don't map to any `Config` struct field, and print a warning to stderr for each.

**Tech Stack:** Go, `github.com/BurntSushi/toml` (already a dependency)

---

### Task 1: Add test for unknown key warnings

**Files:**
- Modify: `internal/config/config_test.go`

**Step 1: Write the failing test**

Add this test to `internal/config/config_test.go`:

```go
func TestLoadWarnsOnUnknownKeys(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.toml")

	content := `
worktree_dir = "~/worktrees"
setup_commands = ["npm install"]
some_other_key = true
`
	if err := os.WriteFile(configPath, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	// Capture stderr
	oldStderr := os.Stderr
	r, w, _ := os.Pipe()
	os.Stderr = w

	cfg, err := LoadFromPath(configPath)

	w.Close()
	var buf bytes.Buffer
	io.Copy(&buf, r)
	os.Stderr = oldStderr

	if err != nil {
		t.Fatalf("LoadFromPath() error: %v", err)
	}

	// Config should still load successfully
	if cfg.WorktreeDir != filepath.Join(os.Getenv("HOME"), "worktrees") {
		t.Errorf("worktree_dir not loaded correctly")
	}

	// Should warn about unknown keys
	output := buf.String()
	if !strings.Contains(output, "setup_commands") {
		t.Errorf("expected warning about 'setup_commands', got: %q", output)
	}
	if !strings.Contains(output, "some_other_key") {
		t.Errorf("expected warning about 'some_other_key', got: %q", output)
	}
}
```

Also add `"bytes"`, `"io"`, and `"strings"` to the imports.

**Step 2: Run test to verify it fails**

Run: `go test ./internal/config/ -run TestLoadWarnsOnUnknownKeys -v`
Expected: FAIL — no warnings printed to stderr yet.

**Step 3: Commit**

```bash
git add internal/config/config_test.go
git commit -m "test: add failing test for unknown config key warnings"
```

---

### Task 2: Implement unknown key warnings

**Files:**
- Modify: `internal/config/config.go:27-39` (the `LoadFromPath` function)

**Step 1: Implement the change**

In `config.go`, add `"fmt"` to the imports. Then modify `LoadFromPath` to capture the `toml.MetaData` and warn on undecoded keys:

```go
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
```

The only changes: `_` becomes `meta`, add the `for` loop, add `"fmt"` to imports.

**Step 2: Run test to verify it passes**

Run: `go test ./internal/config/ -run TestLoadWarnsOnUnknownKeys -v`
Expected: PASS

**Step 3: Run all config tests to check for regressions**

Run: `go test ./internal/config/ -v`
Expected: All tests pass.

**Step 4: Commit**

```bash
git add internal/config/config.go
git commit -m "feat: warn on unknown config keys in config.toml"
```

---

### Task 3: Add test for valid config (no false warnings)

**Files:**
- Modify: `internal/config/config_test.go`

**Step 1: Write the test**

Add this test to verify that a fully valid config produces no warnings:

```go
func TestLoadNoWarningsOnValidConfig(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.toml")

	content := `
worktree_dir = "~/worktrees"
default_base_ref = "main"

[[windows]]
name = "editor"
command = "nvim"

[repos."github.com/acme/app"]
setup_commands = ["npm install"]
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

**Step 2: Run test to verify it passes**

Run: `go test ./internal/config/ -run TestLoadNoWarningsOnValidConfig -v`
Expected: PASS (implementation from Task 2 should handle this correctly).

**Step 3: Run full test suite**

Run: `go test ./... -v`
Expected: All tests pass.

**Step 4: Commit**

```bash
git add internal/config/config_test.go
git commit -m "test: verify no false warnings on valid config"
```

---

### Task 4: Update user's config file

**Files:**
- Modify: `~/.config/wt/config.toml`

**Step 1: Update the config**

Replace the contents of `~/.config/wt/config.toml` with:

```toml
worktree_dir = "~/worktrees"
default_base_ref = "main"

[[windows]]
name = "editor"
command = "nvim"

[[windows]]
name = "claude"
command = "claude"

[[windows]]
name = "terminal"

[repos."github.com/acme/backend"]
setup_commands = ["mise trust", "yarn install"]
```

**Step 2: Verify**

Run: `go run . create --help` or similar to confirm no warnings are printed with the updated config.

This file is outside the repo, so no git commit needed.
