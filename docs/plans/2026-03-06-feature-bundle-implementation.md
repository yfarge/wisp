# wt Feature Bundle Implementation Plan

> **For Claude:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task.

**Goal:** Add nvim . default, `wt resume` command, global `-v` verbose logging, automatic branch cleanup on delete with `before-branch-delete` hook, and gitspice plugin untrack support.

**Architecture:** Add `internal/log` package wrapping `log/slog`. Extract tmux session setup into shared helper for create/resume reuse. Add branch merge-checking and deletion to branch package. Fire `before-branch-delete` hook so plugins (gitspice) can clean up before branch removal. Wire `-v` flag parsing in main before dispatch.

**Tech Stack:** Go 1.25, log/slog (stdlib), existing wt packages.

**Note:** This project has no git repo. Skip all git commit steps.

---

### Task 1: Change nvim default to `nvim .`

**Files:**
- Modify: `internal/config/config.go:50`

**Step 1: Update the default**

In `internal/config/config.go`, change:
```go
			{Name: "editor", Command: "nvim"},
```
To:
```go
			{Name: "editor", Command: "nvim ."},
```

**Step 2: Verify it compiles**

Run: `cd ~/projects/wt && go build -o wt .`
Expected: No errors.

---

### Task 2: Add logger package

**Files:**
- Create: `internal/log/log.go`

**Step 1: Create directory**

Run:
```bash
mkdir -p ~/projects/wt/internal/log
```

**Step 2: Write `internal/log/log.go`**

```go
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

**Step 3: Verify it compiles**

Run: `cd ~/projects/wt && go build -o wt .`
Expected: No errors (unused package is fine at build level since nothing imports it yet).

---

### Task 3: Wire `-v` flag in main.go

**Files:**
- Modify: `main.go`

**Step 1: Add log import and parse `-v` flag**

In `main.go`, change the import block:
```go
import (
	"fmt"
	"os"

	"wt/internal/command"
)
```
To:
```go
import (
	"fmt"
	"os"

	"wt/internal/command"
	"wt/internal/log"
)
```

**Step 2: Replace the `main` function**

Replace the entire `main` function:
```go
func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(0)
	}

	switch os.Args[1] {
	case "create":
		command.RunCreate(os.Args[2:])
	case "delete":
		command.RunDelete(os.Args[2:])
	case "list":
		command.RunList(os.Args[2:])
	case "plugin":
		command.RunPlugin(os.Args[2:])
	case "help", "--help", "-h":
		printUsage()
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n\n", os.Args[1])
		printUsage()
		os.Exit(1)
	}
}
```

With:
```go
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
	case "create":
		command.RunCreate(filtered[1:])
	case "delete":
		command.RunDelete(filtered[1:])
	case "list":
		command.RunList(filtered[1:])
	case "plugin":
		command.RunPlugin(filtered[1:])
	case "help", "--help", "-h":
		printUsage()
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n\n", filtered[0])
		printUsage()
		os.Exit(1)
	}
}
```

**Step 3: Verify it compiles**

Run: `cd ~/projects/wt && go build -o wt .`
Expected: No errors.

**Step 4: Test verbose flag**

Run: `./wt -v help`
Expected: Prints usage (no crash). Debug logging infra is wired but no debug messages yet.

---

### Task 4: Add debug logging to create and delete

**Files:**
- Modify: `internal/command/create.go`
- Modify: `internal/command/delete.go`

**Step 1: Add log import to create.go**

In `internal/command/create.go`, add to the import block:
```go
	"wt/internal/log"
```

**Step 2: Add debug log calls in create.go**

Add after `baseRef` is resolved (after line 44 `baseRef = cfg.DefaultBaseRef`), before the git repo validation:
```go
	log.Debug("creating worktree session", "branch", branchName, "base", baseRef, "dir", cfg.WorktreeDir)
```

Add after `branch.Create` succeeds (after line 53), before the hook:
```go
	log.Debug("branch ready", "name", branchName)
