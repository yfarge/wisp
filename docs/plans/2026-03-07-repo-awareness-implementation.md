# Repo Awareness Implementation Plan

> **For Claude:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task.

**Goal:** Add repo awareness so worktrees and tmux sessions are namespaced per-repository, preventing collisions when the same branch name is used across different repos.

**Architecture:** Detect the repo name from the git root directory basename. Nest worktree directories under `~/worktrees/<repo>/`. Use separate tmux servers per repo via the `-L` flag, keeping session names unchanged.

**Tech Stack:** Go, tmux `-L` (named socket), git rev-parse

---

### Task 1: Add DetectRepoName function

**Files:**
- Create: `internal/config/repo_name.go`
- Create: `internal/config/repo_name_test.go`

**Step 1: Write the failing test**

In `internal/config/repo_name_test.go`:

```go
package config

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestDetectRepoName(t *testing.T) {
	// Create a temp git repo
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

	// Save and restore working directory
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
	// Create a temp git repo with a worktree
	dir := t.TempDir()
	repoDir := filepath.Join(dir, "my-app")
	if err := os.MkdirAll(repoDir, 0755); err != nil {
		t.Fatal(err)
	}

	// Init repo and create initial commit (needed for worktree)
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

	// Create a worktree
	wtDir := filepath.Join(dir, "worktrees", "test")
	cmd = exec.Command("git", "worktree", "add", "-b", "test", wtDir)
	cmd.Dir = repoDir
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}

	// Detect from inside the worktree — should still return main repo name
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

**Step 2: Run tests to verify they fail**

Run: `cd ~/worktrees/wt-improver && go test ./internal/config/ -run TestDetectRepoName -v`
Expected: FAIL — `DetectRepoName` not defined

**Step 3: Write minimal implementation**

In `internal/config/repo_name.go`:

```go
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
	// --git-common-dir points to the main repo's .git even from worktrees
	out, err := exec.Command("git", "rev-parse", "--path-format=absolute", "--git-common-dir").Output()
	if err != nil {
		return "", fmt.Errorf("not inside a git repository")
	}
	// --git-common-dir returns /path/to/repo/.git — parent is the repo root
	gitCommonDir := strings.TrimSpace(string(out))
	repoRoot := filepath.Dir(gitCommonDir)
	return filepath.Base(repoRoot), nil
}
```

**Step 4: Run tests to verify they pass**

Run: `cd ~/worktrees/wt-improver && go test ./internal/config/ -run TestDetectRepoName -v`
Expected: PASS

**Step 5: Commit**

```bash
git add internal/config/repo_name.go internal/config/repo_name_test.go
git commit -m "feat: add DetectRepoName function for repo awareness"
```

---

### Task 2: Add server parameter to tmux package

**Files:**
- Modify: `internal/tmux/tmux.go` (entire file)

This task refactors all tmux functions to accept a `server` parameter and prepend `-L server` to every tmux command. Also adds a `SelectWindow` function to replace the raw `exec.Command` in session.go.

**Step 1: Refactor tmux.go**

Replace the entire contents of `internal/tmux/tmux.go` with:

```go
package tmux

import (
	"os"
	"os/exec"
	"strings"
	"syscall"
)

// tmuxCmd builds an exec.Command with the -L server flag prepended.
func tmuxCmd(server string, args ...string) *exec.Cmd {
	full := append([]string{"-L", server}, args...)
	return exec.Command("tmux", full...)
}

func SessionExists(server, name string) bool {
	cmd := tmuxCmd(server, "has-session", "-t", name)
	return cmd.Run() == nil
}

