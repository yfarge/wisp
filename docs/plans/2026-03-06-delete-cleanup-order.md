# Fix `wt delete` Cleanup Order

> **For Claude:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task.

**Goal:** Fix `wt delete` so the branch deletion prompt is visible and branch cleanup works when running from inside the target tmux session.

**Architecture:** Move tmux session switch+kill to the very end of the delete flow so the terminal stays alive for prompts, errors, and result messages. Add `--force` to `git worktree remove` since tmux processes may still be running when the worktree is removed. Eliminate redundant second `IsMerged` check by storing the result.

**Tech Stack:** Go 1.25, existing wt packages.

**Note:** This project has no git repo. Skip all git commit steps.

**Context — Three compounding bugs:**

1. `IsMerged` checks against worktree HEAD (= branch itself) → always true → prompt skipped. **Already fixed** by chdir to main repo root at `delete.go:49-59`.
2. After `worktree.Remove`, CWD is deleted → git commands fail. **Already fixed** by same chdir.
3. After `KillSession`, terminal is dead → prompt, errors, and result messages are invisible. **Not yet fixed** — this plan fixes it.

Additionally, `worktree.Remove` uses `git worktree remove` without `--force`. In the new order (session alive during removal), active tmux processes may have modified files, causing the remove to fail.

---

### Task 1: Add `--force` to `worktree.Remove`

**Files:**
- Modify: `internal/worktree/worktree.go:29`

**Why:** In the new cleanup order, the tmux session is still alive when we remove the worktree. Processes in other panes may have modified or created files. Without `--force`, `git worktree remove` refuses to delete a dirty worktree.

**Step 1: Update the Remove function**

In `internal/worktree/worktree.go`, change:
```go
	cmd := exec.Command("git", "worktree", "remove", path)
```
To:
```go
	cmd := exec.Command("git", "worktree", "remove", "--force", path)
```

**Step 2: Verify it compiles**

Run: `cd ~/projects/wt && go build -o wt .`
Expected: No errors.

---

### Task 2: Reorder delete cleanup — kill session last

**Files:**
- Modify: `internal/command/delete.go`

**Why:** When `wt delete` is run from inside the target session, killing the session destroys the terminal. All subsequent output (prompts, errors, result messages) goes to a dead PTY and is invisible. By moving session switch+kill to the very end, the terminal stays alive for all user-facing I/O.

**Step 1: Replace the entire `RunDelete` function body after the prompt block**

The prompt block (lines 61-74) is already correctly positioned before teardown. Replace everything from line 76 (`// If we're inside the target session`) through line 138 (end of function, before closing `}`) with the new cleanup order:

```go
	// Hook: before-session-kill (worktree still exists for plugin access)
	if err := mgr.RunHook(&plugin.HookContext{
		HookName:     "before-session-kill",
		BranchName:   branchName,
		WorktreePath: wtPath,
		SessionName:  sessionName,
	}); err != nil {
		fatal("%v", err)
	}

	// Remove worktree (before session kill — --force handles active processes)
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

	if deleteBranch {
		// Hook: before-branch-delete — lets plugins clean up (e.g. gs branch untrack)
		if err := mgr.RunHook(&plugin.HookContext{
			HookName:   "before-branch-delete",
			BranchName: branchName,
		}); err != nil {
			fatal("%v", err)
		}

		if isMerged {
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

	// Kill tmux session last — terminal stays alive for all output above
	if tmux.CurrentSession() == sessionName {
		if err := tmux.SwitchToLastOrDetach(); err != nil {
			fatal("failed to switch away from session: %v", err)
		}
	}

	if err := tmux.KillSession(sessionName); err != nil {
		fatal("failed to kill tmux session: %v", err)
	}

	log.Debug("killed tmux session", "name", sessionName)
```

**Step 2: Store merge status in a variable to avoid redundant IsMerged call**

In the prompt block, change:
```go
	// Determine if branch should be deleted (prompt while terminal is still alive)
	deleteBranch := false
	if branch.IsMerged(branchName, cfg.DefaultBaseRef) {
		log.Debug("branch is merged", "name", branchName)
		deleteBranch = true
	} else {
```

To:
```go
	// Determine if branch should be deleted (prompt while terminal is still alive)
	isMerged := branch.IsMerged(branchName, cfg.DefaultBaseRef)
	deleteBranch := false
	if isMerged {
		log.Debug("branch is merged", "name", branchName)
		deleteBranch = true
	} else {
```

This provides the `isMerged` variable used in the branch deletion block (replacing the second `branch.IsMerged` call).

**Step 3: Verify it compiles**

Run: `cd ~/projects/wt && go build -o wt .`
Expected: No errors.

---

### Task 3: Build, install, and verify

**Step 1: Build**

Run: `cd ~/projects/wt && go build -o wt .`
Expected: No errors.

**Step 2: Install**

Run: `go install . && cp $(go env GOPATH)/bin/wt ~/.local/bin/wt`
Expected: No errors.

**Step 3: Verify installed binary matches**

Run: `md5 $(which wt) && md5 ~/projects/wt/wt`
Expected: Hashes match.

**Step 4: Test help**

Run: `wt help`
Expected: Shows all commands including resume, delete description says "session, worktree, and branch".

**Step 5: Test verbose**

Run: `wt -v help`
Expected: Prints usage without errors.
