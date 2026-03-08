# Graceful `wt remove` Existence Checks

**Date:** 2026-03-07
**Status:** Approved

## Problem

`wt remove <name>` proceeds unconditionally through teardown steps (branch merge
check, worktree removal, branch deletion, session kill). If any resource is
already missing (partial state), some steps fail or behave unexpectedly — e.g.,
`branch.IsMerged` on a nonexistent branch, or prompting the user unnecessarily.

## Design

**Approach:** Check-then-act per resource. Check each resource (branch,
worktree, session) independently at the top of `RunRemove`. Guard each teardown
step with its corresponding existence check. Log skipped resources.

### Changes to `RunRemove` (`internal/command/remove.go`)

1. **Check all three resources up front:**
   ```go
   branchExists  := branch.Exists(branchName)
   wtExists      := worktree.Exists(wtPath)
   sessionExists := tmux.SessionExists(sessionName)
   ```

2. **Full no-op if all missing:** If none of the three exist, print
   `"wt: nothing to remove for <name>"` and return (exit 0).

3. **Branch merge check + delete:** Only if `branchExists`. Otherwise log
   `"wt: branch <name> not found, skipping"`.

4. **Worktree removal:** Only if `wtExists`. Otherwise log
   `"wt: worktree <path> not found, skipping"`.

5. **Session kill:** Only if `sessionExists`. Otherwise log
   `"wt: session <name> not found, skipping"`.

6. **Hooks:** Only fire when the corresponding resource existed and was acted on.
   Plugin authors should not need idempotent hooks — hook names imply the action
   happened (e.g., `after-worktree-remove` means a worktree was just removed).

7. **CWD chdir to repo root:** Stays unconditional (cheap, safe, needed if
   worktree exists).

### Not in scope

- Bullets 1 and 2 from the original request (repo-level session name prefixing,
  targeting sessions by name) are already implemented.
