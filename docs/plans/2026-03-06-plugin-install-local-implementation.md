# Plugin Install-Local Implementation Plan

> **For Claude:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task.

**Goal:** Add `wt plugin install-local <path>` command to build and install plugins from local Go project directories.

**Architecture:** Add `install-local` subcommand to the existing plugin command switch in `internal/command/plugin.go`. The function resolves the path, builds with `go build`, copies the binary to the plugins dir (stripping `wt-plugin-` prefix for the installed name), and registers in the manifest.

**Tech Stack:** Go 1.25, existing plugin manifest system.

**Note:** This project has no git repo. Skip all git commit steps.

---

### Task 1: Add `runPluginInstallLocal` function

**Files:**
- Modify: `internal/command/plugin.go`

**Step 1: Add `install-local` case to the switch in `RunPlugin`**

In `internal/command/plugin.go`, change:
```go
	switch args[0] {
	case "install":
		runPluginInstall(args[1:])
	case "remove":
		runPluginRemove(args[1:])
	case "list":
		runPluginList(args[1:])
```
To:
```go
	switch args[0] {
	case "install":
		runPluginInstall(args[1:])
	case "install-local":
		runPluginInstallLocal(args[1:])
	case "remove":
		runPluginRemove(args[1:])
	case "list":
		runPluginList(args[1:])
```

**Step 2: Add the `runPluginInstallLocal` function**

Add after `runPluginInstall`:

```go
func runPluginInstallLocal(args []string) {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: wt plugin install-local <path>")
		os.Exit(1)
	}

	srcDir, err := filepath.Abs(args[0])
	if err != nil {
		fatal("failed to resolve path: %v", err)
	}

	// Derive binary name from directory, strip wt-plugin- prefix
	binaryName := filepath.Base(srcDir)
	installedName := strings.TrimPrefix(binaryName, "wt-plugin-")

	dir := pluginsDir()
	if err := os.MkdirAll(dir, 0755); err != nil {
		fatal("failed to create plugins directory: %v", err)
	}

	// Build into a temp directory
	tmpDir, err := os.MkdirTemp("", "wt-plugin-install-*")
	if err != nil {
		fatal("failed to create temp directory: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	tmpBinary := filepath.Join(tmpDir, installedName)

	fmt.Printf("wt: installing from %s...\n", srcDir)
	cmd := exec.Command("go", "build", "-o", tmpBinary, ".")
	cmd.Dir = srcDir
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		fatal("go build failed: %v", err)
	}

	// Copy binary to plugins dir
	dstPath := filepath.Join(dir, installedName)
	data, err := os.ReadFile(tmpBinary)
	if err != nil {
		fatal("failed to read built binary: %v", err)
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
		Name:        installedName,
		Source:      srcDir,
		Version:     "local",
		InstalledAt: time.Now().UTC(),
	})
	if err := plugin.SaveManifest(manifest); err != nil {
		fatal("failed to save manifest: %v", err)
	}

	fmt.Printf("wt: installed %s\n", installedName)
}
```

**Step 3: Add `"strings"` import**

In `internal/command/plugin.go`, add `"strings"` to the import block:

```go
import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"wt/plugin"
)
```

**Step 4: Update `printPluginUsage`**

Change:
```go
func printPluginUsage() {
	fmt.Print(`Usage:
  wt plugin install <go-import-path>
  wt plugin remove <name>
  wt plugin list [--json]
`)
}
```
To:
```go
func printPluginUsage() {
	fmt.Print(`Usage:
  wt plugin install <go-import-path>
  wt plugin install-local <path>
  wt plugin remove <name>
  wt plugin list [--json]
`)
}
```

**Step 5: Verify it compiles**

Run: `cd ~/projects/wt && go build -o wt .`
Expected: No errors.

---

### Task 2: Update `main.go` usage text

**Files:**
- Modify: `main.go:41`

**Step 1: Add `install-local` to usage**

In `main.go`, change:
```go
  wt plugin install <go-import-path>
  wt plugin remove <name>
  wt plugin list [--json]
```
To:
```go
  wt plugin install <go-import-path>
  wt plugin install-local <path>
  wt plugin remove <name>
  wt plugin list [--json]
```

And add to the examples section, after the `wt plugin install` example:
```go
  wt plugin install-local ../wt-plugin-gitspice
```

**Step 2: Verify it compiles**

Run: `cd ~/projects/wt && go build -o wt .`
Expected: No errors.

---

### Task 3: Remove manually-installed binary and install via `wt plugin install-local`

**Step 1: Remove the manually-copied plugin**

Run:
```bash
rm -f ~/.config/wt/plugins/gitspice
```

**Step 2: Install using the new command**

Run:
```bash
cd ~/projects/wt && ./wt plugin install-local ../wt-plugin-gitspice
```

Expected:
```
wt: installing from ~/projects/wt-plugin-gitspice...
wt: installed gitspice
```

**Step 3: Verify with `wt plugin list`**

Run:
```bash
./wt plugin list
```

Expected:
```
NAME      SOURCE                                                    VERSION
gitspice  ~/projects/wt-plugin-gitspice  local
```

**Step 4: Verify with `wt plugin list --json`**

Run:
```bash
./wt plugin list --json
```

Expected: JSON array with one entry containing name "gitspice", source path, version "local".

**Step 5: Install updated wt binary**

Run:
```bash
cd ~/projects/wt && go install . && cp $(go env GOPATH)/bin/wt ~/.local/bin/wt
```

**Step 6: Verify installed binary**

Run:
```bash
wt plugin list
```

Expected: Shows gitspice plugin.
