# Project Restructure + Plugin Management Implementation Plan

> **For Claude:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task.

**Goal:** Restructure the project to use `internal/` for private packages, drop the `wt-plugin-` prefix convention, extract the gitspice plugin, and add `wt plugin install/remove/list` commands with manifest support.

**Architecture:** Move `branch/`, `config/`, `worktree/`, `tmux/` under `internal/`. Rename `cmd/` to `internal/command/`. Keep `plugin/` at root (public API). Add plugin management commands in `internal/command/plugin.go` with manifest tracking in `~/.config/wt/plugins/.manifest.json`.

**Tech Stack:** Go 1.25, BurntSushi/toml, hashicorp/go-plugin, encoding/json for manifest.

**Note:** This project has no git repo. Skip all git commit steps.

---

### Task 1: Move domain packages under `internal/`

**Files:**
- Move: `branch/branch.go` → `internal/branch/branch.go`
- Move: `config/config.go` → `internal/config/config.go`
- Move: `worktree/worktree.go` → `internal/worktree/worktree.go`
- Move: `tmux/tmux.go` → `internal/tmux/tmux.go`

**Step 1: Create directory structure**

Run:
```bash
cd ~/projects/wt && mkdir -p internal/branch internal/config internal/worktree internal/tmux
```

**Step 2: Move files**

Run:
```bash
cd ~/projects/wt && mv branch/branch.go internal/branch/branch.go && mv config/config.go internal/config/config.go && mv worktree/worktree.go internal/worktree/worktree.go && mv tmux/tmux.go internal/tmux/tmux.go
```

**Step 3: Remove empty old directories**

Run:
```bash
cd ~/projects/wt && rmdir branch config worktree tmux
```

**Step 4: Update package declarations**

No changes needed — each file's `package` statement already matches its directory name (e.g., `package branch` in `internal/branch/branch.go`).

**Step 5: Verify**

Run: `ls internal/`
Expected: `branch  config  tmux  worktree`

---

### Task 2: Move `cmd/` to `internal/command/`

**Files:**
- Move: `cmd/create.go` → `internal/command/create.go`
- Move: `cmd/delete.go` → `internal/command/delete.go`
- Move: `cmd/list.go` → `internal/command/list.go`

**Step 1: Create directory and move files**

Run:
```bash
cd ~/projects/wt && mkdir -p internal/command && mv cmd/create.go cmd/delete.go cmd/list.go internal/command/
```

**Step 2: Update package declarations in all three files**

In `internal/command/create.go`, `internal/command/delete.go`, and `internal/command/list.go`, change:
```go
package cmd
```
To:
```go
package command
```

**Step 3: Update imports in all three files**

