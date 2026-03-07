# wt list + Branch Name Sanitization Implementation Plan

> **For Claude:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task.

**Goal:** Add `wt list` command and fix branch name sanitization so prefixed branches (e.g., `yousef/feature-login`) produce flat directory/session names.

**Architecture:** Extract `sanitizeName` as a shared helper in `cmd/` that strips the prefix before the first `/`, replaces remaining `/` with `-`, and `.` with `_`. Add `cmd/list.go` that scans the worktree directory and cross-references tmux sessions.

**Tech Stack:** Go 1.25, encoding/json for `--json` output.

**Note:** This project has no git repo. Skip all git commit steps.

---

### Task 1: Replace `sanitizeSessionName` with `sanitizeName`

**Files:**
- Modify: `cmd/create.go:112-114`

**Step 1: Replace the `sanitizeSessionName` function**

In `cmd/create.go`, replace:

```go
func sanitizeSessionName(name string) string {
	return strings.ReplaceAll(name, ".", "_")
}
```

With:

```go
func sanitizeName(name string) string {
	// Strip prefix up to and including first /
	if i := strings.Index(name, "/"); i != -1 {
		name = name[i+1:]
	}
	// Replace remaining / with -
	name = strings.ReplaceAll(name, "/", "-")
	// Replace . with _
	name = strings.ReplaceAll(name, ".", "_")
	return name
}
```

**Step 2: Update all call sites in `cmd/create.go`**

On line 50, change:
```go
wtPath := filepath.Join(cfg.WorktreeDir, branchName)
```
To:
```go
dirName := sanitizeName(branchName)
wtPath := filepath.Join(cfg.WorktreeDir, dirName)
```

On line 71, change:
```go
sessionName := sanitizeSessionName(branchName)
```
To:
```go
sessionName := sanitizeName(branchName)
```

**Step 3: Update `cmd/delete.go`**

On line 27, change:
```go
sessionName := sanitizeSessionName(branchName)
```
To:
```go
sessionName := sanitizeName(branchName)
```

On line 42, change:
```go
wtPath := filepath.Join(cfg.WorktreeDir, branchName)
```
To:
```go
dirName := sanitizeName(branchName)
wtPath := filepath.Join(cfg.WorktreeDir, dirName)
```

**Step 4: Verify it compiles**

Run: `cd ~/projects/wt && go build -o wt .`
Expected: No errors.

**Step 5: Manual test**

Run: `./wt help`
Expected: Usage text prints correctly (no functional change yet, just refactor).

---

### Task 2: Create `cmd/list.go`

**Files:**
- Create: `cmd/list.go`

**Step 1: Write `cmd/list.go`**

```go
package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"text/tabwriter"

	"wt/config"
	"wt/tmux"
)

type worktreeEntry struct {
	Branch    string `json:"branch"`
	Path      string `json:"path"`
	TmuxActive bool  `json:"tmux_active"`
}

func RunList(args []string) {
	jsonOutput := false
	for _, arg := range args {
		if arg == "--json" {
			jsonOutput = true
		}
	}

	cfg, err := config.Load()
	if err != nil {
		fatal("failed to load config: %v", err)
	}

	entries, err := scanWorktrees(cfg.WorktreeDir)
	if err != nil {
		fatal("failed to scan worktrees: %v", err)
	}

	if jsonOutput {
		printJSON(entries)
	} else {
		printTable(entries)
	}
}

func scanWorktrees(dir string) ([]worktreeEntry, error) {
	dirEntries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	var entries []worktreeEntry
	for _, de := range dirEntries {
		if !de.IsDir() {
			continue
		}
		name := de.Name()
		fullPath := filepath.Join(dir, name)
		active := tmux.SessionExists(name)
		entries = append(entries, worktreeEntry{
			Branch:     name,
			Path:       fullPath,
			TmuxActive: active,
		})
	}
	return entries, nil
}

func printTable(entries []worktreeEntry) {
	if len(entries) == 0 {
		fmt.Println("No worktrees found.")
		return
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "BRANCH\tPATH\tTMUX")
	for _, e := range entries {
		status := "inactive"
		if e.TmuxActive {
			status = "active"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\n", e.Branch, e.Path, status)
	}
	w.Flush()
}

func printJSON(entries []worktreeEntry) {
	if entries == nil {
		entries = []worktreeEntry{}
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	enc.Encode(entries)
}
```

**Step 2: Verify it compiles**

Run: `cd ~/projects/wt && go build -o wt .`
Expected: No errors (list.go compiles but isn't wired up yet).

---

### Task 3: Wire up `list` in `main.go`

**Files:**
- Modify: `main.go`

**Step 1: Add list case to the switch**

In `main.go`, add after the `delete` case (line 20):

```go
	case "list":
		cmd.RunList(os.Args[2:])
```

**Step 2: Update `printUsage`**

Replace the entire `printUsage` function with:

```go
func printUsage() {
	fmt.Print(`wt — Git Worktree + Tmux Session Manager

Usage:
  wt create <branch-name> [base-ref]
  wt delete <branch-name>
  wt list [--json]

Commands:
  create     Create a branch, worktree, and tmux session
  delete     Remove the tmux session and worktree (keeps branch)
  list       List worktrees and their tmux session status

Examples:
  wt create feature-login          # branch off HEAD (or config default)
  wt create feature-login main     # branch off main
  wt delete feature-login          # clean up session + worktree
  wt list                          # show all worktrees
  wt list --json                   # JSON output
`)
}
```

**Step 3: Verify it compiles**

Run: `cd ~/projects/wt && go build -o wt .`
Expected: No errors.

---

### Task 4: Manual smoke test

**Step 1: Test help**

Run: `cd ~/projects/wt && ./wt help`
Expected: Usage text shows `create`, `delete`, and `list` commands.

**Step 2: Test list with no worktrees**

Run: `./wt list`
Expected: `No worktrees found.` (or lists any existing worktrees in ~/worktrees).

**Step 3: Test list with --json and no worktrees**

Run: `./wt list --json`
Expected: `[]`

**Step 4: Test create with prefixed branch name**

From inside a git repo, run:
```bash
./wt create yousef/test-sanitize
```
Expected: Worktree created at `~/worktrees/test-sanitize` (not `~/worktrees/yousef/test-sanitize`). Tmux session named `test-sanitize`.

**Step 5: Test list shows the worktree**

Run: `./wt list`
Expected:
```
BRANCH          PATH                                    TMUX
test-sanitize   ~/worktrees/test-sanitize   active
```

**Step 6: Test list --json**

Run: `./wt list --json`
Expected:
```json
[
  {
    "branch": "test-sanitize",
    "path": "~/worktrees/test-sanitize",
    "tmux_active": true
  }
]
```

**Step 7: Test delete with prefixed branch name**

Run: `./wt delete yousef/test-sanitize`
Expected: Session killed, worktree at `~/worktrees/test-sanitize` removed.

**Step 8: Install**

Run: `cd ~/projects/wt && go install .`
Expected: `wt` updated on PATH.
