# Graceful `wt remove` Implementation Plan

> **For Claude:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task.

**Goal:** Make `wt remove` gracefully handle partial/missing state by checking each resource before acting, logging skips, and only firing hooks when the resource was actually removed.

**Architecture:** Add existence checks for branch, worktree, and tmux session at the top of `RunRemove`. Guard each teardown step and its associated hooks with the corresponding check. No-op with a message if all three are missing.

**Tech Stack:** Go, git CLI, tmux CLI

---

### Task 1: Add existence checks and early return

**Files:**
- Modify: `internal/command/remove.go:48-59`

**Step 1: Add existence checks after line 48 (the debug log)**

Insert the following block after the `log.Debug` call on line 48, before the chdir block:

```go
	// Check what exists before teardown
	branchExists := branch.Exists(branchName)
	wtExists := worktree.Exists(wtPath)
	sessionExists := tmux.SessionExists(sessionName)

	log.Debug("resource state", "branch", branchExists, "worktree", wtExists, "session", sessionExists)

	if !branchExists && !wtExists && !sessionExists {
		fmt.Printf("wt: nothing to remove for %s\n", branchName)
		return
	}
```

**Step 2: Verify it compiles**

Run: `cd ~/worktrees/wt-improver && go build ./...`
Expected: success (no errors)

**Step 3: Commit**

```
git add internal/command/remove.go
git commit -m "feat(remove): add existence checks with early return for missing resources"
```

---

### Task 2: Guard branch merge check and deletion

**Files:**
- Modify: `internal/command/remove.go:61-109` (the branch merge check + delete section)

**Step 1: Wrap the branch merge check and delete in a `branchExists` guard**

Replace the current branch merge check block (lines 61-109) with:

```go
	// 1. Branch merge check + delete
	deleteBranch := false
	if !branchExists {
		fmt.Printf("wt: branch %s not found, skipping\n", branchName)
	} else {
		isMerged := branch.IsMerged(branchName)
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
	}
```

And replace the branch delete block (lines 94-109) with:

```go
	// 3. Delete branch if confirmed
	if deleteBranch {
		if err := mgr.RunHook(&plugin.HookContext{
			HookName:   "before-branch-delete",
			BranchName: branchName,
		}); err != nil {
			fatal("%v", err)
		}

		if err := branch.Delete(branchName); err != nil {
			fatal("failed to delete branch: %v", err)
		}
	}
```

**Step 2: Verify it compiles**

Run: `cd ~/worktrees/wt-improver && go build ./...`
Expected: success

**Step 3: Commit**

```
git add internal/command/remove.go
git commit -m "feat(remove): guard branch operations behind existence check"
```

---

### Task 3: Guard worktree removal and its hook

**Files:**
- Modify: `internal/command/remove.go` (the worktree remove section)

**Step 1: Wrap worktree removal and hook in a `wtExists` guard**

Replace the worktree removal block with:

```go
	// 2. Remove worktree
	if !wtExists {
		fmt.Printf("wt: worktree %s not found, skipping\n", wtPath)
	} else {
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
	}
```

**Step 2: Verify it compiles**

Run: `cd ~/worktrees/wt-improver && go build ./...`
Expected: success

**Step 3: Commit**

```
git add internal/command/remove.go
git commit -m "feat(remove): guard worktree removal behind existence check"
```

---

### Task 4: Guard session kill

**Files:**
- Modify: `internal/command/remove.go` (the tmux session kill section)

**Step 1: Wrap session kill in a `sessionExists` guard**

Replace the session kill block with:

```go
	// 4. Kill tmux session
	if !sessionExists {
		fmt.Printf("wt: session %s not found, skipping\n", sessionName)
	} else {
		if tmux.CurrentSession() == sessionName {
			if err := tmux.SwitchToLastOrDetach(); err != nil {
				fatal("failed to switch away from session: %v", err)
			}
		}

		if err := tmux.KillSession(sessionName); err != nil {
			fatal("failed to kill tmux session: %v", err)
		}
		log.Debug("killed tmux session", "name", sessionName)
	}
```

**Step 2: Verify it compiles**

Run: `cd ~/worktrees/wt-improver && go build ./...`
Expected: success

**Step 3: Commit**

```
git add internal/command/remove.go
git commit -m "feat(remove): guard session kill behind existence check"
```

---

### Task 5: Update summary message

**Files:**
- Modify: `internal/command/remove.go` (end of function)

**Step 1: Replace the old summary messages with a dynamic one**

After the session kill block, at the end of the function, add:

```go
	// Summary
	var removed []string
	if sessionExists {
		removed = append(removed, "session")
	}
	if wtExists {
		removed = append(removed, "worktree")
	}
	if deleteBranch {
		removed = append(removed, "branch")
	}
	if len(removed) > 0 {
		fmt.Printf("wt: deleted %s for %s\n", strings.Join(removed, ", "), branchName)
	}
```

Remove the old `fmt.Printf` summary lines from the branch delete block (the "deleted session, worktree, and branch" / "deleted session and worktree" messages that were in task 2).

**Step 2: Verify it compiles**

Run: `cd ~/worktrees/wt-improver && go build ./...`
Expected: success

**Step 3: Manual smoke test**

Run `wt remove nonexistent-branch` from inside a git repo. Expected output:
```
wt: nothing to remove for nonexistent-branch
```

**Step 4: Commit**

```
git add internal/command/remove.go
git commit -m "feat(remove): add dynamic summary message for partial removals"
```