func CreateSession(server, name, workdir string) error {
	if SessionExists(server, name) {
		return nil
	}

	cmd := tmuxCmd(server, "new-session", "-d", "-s", name, "-c", workdir)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func RenameWindow(server, session, name string) error {
	cmd := tmuxCmd(server, "rename-window", "-t", session+":0", name)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func CreateWindow(server, session, name, workdir string) error {
	cmd := tmuxCmd(server, "new-window", "-t", session, "-n", name, "-c", workdir)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func SendCommand(server, session, window, command string) error {
	target := session + ":" + window
	cmd := tmuxCmd(server, "send-keys", "-t", target, command, "Enter")
	return cmd.Run()
}

func SelectWindow(server, session string, index int) error {
	target := session + ":" + string(rune('0'+index))
	cmd := tmuxCmd(server, "select-window", "-t", target)
	return cmd.Run()
}

func KillSession(server, name string) error {
	if !SessionExists(server, name) {
		return nil
	}

	cmd := tmuxCmd(server, "kill-session", "-t", name)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func CurrentSession(server string) string {
	if os.Getenv("TMUX") == "" {
		return ""
	}

	out, err := tmuxCmd(server, "display-message", "-p", "#S").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func AttachOrSwitch(server, name string) error {
	if os.Getenv("TMUX") != "" {
		cmd := tmuxCmd(server, "switch-client", "-t", name)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		return cmd.Run()
	}

	tmuxPath, err := exec.LookPath("tmux")
	if err != nil {
		return err
	}
	return syscall.Exec(tmuxPath, []string{"tmux", "-L", server, "attach-session", "-t", name}, os.Environ())
}

func SwitchToLastOrDetach(server string) error {
	cmd := tmuxCmd(server, "switch-client", "-l")
	if cmd.Run() == nil {
		return nil
	}

	cmd = tmuxCmd(server, "detach-client")
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}
```

**Step 2: Verify it compiles (callers will break — that's expected)**

Run: `cd ~/worktrees/wt-improver && go build ./internal/tmux/`
Expected: PASS (package compiles on its own)

**Step 3: Commit**

```bash
git add internal/tmux/tmux.go
git commit -m "refactor: add server parameter to all tmux functions"
```

---

### Task 3: Update session.go to accept server parameter

**Files:**
- Modify: `internal/command/session.go`

**Step 1: Update setupTmuxSession**

Change the function signature and all tmux calls in `internal/command/session.go`:

```go
package command

import (
	"wt/internal/config"
	"wt/internal/log"
	"wt/internal/tmux"
)

// setupTmuxSession creates a tmux session with configured windows.
// Idempotent — if the session already exists, it does nothing.
func setupTmuxSession(server, sessionName, workdir string, windows []config.Window) {
	sessionExisted := tmux.SessionExists(server, sessionName)
	if err := tmux.CreateSession(server, sessionName, workdir); err != nil {
		fatal("failed to create tmux session: %v", err)
	}

	log.Debug("tmux session ready", "name", sessionName, "new", !sessionExisted)

	if !sessionExisted && len(windows) > 0 {
		first := windows[0]
		if err := tmux.RenameWindow(server, sessionName, first.Name); err != nil {
			fatal("failed to rename window: %v", err)
		}
		if first.Command != "" {
			if err := tmux.SendCommand(server, sessionName, first.Name, first.Command); err != nil {
				fatal("failed to send command to window %s: %v", first.Name, err)
			}
		}

		for _, w := range windows[1:] {
			if err := tmux.CreateWindow(server, sessionName, w.Name, workdir); err != nil {
				fatal("failed to create window %s: %v", w.Name, err)
			}
			if w.Command != "" {
				if err := tmux.SendCommand(server, sessionName, w.Name, w.Command); err != nil {
					fatal("failed to send command to window %s: %v", w.Name, err)
				}
			}
		}

		tmux.SelectWindow(server, sessionName, 0)
	}
}
```

**Step 2: Verify it compiles (callers of setupTmuxSession will still break — expected)**

Run: `cd ~/worktrees/wt-improver && go build ./internal/command/session.go ./internal/command/add.go ./internal/command/remove.go ./internal/command/resume.go ./internal/command/list.go ./internal/command/plugin.go 2>&1 | head -20`
Expected: Compilation errors in add.go, remove.go, resume.go (missing server argument) — this is expected and will be fixed in the next tasks.

**Step 3: Commit**

```bash
git add internal/command/session.go
git commit -m "refactor: add server parameter to setupTmuxSession"
```

---

### Task 4: Update add.go with repo awareness

**Files:**
- Modify: `internal/command/add.go`

**Step 1: Update RunAdd**

Replace the contents of `internal/command/add.go`:

```go
package command

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"wt/internal/branch"
	"wt/internal/config"
	"wt/internal/log"
	"wt/plugin"
	"wt/internal/tmux"
	"wt/internal/worktree"
)

func RunAdd(args []string) {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: wt add <branch-name> [base-ref]")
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

	// Detect repo name
	repoName, err := config.DetectRepoName()
	if err != nil {
		fatal("%v", err)
	}

	// Initialize plugin manager
	mgr, err := plugin.NewManager()
	if err != nil {
		fatal("failed to initialize plugins: %v", err)
	}

	// Resolve base ref: CLI arg > config default > HEAD (empty string)
	if baseRef == "" {
		baseRef = cfg.DefaultBaseRef
	}

	log.Debug("creating worktree session", "branch", branchName, "base", baseRef, "repo", repoName, "dir", cfg.WorktreeDir)

	// Validate we're inside a git repo
	if err := exec.Command("git", "rev-parse", "--git-dir").Run(); err != nil {
		fatal("not inside a git repository")
	}

	// Create branch (idempotent)
	if err := branch.Create(branchName, baseRef); err != nil {
		fatal("failed to create branch: %v", err)
	}

	log.Debug("branch ready", "name", branchName)

	// Hook: after-branch-create
	if err := mgr.RunHook(&plugin.HookContext{
		HookName:   "after-branch-create",
		BranchName: branchName,
		BaseRef:    baseRef,
	}); err != nil {
		fatal("%v", err)
	}

	// Create worktree (idempotent) — nested under repo name
	dirName := sanitizeName(branchName)
	repoDir := filepath.Join(cfg.WorktreeDir, repoName)
	if err := os.MkdirAll(repoDir, 0755); err != nil {
		fatal("failed to create repo directory: %v", err)
	}
	wtPath := filepath.Join(repoDir, dirName)
	wtExisted := worktree.Exists(wtPath)
	if err := worktree.Create(wtPath, branchName); err != nil {
		fatal("failed to create worktree: %v", err)
	}

	log.Debug("worktree ready", "path", wtPath, "new", !wtExisted)

	// Run setup commands only if we just created the worktree
	if !wtExisted {
		remoteURL := config.DetectRemoteURL()
		log.Debug("detected remote", "url", remoteURL)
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

	// Hook: after-worktree-create
	if err := mgr.RunHook(&plugin.HookContext{
		HookName:     "after-worktree-create",
		BranchName:   branchName,
		BaseRef:      baseRef,
		WorktreePath: wtPath,
	}); err != nil {
		fatal("%v", err)
	}

	// Create tmux session on repo-specific server (idempotent)
	sessionName := sanitizeName(branchName)
	setupTmuxSession(repoName, sessionName, wtPath, cfg.Windows)

	// Hook: after-session-create
	if err := mgr.RunHook(&plugin.HookContext{
		HookName:     "after-session-create",
		BranchName:   branchName,
		BaseRef:      baseRef,
		WorktreePath: wtPath,
		SessionName:  sessionName,
	}); err != nil {
		fatal("%v", err)
	}

	// Attach or switch
	if err := tmux.AttachOrSwitch(repoName, sessionName); err != nil {
		fatal("failed to attach to tmux session: %v", err)
	}
}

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

func fatal(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "wt: "+format+"\n", args...)
	os.Exit(1)
}
```

**Step 2: Verify add.go compiles**

Run: `cd ~/worktrees/wt-improver && go build ./internal/command/ 2>&1 | head -20`
Expected: Still errors from remove.go, resume.go, list.go (expected — those are next)

**Step 3: Commit**

```bash
git add internal/command/add.go
git commit -m "feat: add repo awareness to wt add command"
```

---

### Task 5: Update remove.go with repo awareness

**Files:**
- Modify: `internal/command/remove.go`

**Step 1: Update RunRemove**

Replace the contents of `internal/command/remove.go`:

```go
package command

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"wt/internal/branch"
	"wt/internal/config"
	"wt/internal/log"
	"wt/plugin"
	"wt/internal/tmux"
	"wt/internal/worktree"
)

func RunRemove(args []string) {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: wt remove <branch-name>")
		os.Exit(1)
	}

	branchName := args[0]

	// Load config
	cfg, err := config.Load()
	if err != nil {
		fatal("failed to load config: %v", err)
	}

	// Detect repo name
	repoName, err := config.DetectRepoName()
	if err != nil {
		fatal("%v", err)
	}

	// Initialize plugin manager
	mgr, err := plugin.NewManager()
	if err != nil {
		fatal("failed to initialize plugins: %v", err)
	}

	sessionName := sanitizeName(branchName)
	dirName := sanitizeName(branchName)
	wtPath := filepath.Join(cfg.WorktreeDir, repoName, dirName)

	log.Debug("deleting worktree session", "branch", branchName, "session", sessionName, "repo", repoName, "path", wtPath)

	// Move to main repo root so CWD survives worktree removal
	gitCommonDir, err := exec.Command("git", "rev-parse", "--path-format=absolute", "--git-common-dir").Output()
	if err != nil {
		fatal("not inside a git repository")
	}
	repoRoot := filepath.Dir(strings.TrimSpace(string(gitCommonDir)))
	if err := os.Chdir(repoRoot); err != nil {
		fatal("failed to chdir to repo root: %v", err)
	}
	log.Debug("switched to repo root", "path", repoRoot)

	// 1. Check if branch has been merged (git-spice style ancestry check against origin/HEAD)
	isMerged := branch.IsMerged(branchName)
	deleteBranch := false

	if isMerged {
		fmt.Printf("wt: branch %s has been merged\n", branchName)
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

	// 2. Remove worktree (--force: session processes may have dirty files)
	if err := worktree.Remove(wtPath); err != nil {
		fatal("failed to remove worktree: %v", err)
	}
	log.Debug("removed worktree", "path", wtPath)

	// Hook: after-worktree-remove
	if err := mgr.RunHook(&plugin.HookContext{
		HookName:     "after-worktree-remove",
		BranchName:   branchName,
		WorktreePath: wtPath,
		SessionName:  sessionName,
	}); err != nil {
		fatal("%v", err)
	}

	// 3. Delete branch if confirmed
	if deleteBranch {
		// Hook: before-branch-delete — lets plugins clean up (e.g. gs branch untrack)
		if err := mgr.RunHook(&plugin.HookContext{
			HookName:   "before-branch-delete",
			BranchName: branchName,
		}); err != nil {
			fatal("%v", err)
		}

		if err := branch.Delete(branchName); err != nil {
			fatal("failed to delete branch: %v", err)
		}
		fmt.Printf("wt: deleted session, worktree, and branch for %s\n", branchName)
	} else {
		fmt.Printf("wt: deleted session and worktree for %s (kept branch)\n", branchName)
	}

	// 4. Kill tmux session last — terminal stays alive for all output above
	if tmux.CurrentSession(repoName) == sessionName {
		if err := tmux.SwitchToLastOrDetach(repoName); err != nil {
			fatal("failed to switch away from session: %v", err)
		}
	}

	if err := tmux.KillSession(repoName, sessionName); err != nil {
		fatal("failed to kill tmux session: %v", err)
	}
	log.Debug("killed tmux session", "name", sessionName)
}
```

**Step 2: Verify remove.go compiles**

Run: `cd ~/worktrees/wt-improver && go build ./internal/command/ 2>&1 | head -20`
Expected: Still errors from resume.go, list.go

**Step 3: Commit**

```bash
git add internal/command/remove.go
git commit -m "feat: add repo awareness to wt remove command"
```

---

### Task 6: Update resume.go with repo awareness

**Files:**
- Modify: `internal/command/resume.go`

**Step 1: Update RunResume**

Replace the contents of `internal/command/resume.go`:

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

	// Detect repo name
	repoName, err := config.DetectRepoName()
	if err != nil {
		fatal("%v", err)
	}

	sessionName := sanitizeName(branchName)
	dirName := sanitizeName(branchName)
	wtPath := filepath.Join(cfg.WorktreeDir, repoName, dirName)

	log.Debug("resuming session", "branch", branchName, "session", sessionName, "repo", repoName, "path", wtPath)

	if !branch.Exists(branchName) {
		fatal("branch %s does not exist", branchName)
	}

	if !worktree.Exists(wtPath) {
		fatal("worktree %s does not exist", wtPath)
	}

	setupTmuxSession(repoName, sessionName, wtPath, cfg.Windows)

	if err := tmux.AttachOrSwitch(repoName, sessionName); err != nil {
		fatal("failed to attach to tmux session: %v", err)
	}
}
```

**Step 2: Verify resume.go compiles**

Run: `cd ~/worktrees/wt-improver && go build ./internal/command/ 2>&1 | head -20`
Expected: Still errors from list.go

**Step 3: Commit**

```bash
git add internal/command/resume.go
git commit -m "feat: add repo awareness to wt resume command"
```

---

### Task 7: Update list.go with repo-scoped listing and --all flag

**Files:**
- Modify: `internal/command/list.go`

**Step 1: Update RunList and supporting functions**

Replace the contents of `internal/command/list.go`:

```go
package command

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"text/tabwriter"

	"wt/internal/config"
	"wt/internal/tmux"
)

type worktreeEntry struct {
	Repo       string `json:"repo,omitempty"`
	Branch     string `json:"branch"`
	Path       string `json:"path"`
	TmuxActive bool   `json:"tmux_active"`
}

func RunList(args []string) {
	jsonOutput := false
	showAll := false
	for _, arg := range args {
		switch arg {
		case "--json":
			jsonOutput = true
		case "--all":
			showAll = true
		}
	}

	cfg, err := config.Load()
	if err != nil {
		fatal("failed to load config: %v", err)
	}

	var entries []worktreeEntry

	if showAll {
		entries, err = scanAllRepos(cfg.WorktreeDir)
	} else {
		repoName, repoErr := config.DetectRepoName()
		if repoErr != nil {
			fatal("%v", repoErr)
		}
		entries, err = scanRepoWorktrees(cfg.WorktreeDir, repoName)
	}
	if err != nil {
		fatal("failed to scan worktrees: %v", err)
	}

	if jsonOutput {
		printJSON(entries)
	} else if showAll {
		printAllTable(entries)
	} else {
		printTable(entries)
	}
}

func scanRepoWorktrees(baseDir, repoName string) ([]worktreeEntry, error) {
	repoDir := filepath.Join(baseDir, repoName)
	dirEntries, err := os.ReadDir(repoDir)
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
		fullPath := filepath.Join(repoDir, name)
		active := tmux.SessionExists(repoName, name)
		entries = append(entries, worktreeEntry{
			Branch:     name,
			Path:       fullPath,
			TmuxActive: active,
		})
	}
	return entries, nil
}

func scanAllRepos(baseDir string) ([]worktreeEntry, error) {
	repoDirs, err := os.ReadDir(baseDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	var entries []worktreeEntry
	for _, repoDE := range repoDirs {
		if !repoDE.IsDir() {
			continue
		}
		repoName := repoDE.Name()
		repoDir := filepath.Join(baseDir, repoName)

		branchDirs, err := os.ReadDir(repoDir)
		if err != nil {
			continue
		}

		for _, de := range branchDirs {
			if !de.IsDir() {
				continue
			}
			name := de.Name()
			fullPath := filepath.Join(repoDir, name)
			active := tmux.SessionExists(repoName, name)
			entries = append(entries, worktreeEntry{
				Repo:       repoName,
				Branch:     name,
				Path:       fullPath,
				TmuxActive: active,
			})
		}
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

func printAllTable(entries []worktreeEntry) {
	if len(entries) == 0 {
		fmt.Println("No worktrees found.")
		return
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "REPO\tBRANCH\tPATH\tTMUX")
	for _, e := range entries {
		status := "inactive"
		if e.TmuxActive {
			status = "active"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", e.Repo, e.Branch, e.Path, status)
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

**Step 2: Verify the full project compiles**

Run: `cd ~/worktrees/wt-improver && go build ./...`
Expected: PASS — all compilation errors resolved

**Step 3: Run all existing tests**

Run: `cd ~/worktrees/wt-improver && go test ./...`
Expected: PASS

**Step 4: Commit**

```bash
git add internal/command/list.go
git commit -m "feat: add repo awareness to wt list with --all flag"
```

---

### Task 8: Update usage text and README

**Files:**
- Modify: `main.go:51-85` (printUsage function)
- Modify: `README.md` (if it exists and documents commands)

**Step 1: Update printUsage in main.go**

Update the `printUsage` function to mention `--all` and document the repo-namespaced behavior:

```go
func printUsage() {
	fmt.Print(`wt — Git Worktree + Tmux Session Manager

Usage:
  wt add <branch-name> [base-ref]
  wt remove <branch-name>
  wt resume <branch-name>
  wt list [--json] [--all]
  wt plugin install <go-import-path>
  wt plugin install-local <path>
  wt plugin remove <name>
  wt plugin list [--json]

Flags:
  -v         Verbose output (debug logging)

Commands:
  add        Create a branch, worktree, and tmux session
  remove     Remove the tmux session, worktree, and branch
  resume     Resume a tmux session for an existing worktree
  list       List worktrees and their tmux session status
  plugin     Manage plugins (install, remove, list)

Worktrees are organized by repository:
  ~/worktrees/<repo-name>/<branch>/

Each repository gets its own tmux server for session isolation.

Examples:
  wt add feature-login          # branch off HEAD (or config default)
  wt add feature-login main     # branch off main
  wt remove feature-login       # clean up session + worktree
  wt resume feature-login       # resume after reboot
  wt list                       # show worktrees for current repo
  wt list --all                 # show worktrees for all repos
  wt list --json                # JSON output
  wt plugin install github.com/yousef/wt-plugin-gitspice
  wt plugin install-local ../wt-plugin-gitspice
  wt plugin list
`)
}
```

**Step 2: Verify it compiles**

Run: `cd ~/worktrees/wt-improver && go build ./...`
Expected: PASS

**Step 3: Run all tests**

Run: `cd ~/worktrees/wt-improver && go test ./...`
Expected: PASS

**Step 4: Commit**

```bash
git add main.go
git commit -m "docs: update usage text for repo awareness"
```
