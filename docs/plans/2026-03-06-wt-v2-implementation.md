# wt v2 Implementation Plan

> **For Claude:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task.

**Goal:** Upgrade `wt` from a flat single-command CLI to a domain-layer architecture with configurable tmux windows, worktree cleanup, and TOML config.

**Architecture:** Four domain packages (`config`, `branch`, `worktree`, `tmux`) expose idempotent functions. Two command orchestrators (`cmd/create`, `cmd/delete`) compose them. `main.go` dispatches CLI args to commands.

**Tech Stack:** Go 1.25, `BurntSushi/toml` for config parsing, no other external dependencies.

**Design doc:** `docs/plans/2026-03-06-wt-v2-design.md`

**Note:** This project has no git repo. Skip all git commit steps.

---

### Task 1: Add TOML dependency

**Files:**
- Modify: `go.mod`

**Step 1: Add the dependency**

Run:
```bash
cd ~/projects/wt && go get github.com/BurntSushi/toml
```

**Step 2: Verify**

Run: `cat go.mod`
Expected: `require github.com/BurntSushi/toml` line present.

---

### Task 2: Create `config` package

**Files:**
- Create: `config/config.go`

**Step 1: Create the directory**

Run: `mkdir -p ~/projects/wt/config`

**Step 2: Write `config/config.go`**

```go
package config

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

type Window struct {
	Name    string `toml:"name"`
	Command string `toml:"command"`
}

type Config struct {
	WorktreeDir    string   `toml:"worktree_dir"`
	DefaultBaseRef string   `toml:"default_base_ref"`
	Windows        []Window `toml:"windows"`
	SetupCommands  []string `toml:"setup_commands"`
}

func Load() (*Config, error) {
	cfg := defaults()

	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}

	path := filepath.Join(home, ".config", "wt", "config.toml")
	if _, err := os.Stat(path); os.IsNotExist(err) {
		cfg.WorktreeDir = expandTilde(cfg.WorktreeDir, home)
		return cfg, nil
	}

	if _, err := toml.DecodeFile(path, cfg); err != nil {
		return nil, err
	}

	cfg.WorktreeDir = expandTilde(cfg.WorktreeDir, home)
	return cfg, nil
}

func defaults() *Config {
	return &Config{
		WorktreeDir:    "~/worktrees",
		DefaultBaseRef: "",
		Windows: []Window{
			{Name: "editor", Command: "nvim"},
			{Name: "claude", Command: "claude"},
			{Name: "terminal", Command: ""},
		},
		SetupCommands: nil,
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

**Step 3: Verify it compiles**

Run: `cd ~/projects/wt && go build ./config/`
Expected: No errors.

---

### Task 3: Create `branch` package

**Files:**
- Create: `branch/branch.go`

**Step 1: Create the directory**

Run: `mkdir -p ~/projects/wt/branch`

**Step 2: Write `branch/branch.go`**

```go
package branch

import (
	"os/exec"
)

func Exists(name string) bool {
	cmd := exec.Command("git", "rev-parse", "--verify", name)
	return cmd.Run() == nil
}

func Create(name string, baseRef string) error {
	if Exists(name) {
		return nil
	}

	args := []string{"branch", name}
	if baseRef != "" {
		args = append(args, baseRef)
	}

	cmd := exec.Command("git", args...)
	return cmd.Run()
}
```

**Step 3: Verify it compiles**

Run: `cd ~/projects/wt && go build ./branch/`
Expected: No errors.

---

### Task 4: Create `worktree` package

**Files:**
- Create: `worktree/worktree.go`

**Step 1: Create the directory**

Run: `mkdir -p ~/projects/wt/worktree`

**Step 2: Write `worktree/worktree.go`**

```go
package worktree

import (
	"os"
	"os/exec"
)

func Exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func Create(path string, branch string) error {
	if Exists(path) {
		return nil
	}

	cmd := exec.Command("git", "worktree", "add", path, branch)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func Remove(path string) error {
	if !Exists(path) {
		return nil
	}

	cmd := exec.Command("git", "worktree", "remove", path)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}
```

**Step 3: Verify it compiles**

Run: `cd ~/projects/wt && go build ./worktree/`
Expected: No errors.

---

### Task 5: Create `tmux` package

**Files:**
- Create: `tmux/tmux.go`

**Step 1: Create the directory**

Run: `mkdir -p ~/projects/wt/tmux`

**Step 2: Write `tmux/tmux.go`**

```go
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
	// Try switching to last session
	cmd := exec.Command("tmux", "switch-client", "-l")
	if cmd.Run() == nil {
		return nil
	}

	// No other session — detach
	cmd = exec.Command("tmux", "detach-client")
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}
```

**Step 3: Verify it compiles**

Run: `cd ~/projects/wt && go build ./tmux/`
Expected: No errors.

---

### Task 6: Create `cmd/create.go`

**Files:**
- Create: `cmd/create.go`

**Step 1: Create the directory**

Run: `mkdir -p ~/projects/wt/cmd`

**Step 2: Write `cmd/create.go`**

```go
package cmd

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"wt/branch"
	"wt/config"
	"wt/tmux"
	"wt/worktree"
)

