# Repo Awareness Design

## Problem

The `wt` CLI uses a flat, global namespace for worktrees and tmux sessions. Both are keyed solely by the sanitized branch name. When the same branch name (e.g. `test`) is used across two different repositories, the second `wt add` silently reuses the first repo's worktree and session instead of creating a new one.

## Decision Summary

| Decision | Choice |
|---|---|
| Directory layout | Nested: `~/worktrees/<repo>/<branch>` |
| Repo name source | Basename of git root directory |
| Tmux grouping | Separate tmux servers per repo via `-L` flag |
| Session naming | Unchanged — just `<sanitizedBranch>` (isolation via server) |
| `wt list` scope | Current repo by default, `--all` for everything |
| Migration | Clean break — old flat worktrees ignored |

## Architecture

### Repo Name Detection

New function in `internal/config` (or a new `internal/repo` package):

```go
func DetectRepoName() (string, error) {
    // Runs: git rev-parse --show-toplevel
    // Returns: filepath.Base(result), e.g. "my-app"
}
```

Called early in every command (`add`, `remove`, `resume`, `list`).

### Directory Layout

Before:
```
~/worktrees/
  test/
  feature-login/
```

After:
```
~/worktrees/
  my-app/
    test/
    feature-login/
  other-app/
    test/
    fix-bug/
```

Worktree path changes from:
```go
filepath.Join(cfg.WorktreeDir, dirName)
```
to:
```go
filepath.Join(cfg.WorktreeDir, repoName, dirName)
```

The `<worktreeDir>/<repoName>/` directory is auto-created if it doesn't exist.

### Tmux Server Per Repo

Instead of namespacing session names, each repo gets its own tmux server via the `-L` socket flag. This provides complete isolation.

All functions in `internal/tmux/tmux.go` gain a `server` parameter. Every `exec.Command("tmux", ...)` becomes `exec.Command("tmux", "-L", server, ...)`.

Example:
```
tmux -L my-app new-session -d -s test -c ~/worktrees/my-app/test
tmux -L my-app has-session -t test
tmux -L other-app new-session -d -s test -c ~/worktrees/other-app/test
```

Session names remain simple (`test`, `feature-login`). No slash or prefix needed.

### Command Changes

**`wt add <branch>`:**
1. Call `DetectRepoName()`
2. Build worktree path: `<worktreeDir>/<repoName>/<sanitizedBranch>`
3. Pass `repoName` as tmux server name to all tmux operations

**`wt remove <branch>`:**
1. Call `DetectRepoName()`
2. Use repo-namespaced path and server-scoped tmux session for teardown

**`wt resume <branch>`:**
1. Call `DetectRepoName()`
2. Use repo-namespaced path and server-scoped tmux session

**`wt list` (default):**
1. Call `DetectRepoName()`
2. Scan `<worktreeDir>/<repoName>/` only
3. Query tmux server `-L repoName` for session status

**`wt list --all`:**
1. Iterate all subdirectories of `<worktreeDir>/`
2. Each subdirectory is a repo name
3. Query each repo's tmux server for session status
4. Display with a REPO column

### Migration

Clean break. New worktrees go to `~/worktrees/<repo>/<branch>`. Existing flat worktrees in `~/worktrees/<branch>` are left as-is and are not visible to the new `wt list`. Users clean them up manually.

## Testing

- Unit test `DetectRepoName()` (mock git output)
- Unit test namespaced path construction
- Verify tmux `-L` server flag works with all existing tmux operations (session create, has-session, kill-session, switch-client, attach-session, window operations)
- Integration: `wt add test` in two different repos produces separate worktrees and sessions
