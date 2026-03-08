# Rename Commands Implementation Plan

> **For Claude:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task.

**Goal:** Rename CLI commands `create` → `add` and `delete` → `remove`, including function names, filenames, and documentation.

**Architecture:** Pure mechanical rename — no logic changes. File renames via `git mv` to preserve history. Plugin hook names and internal library functions stay unchanged.

**Tech Stack:** Go

---

### Task 1: Rename create.go → add.go and update function

**Files:**
- Rename: `internal/command/create.go` → `internal/command/add.go`

**Step 1: Rename the file with git**

```bash
git mv internal/command/create.go internal/command/add.go
```

**Step 2: Rename the function and update usage string**

In `internal/command/add.go`, make two changes:

1. Line 18: Rename `func RunCreate(args []string)` → `func RunAdd(args []string)`
2. Line 20: Change the usage string from `"usage: wt create <branch-name> [base-ref]"` → `"usage: wt add <branch-name> [base-ref]"`

No other changes in this file. All comments, log messages, hook names, and library calls stay as-is.

**Step 3: Verify it compiles (expect failure)**

Run: `go build ./...`
Expected: FAIL — `main.go` still references `command.RunCreate`

**Step 4: Commit the rename**

```bash
git add internal/command/add.go
git commit -m "refactor: rename create.go to add.go, RunCreate to RunAdd"
```

---

### Task 2: Rename delete.go → remove.go and update function

**Files:**
- Rename: `internal/command/delete.go` → `internal/command/remove.go`

**Step 1: Rename the file with git**

```bash
git mv internal/command/delete.go internal/command/remove.go
```

**Step 2: Rename the function and update usage string**

In `internal/command/remove.go`, make two changes:

1. Line 18: Rename `func RunDelete(args []string)` → `func RunRemove(args []string)`
2. Line 20: Change the usage string from `"usage: wt delete <branch-name>"` → `"usage: wt remove <branch-name>"`

No other changes in this file.

**Step 3: Verify it compiles (expect failure)**

Run: `go build ./...`
Expected: FAIL — `main.go` still references `command.RunDelete`

**Step 4: Commit the rename**

```bash
git add internal/command/remove.go
git commit -m "refactor: rename delete.go to remove.go, RunDelete to RunRemove"
```

---

### Task 3: Update main.go CLI routing and help text

**Files:**
- Modify: `main.go:31-48` (switch cases) and `main.go:51-85` (printUsage)

**Step 1: Update the switch cases**

In `main.go`, change lines 32-35 from:

```go
case "create":
    command.RunCreate(filtered[1:])
case "delete":
    command.RunDelete(filtered[1:])
```

to:

```go
case "add":
    command.RunAdd(filtered[1:])
case "remove":
    command.RunRemove(filtered[1:])
```

**Step 2: Update printUsage()**

Replace the entire `printUsage` function body with:

```go
func printUsage() {
	fmt.Print(`wt — Git Worktree + Tmux Session Manager

Usage:
  wt add <branch-name> [base-ref]
  wt remove <branch-name>
  wt resume <branch-name>
  wt list [--json]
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

Examples:
  wt add feature-login          # branch off HEAD (or config default)
  wt add feature-login main     # branch off main
  wt remove feature-login       # clean up session + worktree
  wt resume feature-login       # resume after reboot
  wt list                       # show all worktrees
  wt list --json                # JSON output
  wt plugin install github.com/yousef/wt-plugin-gitspice
  wt plugin install-local ../wt-plugin-gitspice
  wt plugin list
`)
}
```

**Step 3: Verify it compiles**

Run: `go build ./...`
Expected: PASS — all references now consistent.

**Step 4: Commit**

```bash
git add main.go
git commit -m "refactor: update CLI routing and help text for add/remove commands"
```

---

### Task 4: Update README.md

**Files:**
- Modify: `README.md`

**Step 1: Update all CLI command references**

Make these specific changes in `README.md`:

- Line 22: `wt create <branch-name> [base-ref]` → `wt add <branch-name> [base-ref]`
- Line 22 comment: `# create branch + worktree + tmux session` → `# add branch + worktree + tmux session`
- Line 23: `wt delete <branch-name>` → `wt remove <branch-name>`
- Line 36: `**Create** (\`wt create feature-login main\`):` → `**Add** (\`wt add feature-login main\`):`
- Line 43: `**Delete** (\`wt delete feature-login\`):` → `**Remove** (\`wt remove feature-login\`):`
- Line 86: `during create and delete operations` → `during add and remove operations`
- Line 92: `| \`after-branch-create\` | create |` → `| \`after-branch-create\` | add |`
- Line 93: `| \`after-worktree-create\` | create |` → `| \`after-worktree-create\` | add |`
- Line 94: `| \`after-session-create\` | create |` → `| \`after-session-create\` | add |`
- Line 95: `| \`after-worktree-remove\` | delete |` → `| \`after-worktree-remove\` | remove |`
- Line 96: `| \`before-branch-delete\` | delete |` → `| \`before-branch-delete\` | remove |`

Do NOT change the hook names themselves (e.g., `after-branch-create` stays as-is — only the "Fired during" column changes).

**Step 2: Verify the build still works**

Run: `go build ./...`
Expected: PASS (README changes don't affect compilation, but good to confirm nothing else broke).

**Step 3: Commit**

```bash
git add README.md
git commit -m "docs: update README for add/remove command names"
```

---

### Task 5: Final verification

**Step 1: Run the full test suite**

Run: `go test ./... -v`
Expected: All tests pass.

**Step 2: Quick smoke test**

Run: `go run . --help`
Expected: Help text shows `wt add` and `wt remove`, no references to `create` or `delete` as commands.

**Step 3: Verify old commands are rejected**

Run: `go run . create 2>&1; echo "exit: $?"`
Expected: `unknown command: create` and exit code 1.

Run: `go run . delete 2>&1; echo "exit: $?"`
Expected: `unknown command: delete` and exit code 1.