```

Add after `worktree.Create` succeeds (after line 71), before setup commands:
```go
	log.Debug("worktree ready", "path", wtPath, "new", !wtExisted)
```

Add after tmux session creation (after line 102), before window setup:
```go
	log.Debug("tmux session ready", "name", sessionName, "new", !sessionExisted)
```

**Step 3: Add log import to delete.go**

In `internal/command/delete.go`, add to the import block:
```go
	"wt/internal/log"
```

**Step 4: Add debug log calls in delete.go**

Add after line 41 (`wtPath := filepath.Join(...)`), before the session check:
```go
	log.Debug("deleting worktree session", "branch", branchName, "session", sessionName, "path", wtPath)
```

Add after killing the tmux session (after line 63), before worktree removal:
```go
	log.Debug("killed tmux session", "name", sessionName)
```

Add after removing the worktree (after line 68), before the hook:
```go
	log.Debug("removed worktree", "path", wtPath)
```

**Step 5: Verify it compiles**

Run: `cd ~/projects/wt && go build -o wt .`
Expected: No errors.

---

### Task 5: Extract tmux session setup into shared helper

**Files:**
- Create: `internal/command/session.go`
- Modify: `internal/command/create.go:97-131`

**Step 1: Write `internal/command/session.go`**

```go
package command

import (
	"os/exec"

	"wt/internal/config"
	"wt/internal/log"
	"wt/internal/tmux"
)

// setupTmuxSession creates a tmux session with configured windows.
// Idempotent — if the session already exists, it does nothing.
func setupTmuxSession(sessionName, workdir string, windows []config.Window) {
	sessionExisted := tmux.SessionExists(sessionName)
	if err := tmux.CreateSession(sessionName, workdir); err != nil {
		fatal("failed to create tmux session: %v", err)
	}

	log.Debug("tmux session ready", "name", sessionName, "new", !sessionExisted)

	if !sessionExisted && len(windows) > 0 {
		first := windows[0]
		if err := tmux.RenameWindow(sessionName, first.Name); err != nil {
			fatal("failed to rename window: %v", err)
		}
		if first.Command != "" {
			if err := tmux.SendCommand(sessionName, first.Name, first.Command); err != nil {
				fatal("failed to send command to window %s: %v", first.Name, err)
			}
		}

		for _, w := range windows[1:] {
			if err := tmux.CreateWindow(sessionName, w.Name, workdir); err != nil {
				fatal("failed to create window %s: %v", w.Name, err)
			}
			if w.Command != "" {
				if err := tmux.SendCommand(sessionName, w.Name, w.Command); err != nil {
					fatal("failed to send command to window %s: %v", w.Name, err)
				}
			}
		}

		exec.Command("tmux", "select-window", "-t", sessionName+":0").Run()
	}
}
```

**Step 2: Replace inline tmux setup in create.go**

In `internal/command/create.go`, replace lines 97-131 (from `// Create tmux session (idempotent)` through the closing brace of the `if !sessionExisted` block):

```go
	// Create tmux session (idempotent)
	sessionName := sanitizeName(branchName)
	sessionExisted := tmux.SessionExists(sessionName)
	if err := tmux.CreateSession(sessionName, wtPath); err != nil {
		fatal("failed to create tmux session: %v", err)
	}

	// Create windows only if we just created the session
	if !sessionExisted && len(cfg.Windows) > 0 {
		// Rename window 0 to first configured window
		first := cfg.Windows[0]
		if err := tmux.RenameWindow(sessionName, first.Name); err != nil {
			fatal("failed to rename window: %v", err)
		}
		if first.Command != "" {
			if err := tmux.SendCommand(sessionName, first.Name, first.Command); err != nil {
				fatal("failed to send command to window %s: %v", first.Name, err)
			}
		}

		// Create remaining windows
		for _, w := range cfg.Windows[1:] {
			if err := tmux.CreateWindow(sessionName, w.Name, wtPath); err != nil {
				fatal("failed to create window %s: %v", w.Name, err)
			}
			if w.Command != "" {
				if err := tmux.SendCommand(sessionName, w.Name, w.Command); err != nil {
					fatal("failed to send command to window %s: %v", w.Name, err)
				}
			}
		}

		// Select the first window
		exec.Command("tmux", "select-window", "-t", sessionName+":0").Run()
	}
```