In each file, update these import paths:
- `"wt/branch"` → `"wt/internal/branch"`
- `"wt/config"` → `"wt/internal/config"`
- `"wt/tmux"` → `"wt/internal/tmux"`
- `"wt/worktree"` → `"wt/internal/worktree"`
- `"wt/plugin"` stays as `"wt/plugin"` (it's public, not moved)

The specific imports per file:

**`internal/command/create.go`** — change:
```go
import (
	"wt/branch"
	"wt/config"
	"wt/plugin"
	"wt/tmux"
	"wt/worktree"
)
```
To:
```go
import (
	"wt/internal/branch"
	"wt/internal/config"
	"wt/plugin"
	"wt/internal/tmux"
	"wt/internal/worktree"
)
```

**`internal/command/delete.go`** — change:
```go
import (
	"wt/config"
	"wt/plugin"
	"wt/tmux"
	"wt/worktree"
)
```
To:
```go
import (
	"wt/internal/config"
	"wt/plugin"
	"wt/internal/tmux"
	"wt/internal/worktree"
)
```

**`internal/command/list.go`** — change:
```go
import (
	"wt/config"
	"wt/tmux"
)
```
To:
```go
import (
	"wt/internal/config"
	"wt/internal/tmux"
)
```

**Step 4: Update `main.go`**

Change the import:
```go
"wt/cmd"
```
To:
```go
"wt/internal/command"
```

Change all call sites:
- `cmd.RunCreate(` → `command.RunCreate(`
- `cmd.RunDelete(` → `command.RunDelete(`
- `cmd.RunList(` → `command.RunList(`

**Step 5: Delete old `cmd/wt-plugin-gitspice/` and empty `cmd/` directory**

Run:
```bash
cd ~/projects/wt && rm -rf cmd/
```

**Step 6: Verify it compiles**

Run: `cd ~/projects/wt && go build -o wt .`
Expected: No errors.

**Step 7: Test**

Run: `./wt help`
Expected: Usage text prints correctly.

---

### Task 3: Update plugin manager to drop `wt-plugin-` prefix requirement

**Files:**
- Modify: `plugin/manager.go:43`

**Step 1: Remove the prefix check**

In `plugin/manager.go`, remove these lines (42-45):
```go
		if !strings.HasPrefix(name, "wt-plugin-") {
			continue
		}
```

Also remove the `"strings"` import since it's no longer used.

And update the comment on `NewManager` (line 21) from:
```go
// NewManager scans ~/.config/wt/plugins/ for executables matching wt-plugin-*.
```
To:
```go
// NewManager scans ~/.config/wt/plugins/ for executables.
```

**Step 2: Also skip the manifest file during scanning**

Add this check after the `entry.IsDir()` check:
```go
		if name == ".manifest.json" {
			continue
		}
```

**Step 3: Verify it compiles**

Run: `cd ~/projects/wt && go build -o wt .`
Expected: No errors.

---

### Task 4: Add manifest support

**Files:**
- Create: `plugin/manifest.go`

**Step 1: Write `plugin/manifest.go`**

```go
package plugin

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

type ManifestEntry struct {
	Name        string    `json:"name"`
	Source      string    `json:"source"`
	Version     string    `json:"version"`
	InstalledAt time.Time `json:"installed_at"`
}

type Manifest struct {
	Plugins []ManifestEntry `json:"plugins"`
}

func manifestPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "wt", "plugins", ".manifest.json"), nil
}

func LoadManifest() (*Manifest, error) {
	path, err := manifestPath()
	if err != nil {
		return nil, err
	}

	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return &Manifest{}, nil
		}
		return nil, err
	}

	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

func SaveManifest(m *Manifest) error {
	path, err := manifestPath()
	if err != nil {
		return err
	}

	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}

	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0644)
}

func (m *Manifest) Add(entry ManifestEntry) {
	for i, e := range m.Plugins {
		if e.Name == entry.Name {
			m.Plugins[i] = entry
			return
		}
	}
	m.Plugins = append(m.Plugins, entry)
}

func (m *Manifest) Remove(name string) bool {
	for i, e := range m.Plugins {
		if e.Name == name {
			m.Plugins = append(m.Plugins[:i], m.Plugins[i+1:]...)
			return true
		}
	}
	return false
}
```

**Step 2: Verify it compiles**

Run: `cd ~/projects/wt && go build -o wt .`
Expected: No errors.

---

### Task 5: Add plugin management commands

**Files:**
- Create: `internal/command/plugin.go`

**Step 1: Write `internal/command/plugin.go`**

```go
package command

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"text/tabwriter"
	"time"

	"wt/plugin"
)

func RunPlugin(args []string) {
	if len(args) < 1 {
		printPluginUsage()
		os.Exit(1)
	}

	switch args[0] {
	case "install":
		runPluginInstall(args[1:])
	case "remove":
		runPluginRemove(args[1:])
	case "list":
		runPluginList(args[1:])
	default:
		fmt.Fprintf(os.Stderr, "unknown plugin command: %s\n\n", args[0])
		printPluginUsage()
		os.Exit(1)
	}
}

func printPluginUsage() {
	fmt.Print(`Usage:
  wt plugin install <go-import-path>
  wt plugin remove <name>
  wt plugin list [--json]
`)
}

func pluginsDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		fatal("failed to get home directory: %v", err)
	}
	return filepath.Join(home, ".config", "wt", "plugins")
}

func runPluginInstall(args []string) {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: wt plugin install <go-import-path>")
		os.Exit(1)
	}

	source := args[0]
	target := source + "@latest"

	// Derive binary name from last segment of import path
	binaryName := filepath.Base(source)

	dir := pluginsDir()
	if err := os.MkdirAll(dir, 0755); err != nil {
		fatal("failed to create plugins directory: %v", err)
	}

	// Run go install into a temp GOBIN
	tmpDir, err := os.MkdirTemp("", "wt-plugin-install-*")
	if err != nil {
		fatal("failed to create temp directory: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	fmt.Printf("wt: installing %s...\n", source)
	cmd := exec.Command("go", "install", target)
	cmd.Env = append(os.Environ(), "GOBIN="+tmpDir)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		fatal("go install failed: %v", err)
	}

	// Copy binary to plugins dir
	srcPath := filepath.Join(tmpDir, binaryName)
	dstPath := filepath.Join(dir, binaryName)

	data, err := os.ReadFile(srcPath)
	if err != nil {
		fatal("failed to read installed binary: %v", err)
	}
	if err := os.WriteFile(dstPath, data, 0755); err != nil {
		fatal("failed to write plugin binary: %v", err)
	}

	// Update manifest
	manifest, err := plugin.LoadManifest()
	if err != nil {
		fatal("failed to load manifest: %v", err)
	}
	manifest.Add(plugin.ManifestEntry{
		Name:        binaryName,
		Source:      source,
		Version:     "latest",
		InstalledAt: time.Now().UTC(),
	})
	if err := plugin.SaveManifest(manifest); err != nil {
		fatal("failed to save manifest: %v", err)
	}

	fmt.Printf("wt: installed %s\n", binaryName)
}

func runPluginRemove(args []string) {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: wt plugin remove <name>")
		os.Exit(1)
	}

	name := args[0]
	dir := pluginsDir()

	// Remove binary
	binaryPath := filepath.Join(dir, name)
	if err := os.Remove(binaryPath); err != nil && !os.IsNotExist(err) {
		fatal("failed to remove plugin binary: %v", err)
	}

	// Update manifest
	manifest, err := plugin.LoadManifest()
	if err != nil {
		fatal("failed to load manifest: %v", err)
	}
	manifest.Remove(name)
	if err := plugin.SaveManifest(manifest); err != nil {
		fatal("failed to save manifest: %v", err)
	}

	fmt.Printf("wt: removed %s\n", name)
}

func runPluginList(args []string) {
	jsonOutput := false
	for _, arg := range args {
		if arg == "--json" {
			jsonOutput = true
		}
	}

	manifest, err := plugin.LoadManifest()
	if err != nil {
		fatal("failed to load manifest: %v", err)
	}

	if jsonOutput {
		if manifest.Plugins == nil {
			manifest.Plugins = []plugin.ManifestEntry{}
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		enc.Encode(manifest.Plugins)
		return
	}

	if len(manifest.Plugins) == 0 {
		fmt.Println("No plugins installed.")
		return
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tSOURCE\tVERSION")
	for _, p := range manifest.Plugins {
		fmt.Fprintf(w, "%s\t%s\t%s\n", p.Name, p.Source, p.Version)
	}
	w.Flush()
}
```

**Step 2: Verify it compiles**

Run: `cd ~/projects/wt && go build -o wt .`
Expected: No errors.

---

### Task 6: Wire up `plugin` subcommand in `main.go`

**Files:**
- Modify: `main.go`

**Step 1: Add plugin case to the switch**

In `main.go`, add after the `list` case:

```go
	case "plugin":
		command.RunPlugin(os.Args[2:])
```

**Step 2: Update `printUsage`**

Replace the `printUsage` function with:

```go
func printUsage() {
	fmt.Print(`wt — Git Worktree + Tmux Session Manager

Usage:
  wt create <branch-name> [base-ref]
  wt delete <branch-name>
  wt list [--json]
  wt plugin install <go-import-path>
  wt plugin remove <name>
  wt plugin list [--json]

Commands:
  create     Create a branch, worktree, and tmux session
  delete     Remove the tmux session and worktree (keeps branch)
  list       List worktrees and their tmux session status
  plugin     Manage plugins (install, remove, list)

Examples:
  wt create feature-login          # branch off HEAD (or config default)
  wt create feature-login main     # branch off main
  wt delete feature-login          # clean up session + worktree
  wt list                          # show all worktrees
  wt list --json                   # JSON output
  wt plugin install github.com/yousef/wt-plugin-gitspice
  wt plugin list
`)
}
```

**Step 3: Verify it compiles**

Run: `cd ~/projects/wt && go build -o wt .`
Expected: No errors.

---

### Task 7: Clean up stale binary and smoke test

**Step 1: Test help**

Run: `cd ~/projects/wt && ./wt help`
Expected: Usage text shows all commands including `plugin`.

**Step 2: Test plugin list with no plugins**

Run: `./wt plugin list`
Expected: `No plugins installed.`

**Step 3: Test plugin list --json with no plugins**

Run: `./wt plugin list --json`
Expected: `[]`

**Step 4: Test wt list still works**

Run: `./wt list`
Expected: Shows existing worktrees.

**Step 5: Verify project structure**

Run: `find ~/projects/wt -name "*.go" -not -path "*/docs/*" | sort`
Expected:
```
~/projects/wt/internal/branch/branch.go
~/projects/wt/internal/command/create.go
~/projects/wt/internal/command/delete.go
~/projects/wt/internal/command/list.go
~/projects/wt/internal/command/plugin.go
~/projects/wt/internal/config/config.go
~/projects/wt/internal/tmux/tmux.go
~/projects/wt/internal/worktree/worktree.go
~/projects/wt/main.go
~/projects/wt/plugin/manager.go
~/projects/wt/plugin/manifest.go
~/projects/wt/plugin/plugin.go
~/projects/wt/plugin/proto/plugin.pb.go
~/projects/wt/plugin/proto/plugin.proto
~/projects/wt/plugin/proto/plugin_grpc.pb.go
```

No files should exist under `cmd/`, `branch/`, `config/`, `worktree/`, or `tmux/` (old locations).

**Step 6: Install**

Run: `cd ~/projects/wt && go install . && cp $(go env GOPATH)/bin/wt ~/.local/bin/wt`
Expected: Updated `wt` on PATH.

**Step 7: Verify installed binary**

Run: `wt help`
Expected: Shows all commands including `plugin`.
