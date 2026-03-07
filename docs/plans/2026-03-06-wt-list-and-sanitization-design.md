# wt list + Branch Name Sanitization Design

## Overview

Two changes: add a `wt list` command to show active worktrees and their tmux session state, and fix branch name sanitization so prefixed branch names (e.g., `yousef/feature-login`) produce flat directory and session names.

## Branch Name Sanitization

A shared `sanitizeName(branch string) string` function that:

1. Strips everything up to and including the first `/` (`yousef/feature/v2.0` → `feature/v2.0`)
2. Replaces remaining `/` with `-` (`feature/v2.0` → `feature-v2.0`)
3. Replaces `.` with `_` (`feature-v2.0` → `feature-v2_0`)

Used for both the worktree directory name and tmux session name. Replaces the current `sanitizeSessionName` in `cmd/create.go`. Also used in `cmd/delete.go` and `cmd/list.go`.

Branches without a `/` prefix are used as-is (after `.` → `_` replacement).

## `wt list`

### Data source

Scans the configured `worktree_dir` for subdirectories. For each subdirectory, checks if a tmux session with that name exists via `tmux.SessionExists`.

No persistent state file — truth comes from filesystem + tmux.

### Output

Default — human-readable table:

```
BRANCH          PATH                              TMUX
feature-login   ~/worktrees/feature-login         active
feature-signup  ~/worktrees/feature-signup         inactive
```

With `--json` flag — JSON array:

```json
[
  {"branch": "feature-login", "path": "/Users/yousef/worktrees/feature-login", "tmux_active": true},
  {"branch": "feature-signup", "path": "/Users/yousef/worktrees/feature-signup", "tmux_active": false}
]
```

### Where it lives

- `cmd/list.go` — orchestration and output formatting
- Reuses `tmux.SessionExists` from existing tmux package
- No new domain package needed

## Changes to Existing Code

- `cmd/create.go`: Replace `sanitizeSessionName` with `sanitizeName`, use it for both `wtPath` directory component and `sessionName`
- `cmd/delete.go`: Use `sanitizeName` for both `wtPath` directory component and `sessionName`
- `main.go`: Add `list` command dispatch and update usage text