func RunCreate(args []string) {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: wt create <branch-name> [base-ref]")
		os.Exit(1)
	}

	branchName := args[0]
	baseRef := ""
	if len(args) >= 2 {
		baseRef = args[1]
	}

	// Load config
	cfg, err := config.Load()
	if err != nil {
		fatal("failed to load config: %v", err)
	}

	// Resolve base ref: CLI arg > config default > HEAD (empty string)
	if baseRef == "" {
		baseRef = cfg.DefaultBaseRef
	}

	// Validate we're inside a git repo
	if err := exec.Command("git", "rev-parse", "--git-dir").Run(); err != nil {
		fatal("not inside a git repository")
	}

	// Create branch (idempotent)
	if err := branch.Create(branchName, baseRef); err != nil {
		fatal("failed to create branch: %v", err)
	}

	// Create worktree (idempotent)
	wtPath := filepath.Join(cfg.WorktreeDir, branchName)
	wtExisted := worktree.Exists(wtPath)
	if err := worktree.Create(wtPath, branchName); err != nil {
		fatal("failed to create worktree: %v", err)
	}

	// Run setup commands only if we just created the worktree
	if !wtExisted {
		for _, setupCmd := range cfg.SetupCommands {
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

	// Create tmux session (idempotent)
	sessionName := sanitizeSessionName(branchName)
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

	// Attach or switch
	if err := tmux.AttachOrSwitch(sessionName); err != nil {
		fatal("failed to attach to tmux session: %v", err)
	}
}

func sanitizeSessionName(name string) string {
	return strings.ReplaceAll(name, ".", "_")
}

func fatal(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "wt: "+format+"\n", args...)
	os.Exit(1)
}
```

**Step 3: Verify it compiles**

Run: `cd ~/projects/wt && go build ./cmd/`
Expected: No errors.

---

### Task 7: Create `cmd/delete.go`

**Files:**
- Create: `cmd/delete.go`

**Step 1: Write `cmd/delete.go`**

```go
package cmd

import (
	"fmt"
	"os"
	"path/filepath"

	"wt/config"
	"wt/tmux"
	"wt/worktree"
)

func RunDelete(args []string) {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: wt delete <branch-name>")
		os.Exit(1)
	}

	branchName := args[0]

	// Load config
	cfg, err := config.Load()
	if err != nil {
		fatal("failed to load config: %v", err)
	}

	sessionName := sanitizeSessionName(branchName)

	// If we're inside the target session, switch away first
	if tmux.CurrentSession() == sessionName {
		if err := tmux.SwitchToLastOrDetach(); err != nil {
			fatal("failed to switch away from session: %v", err)
		}
	}

	// Kill tmux session (idempotent)
	if err := tmux.KillSession(sessionName); err != nil {
		fatal("failed to kill tmux session: %v", err)
	}

	// Remove worktree (idempotent)
	wtPath := filepath.Join(cfg.WorktreeDir, branchName)
	if err := worktree.Remove(wtPath); err != nil {
		fatal("failed to remove worktree: %v", err)
	}

	fmt.Printf("wt: deleted session and worktree for %s\n", branchName)
}
```

**Step 2: Verify it compiles**

Run: `cd ~/projects/wt && go build ./cmd/`
Expected: No errors.

---

### Task 8: Update `main.go`

**Files:**
- Modify: `main.go` (complete rewrite)

**Step 1: Rewrite `main.go`**

```go
package main

import (
	"fmt"
	"os"

	"wt/cmd"
)

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(0)
	}

	switch os.Args[1] {
	case "create":
		cmd.RunCreate(os.Args[2:])
	case "delete":
		cmd.RunDelete(os.Args[2:])
	case "help", "--help", "-h":
		printUsage()
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n\n", os.Args[1])
		printUsage()
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Print(`wt — Git Worktree + Tmux Session Manager

Usage:
  wt create <branch-name> [base-ref]
  wt delete <branch-name>

Commands:
  create     Create a branch, worktree, and tmux session
  delete     Remove the tmux session and worktree (keeps branch)

Examples:
  wt create feature-login          # branch off HEAD (or config default)
  wt create feature-login main     # branch off main
  wt delete feature-login          # clean up session + worktree
`)
}
```

**Step 2: Delete old files**

Delete the following files that are now replaced by the domain packages and cmd package:
- `create.go` (replaced by `cmd/create.go`)

Keep `exec.go` — it's no longer needed since `tmux.AttachOrSwitch` handles `syscall.Exec` directly. Delete it too.

**Step 3: Verify the full build**

Run: `cd ~/projects/wt && go build -o wt .`
Expected: Binary `wt` produced with no errors.

---

### Task 9: Manual smoke test

**Step 1: Test help output**

Run: `cd ~/projects/wt && ./wt help`
Expected: Usage text showing both `create` and `delete` commands.

**Step 2: Test create (from inside a git repo)**

Run from a git repo:
```bash
./wt create test-wt-v2
```
Expected: Branch created, worktree created at configured path, tmux session with 3 windows (editor running nvim, claude running claude, terminal empty), attached to session.

**Step 3: Test idempotent create**

Run same command again:
```bash
./wt create test-wt-v2
```
Expected: Skips existing branch/worktree/session, attaches to existing session.

**Step 4: Test delete**

```bash
./wt delete test-wt-v2
```
Expected: Session killed, worktree removed, branch still exists.

**Step 5: Test idempotent delete**

```bash
./wt delete test-wt-v2
```
Expected: No errors, reports deletion even though nothing to clean up.

---

### Task 10: Install the binary

**Step 1: Install**

Run: `cd ~/projects/wt && go install .`
Expected: `wt` available on PATH.
