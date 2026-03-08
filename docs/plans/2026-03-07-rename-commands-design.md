# Rename Commands: create → add, delete → remove

## Problem

The CLI commands `create` and `delete` don't match the desired naming convention. Renaming to `add` and `remove` for brevity and consistency.

## Solution

Rename CLI commands, Go functions, and filenames. Clean break — old names are removed entirely.

### Changes

**File renames:**
- `internal/command/create.go` → `internal/command/add.go`
- `internal/command/delete.go` → `internal/command/remove.go`

**Function renames:**
- `RunCreate` → `RunAdd`
- `RunDelete` → `RunRemove`

**CLI routing (`main.go`):**
- Switch cases and `printUsage()` updated to use `add` and `remove`

**Documentation (`README.md`):**
- All command references updated

### What stays the same

- Plugin hook names (`after-branch-create`, `before-branch-delete`, etc.) — these describe git operations, not CLI commands
- Internal library functions (`branch.Create`, `branch.Delete`, `worktree.Create`, `worktree.Remove`)
- Log messages describing actions (e.g., "creating worktree session")

### Scope

- 4 files modified, 2 files renamed
- No logic changes — purely a naming refactor