With:
```go
	// Create tmux session (idempotent)
	sessionName := sanitizeName(branchName)
	setupTmuxSession(sessionName, wtPath, cfg.Windows)
```

Also remove the debug log line added in Task 4 for tmux session (since it's now inside `setupTmuxSession`).

**Step 3: Clean up unused imports in create.go**

If `tmux.SessionExists`, `tmux.CreateSession`, `tmux.RenameWindow`, `tmux.CreateWindow`, `tmux.SendCommand` are no longer directly called in create.go, check if `"wt/internal/tmux"` is still needed. It IS still needed for `tmux.AttachOrSwitch` on line 145. But `"os/exec"` may no longer be needed in create.go — check if `exec.Command` is still used elsewhere in the file (yes, it is on lines 47 and 77). So no import changes needed.

**Step 4: Verify it compiles**

Run: `cd ~/projects/wt && go build -o wt .`
Expected: No errors.

**Step 5: Test that create still works**

Run: `./wt help`
Expected: Usage prints correctly.

---

### Task 6: Add `wt resume` command

**Files:**
- Create: `internal/command/resume.go`
- Modify: `main.go`

**Step 1: Write `internal/command/resume.go`**

```go
package command

import (
	"fmt"
	"os"
	"path/filepath"

	"wt/internal/branch"
	"wt/internal/config"
	"wt/internal/log"
	"wt/internal/tmux"
	"wt/internal/worktree"
)

func RunResume(args []string) {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: wt resume <branch-name>")
		os.Exit(1)
	}

	branchName := args[0]

	cfg, err := config.Load()
	if err != nil {
		fatal("failed to load config: %v", err)
	}

	sessionName := sanitizeName(branchName)
	dirName := sanitizeName(branchName)
	wtPath := filepath.Join(cfg.WorktreeDir, dirName)

	log.Debug("resuming session", "branch", branchName, "session", sessionName, "path", wtPath)

	if !branch.Exists(branchName) {
		fatal("branch %s does not exist", branchName)
	}

	if !worktree.Exists(wtPath) {
		fatal("worktree %s does not exist", wtPath)
	}

	setupTmuxSession(sessionName, wtPath, cfg.Windows)

	if err := tmux.AttachOrSwitch(sessionName); err != nil {
		fatal("failed to attach to tmux session: %v", err)
	}
}
```

**Step 2: Add `resume` case to main.go**

In `main.go`, add after the `delete` case:
```go
	case "resume":
		command.RunResume(filtered[1:])
```

**Step 3: Update `printUsage` in main.go**

In the Usage section, add after the delete line:
```
  wt resume <branch-name>
```

In the Commands section, add after the delete line:
```
  resume     Resume a tmux session for an existing worktree
```

In the Examples section, add:
```
  wt resume feature-login          # resume after reboot
```

The full updated `printUsage`:
```go
func printUsage() {
	fmt.Print(`wt — Git Worktree + Tmux Session Manager

Usage:
  wt create <branch-name> [base-ref]
  wt delete <branch-name>
  wt resume <branch-name>
  wt list [--json]
  wt plugin install <go-import-path>
  wt plugin install-local <path>
  wt plugin remove <name>
  wt plugin list [--json]

Flags:
  -v         Verbose output (debug logging)

Commands:
  create     Create a branch, worktree, and tmux session
  delete     Remove the tmux session and worktree
  resume     Resume a tmux session for an existing worktree
  list       List worktrees and their tmux session status
  plugin     Manage plugins (install, remove, list)

Examples:
  wt create feature-login          # branch off HEAD (or config default)
  wt create feature-login main     # branch off main
  wt delete feature-login          # clean up session + worktree
  wt resume feature-login          # resume after reboot
  wt list                          # show all worktrees
  wt list --json                   # JSON output
  wt plugin install github.com/yousef/wt-plugin-gitspice
  wt plugin install-local ../wt-plugin-gitspice
  wt plugin list
`)
}
```

**Step 4: Verify it compiles**

Run: `cd ~/projects/wt && go build -o wt .`
Expected: No errors.

**Step 5: Test help**

Run: `./wt help`
Expected: Shows `resume` command and `-v` flag.

---

### Task 7: Add branch merge-check and delete functions

**Files:**
- Modify: `internal/branch/branch.go`

**Step 1: Add imports**

In `internal/branch/branch.go`, change:
```go
import (
	"os/exec"
)
```
To:
```go
import (
	"os"
	"os/exec"
	"strings"
)
```

**Step 2: Add `IsMerged` function**

Add after the `Create` function:

```go
func IsMerged(name string, baseRef string) bool {
	args := []string{"branch", "--merged"}
	if baseRef != "" {
		args = append(args, baseRef)
	}
	cmd := exec.Command("git", args...)
	out, err := cmd.Output()
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		line = strings.TrimPrefix(line, "* ")
		if line == name {
			return true
		}
	}
	return false
}
```

**Step 3: Add `Delete` and `ForceDelete` functions**

Add after `IsMerged`:

```go
func Delete(name string) error {
	cmd := exec.Command("git", "branch", "-d", name)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func ForceDelete(name string) error {
	cmd := exec.Command("git", "branch", "-D", name)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}
```

**Step 4: Verify it compiles**

Run: `cd ~/projects/wt && go build -o wt .`
Expected: No errors.

---

### Task 8: Add branch cleanup to delete command

**Files:**
- Modify: `internal/command/delete.go`

**Step 1: Add imports**

In `internal/command/delete.go`, add to the import block:
```go
	"strings"

	"wt/internal/branch"
```

(Note: `"wt/internal/log"` should already be there from Task 4.)

**Step 2: Add branch cleanup logic with `before-branch-delete` hook**

In `internal/command/delete.go`, replace the final line:
```go
	fmt.Printf("wt: deleted session and worktree for %s\n", branchName)
```

With:
```go
	// Determine if branch should be deleted
	deleteBranch := false
	if branch.IsMerged(branchName, cfg.DefaultBaseRef) {
		log.Debug("branch is merged", "name", branchName)
		deleteBranch = true
	} else {
		fmt.Printf("Branch %s has unmerged changes. Delete anyway? [y/N] ", branchName)
		var answer string
		fmt.Scanln(&answer)
		answer = strings.ToLower(strings.TrimSpace(answer))
		if answer == "y" || answer == "yes" {
			deleteBranch = true
		}
	}

	if deleteBranch {
		// Hook: before-branch-delete — lets plugins clean up (e.g. gs branch untrack)
		if err := mgr.RunHook(&plugin.HookContext{
			HookName:   "before-branch-delete",
			BranchName: branchName,
		}); err != nil {
			fatal("%v", err)
		}

		if branch.IsMerged(branchName, cfg.DefaultBaseRef) {
			if err := branch.Delete(branchName); err != nil {
				fatal("failed to delete branch: %v", err)
			}
		} else {
			if err := branch.ForceDelete(branchName); err != nil {
				fatal("failed to delete branch: %v", err)
			}
		}
		fmt.Printf("wt: deleted session, worktree, and branch for %s\n", branchName)
	} else {
		fmt.Printf("wt: deleted session and worktree for %s (kept branch)\n", branchName)
	}
```

**Step 3: Update the delete description in main.go usage**

In `main.go`, in the Commands section of `printUsage`, change:
```
  delete     Remove the tmux session and worktree
```
To:
```
  delete     Remove the tmux session, worktree, and branch
```

**Step 4: Verify it compiles**

Run: `cd ~/projects/wt && go build -o wt .`
Expected: No errors.

---

### Task 9: Update gitspice plugin to handle `before-branch-delete`

**Files:**
- Modify: `~/projects/wt-plugin-gitspice/main.go`

**Step 1: Read the current plugin**

Read `~/projects/wt-plugin-gitspice/main.go` to see the current implementation.

**Step 2: Add `before-branch-delete` handler**

In `main.go`, update the `Hook` method. Currently it only handles `after-worktree-create`. Add handling for `before-branch-delete`.

Replace the `Hook` method:
```go
func (p *gitspicePlugin) Hook(ctx context.Context, hookCtx *plugin.HookContext) error {
	switch hookCtx.HookName {
	case "after-worktree-create":
		return p.trackBranch(ctx, hookCtx)
	case "before-branch-delete":
		return p.untrackBranch(ctx, hookCtx)
	default:
		return nil
	}
}

func (p *gitspicePlugin) trackBranch(ctx context.Context, hookCtx *plugin.HookContext) error {
	args := []string{"branch", "track"}
	if hookCtx.BaseRef != "" {
		args = append(args, "--base", hookCtx.BaseRef)
	}

	cmd := exec.CommandContext(ctx, "gs", args...)
	cmd.Dir = hookCtx.WorktreePath
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	if err := cmd.Run(); err != nil {
		return fmt.Errorf("gs branch track failed: %w", err)
	}
	return nil
}

func (p *gitspicePlugin) untrackBranch(ctx context.Context, hookCtx *plugin.HookContext) error {
	cmd := exec.CommandContext(ctx, "gs", "branch", "untrack", hookCtx.BranchName)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	if err := cmd.Run(); err != nil {
		return fmt.Errorf("gs branch untrack failed: %w", err)
	}
	return nil
}
```

Note: `untrackBranch` does NOT set `cmd.Dir` because the worktree is already removed. It runs from the current working directory, which should be in a git repo context.

**Step 3: Verify it compiles**

Run: `cd ~/projects/wt-plugin-gitspice && go build -o wt-plugin-gitspice .`
Expected: No errors.

**Step 4: Reinstall the plugin**

Run: `cd ~/projects/wt && ./wt plugin install-local ../wt-plugin-gitspice`
Expected:
```
wt: installing from ~/projects/wt-plugin-gitspice...
wt: installed gitspice
```

---

### Task 10: Smoke test and install

**Step 1: Test help**

Run: `cd ~/projects/wt && ./wt help`
Expected: Usage shows create, delete, resume, list, plugin commands, `-v` flag.

**Step 2: Test verbose flag**

Run: `./wt -v help`
Expected: Prints usage without errors.

**Step 3: Verify project structure**

Run: `find ~/projects/wt -name "*.go" -not -path "*/docs/*" -not -path "*/proto/*" | sort`
Expected:
```
~/projects/wt/internal/branch/branch.go
~/projects/wt/internal/command/create.go
~/projects/wt/internal/command/delete.go
~/projects/wt/internal/command/list.go
~/projects/wt/internal/command/plugin.go
~/projects/wt/internal/command/resume.go
~/projects/wt/internal/command/session.go
~/projects/wt/internal/config/config.go
~/projects/wt/internal/log/log.go
~/projects/wt/internal/tmux/tmux.go
~/projects/wt/internal/worktree/worktree.go
~/projects/wt/main.go
~/projects/wt/plugin/manager.go
~/projects/wt/plugin/manifest.go
~/projects/wt/plugin/plugin.go
```

**Step 4: Install**

Run: `cd ~/projects/wt && go install . && cp $(go env GOPATH)/bin/wt ~/.local/bin/wt`
Expected: Updated `wt` on PATH.

**Step 5: Verify installed binary**

Run: `wt help`
Expected: Shows all commands including `resume` and `-v` flag.
