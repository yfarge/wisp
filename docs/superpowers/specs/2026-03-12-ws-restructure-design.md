# ws: Workspace Orchestrator CLI — Design Spec

## Background

The `wt` CLI was built to create isolated development environments using git worktrees and tmux sessions, enabling parallel Claude sessions on separate branches without conflicts.

The current design tightly couples three resources — git branches, git worktrees, and tmux sessions — via a shared naming convention derived from the branch name. This coupling causes problems: renaming a branch breaks cleanup, commands assume all three are in sync, and the tool mixes concerns across resource types.

## Goal

Restructure the CLI around a **workspace** abstraction. A workspace is a persistent, user-named record that anchors a worktree and a tmux session. The workspace name is the stable identifier — branches can change, tmux sessions can die and be recreated, but the workspace record is the source of truth.

The CLI is renamed from `wt` to `ws`.

### Non-Goals

- Branch management (creation, deletion, tracking) — this is the user's responsibility
- Plugin system — replaced by config-driven hooks
- Rollback on hook failure — users clean up manually via `ws remove`

## Core Data Model

### Workspace Record

Each workspace is a JSON file at `~/.config/ws/workspaces/<name>.json`:

```json
{
  "name": "my-feature",
  "repo": "github.com/acme/app",
  "repo_name": "app",
  "worktree_path": "/Users/you/worktrees/app/my-feature",
  "created_at": "2026-03-12T10:00:00Z"
}
```

- **`name`**: The workspace identifier. Globally unique across all repos.
- **`repo`**: Normalized remote URL. Used for per-repo config lookup. May be empty for repos with no remote configured — per-repo hooks simply won't match.
- **`repo_name`**: The git directory basename (e.g., `app`). Used to derive the tmux session name as `<repo_name>/<workspace_name>`. Stored in the record so that `ws remove`, `ws resume`, and `ws list` can derive the session name without requiring the caller to be inside the git repo.
- **`worktree_path`**: Absolute path to the git worktree on disk.
- **`created_at`**: Timestamp of creation.

### Workspace Name Constraints

Workspace names must be valid as filesystem directory names, JSON filenames, and tmux session name components. Allowed characters: alphanumeric, hyphens (`-`), and underscores (`_`). Names must not be empty. `ws add` validates this and errors with `"invalid workspace name '<name>': must contain only alphanumeric characters, hyphens, and underscores"` if violated.

### Derived State (not stored)

- **Current branch**: `git -C <worktree_path> branch --show-current`
- **Tmux session name**: `<repo-short-name>/<workspace-name>` (e.g., `app/my-feature`)
- **Tmux session active**: `tmux has-session -t <session-name>`

## Configuration

Config file at `~/.config/ws/config.toml`:

```toml
# Where worktrees are created on disk
worktree_dir = "~/worktrees"

# Default base ref for new worktrees (empty = HEAD)
default_base_ref = ""

# Tmux window layout for new and resumed sessions
[[windows]]
name = "editor"
command = "nvim ."

[[windows]]
name = "claude"
command = "claude"

[[windows]]
name = "terminal"
command = ""

# Global hooks (run for all repos)
[hooks]
after-worktree-create = ["git config user.email 'work@me.com'"]

# Per-repo config (keyed by normalized remote URL)
[repos."github.com/acme/app".hooks]
after-worktree-create = ["npm install", "cp .env.example .env"]
```

### Defaults (when no config file exists)

- `worktree_dir`: `~/worktrees`
- `default_base_ref`: `""` (HEAD)
- `windows`: editor (`nvim .`), claude (`claude`), terminal (empty)
- `hooks`: none

### Behaviors

- Per-repo hooks **append** to global hooks (global runs first, then per-repo).
- All 9 hook events are valid keys under both `[hooks]` (global) and `[repos.<url>.hooks]` (per-repo).
- Tilde (`~`) expansion handled on load.
- Unknown config keys produce a warning.

## Commands

### `ws add <name> [base-ref]`

Creates a new workspace.

1. Error if not inside a git repo: `"ws add must be run from within a git repository"`
2. Validate workspace name (alphanumeric, hyphens, underscores only)
3. Error if workspace `<name>` already exists: `"workspace '<name>' already exists, use 'ws resume <name>' to reconnect"`
4. Detect repo from cwd (git common dir + remote URL). Works from within any worktree of the repo.
5. Fire `before-workspace-create` hooks (env vars populated with detected repo info; `WISP_WORKTREE_PATH` set to the target path that will be created)
6. Create git worktree at `<worktree_dir>/<repo-name>/<name>` via `git worktree add <path> -b <name> <base-ref>`. This creates a new branch named `<name>` based on `base-ref` (default: config `default_base_ref`, fallback: HEAD) and checks it out in the worktree. If a branch named `<name>` already exists, use `git worktree add <path> <name>` instead (check out the existing branch). The branch is a side effect of worktree creation, not a managed resource — `ws remove` does not delete it.
7. Write workspace record to `~/.config/ws/workspaces/<name>.json`. This is written early so that if a later step fails, `ws remove` can clean up the partial state.
8. Fire `after-worktree-create` hooks (global then per-repo, cwd = worktree)
9. Fire `before-session-create` hooks
10. Create tmux session `<repo-name>/<name>` with configured windows
11. Fire `after-session-create` hooks
12. Fire `after-workspace-create` hooks
13. Attach/switch to the tmux session

### `ws remove <name>`

Tears down a workspace. No branch cleanup.

1. Read workspace record — error if not found: `"workspace '<name>' not found"`
2. Fire `before-workspace-remove` hooks
3. Tmux session teardown (skip if session doesn't exist):
   a. Fire `before-session-remove` hooks
   b. If user is in the target session: switch to previous session, or detach from tmux if no other session exists
   c. Kill the tmux session
   d. Fire `after-session-remove` hooks
4. Remove the worktree via `git worktree remove --force` (skip if worktree path doesn't exist). The repo root is determined from the worktree path's git common dir stored in the workspace record — no requirement for the user to be in a git repo.
5. Delete the workspace record file
6. Fire `after-workspace-remove` hooks

### `ws resume <name>`

Reconnects to an existing workspace.

1. Read workspace record — error if not found: `"workspace '<name>' not found"`
2. Verify worktree path exists — error if not: `"worktree path for workspace '<name>' no longer exists at <path>"`
3. If tmux session doesn't exist: create it with full window setup (fires `before-session-create` and `after-session-create` hooks)
4. Attach/switch to the tmux session

### `ws list [--json]`

Lists all workspaces across all repos. Works from anywhere — no git repo required. (Unlike `wt list` which defaulted to the current repo, `ws list` always shows everything since workspace records are global.)

1. Read all workspace records from `~/.config/ws/workspaces/`
2. Enrich each with runtime state: current branch (from git), tmux session active (from tmux)
3. Default output: human-readable table
4. `--json`: JSON array output

### `ws help` / `-h` / `--help`

Prints usage text.

## Lifecycle Hooks

### Hook Events

| Hook                     | When it fires                              | Working directory |
|--------------------------|--------------------------------------------|-------------------|
| `before-workspace-create`| Before anything is created                 | caller's cwd      |
| `after-worktree-create`  | After worktree is created, before tmux     | worktree path     |
| `before-session-create`  | Before tmux session is created             | worktree path     |
| `after-session-create`   | After tmux session is created              | worktree path     |
| `after-workspace-create` | After everything is set up                 | worktree path     |
| `before-workspace-remove`| Before teardown begins                     | worktree path     |
| `before-session-remove`  | Before tmux session is killed              | worktree path     |
| `after-session-remove`   | After tmux session is killed               | worktree path     |
| `after-workspace-remove` | After everything is torn down              | caller's cwd      |

### Execution

- Each command runs via `sh -c "<command>"` with the appropriate working directory.
- Commands run sequentially, in order (global first, then per-repo).
- If any command exits non-zero, execution stops and the operation aborts.
- Stdout/stderr are passed through to the user.
- No automatic rollback on failure — the user inspects state and runs `ws remove` to clean up.

### Environment Variables

All hooks receive these environment variables (values are set based on what is known at the time of the hook — all four are populated for every hook since repo detection and path computation happen before any hooks fire):

| Variable           | Value                    |
|--------------------|--------------------------|
| `WISP_NAME`          | Workspace name           |
| `WISP_REPO`          | Normalized repo URL      |
| `WISP_WORKTREE_PATH` | Absolute worktree path   |
| `WISP_SESSION_NAME`  | Tmux session name        |

## Package Architecture

Clean rewrite, flat structure (no `internal/`):

```
ws/
├── main.go                  # Entrypoint, command routing, -v flag
├── command/
│   ├── add.go               # ws add
│   ├── remove.go            # ws remove
│   ├── resume.go            # ws resume
│   └── list.go              # ws list
├── workspace/
│   └── workspace.go         # Workspace record CRUD (Load, Save, Delete, List, Exists)
├── config/
│   ├── config.go            # Parse config.toml, defaults
│   ├── remote.go            # Remote URL detection & normalization
│   └── repo.go              # Repo name detection from git common dir
├── hook/
│   └── hook.go              # Hook resolution (global + per-repo) and execution
├── tmux/
│   └── tmux.go              # Tmux session/window operations
├── worktree/
│   └── worktree.go          # Git worktree create/remove
└── log/
    └── log.go               # Debug logging with -v flag
```

### Dependency Flow

```
command/* → workspace, config, hook, tmux, worktree
hook      → config (to resolve hook commands)
workspace → (standalone, file I/O only)
tmux      → (standalone, shells out to tmux)
worktree  → (standalone, shells out to git)
```

No circular dependencies. Each package has one clear responsibility.

### Carried Over (with cleanup)

- `tmux/`: Session/window management, attach/switch/kill logic.
- `config/remote.go`: Remote URL detection and normalization.
- `config/repo.go`: Repository name detection from git common dir.
- `log/`: Debug logging.

### Removed

- `plugin/` directory (gRPC plugin system).
- `internal/branch/` (no branch management).
- `internal/command/plugin.go` (no plugin commands).
- `internal/command/session.go` (window setup moves into `tmux/`).

## Error Handling

| Scenario | Behavior |
|----------|----------|
| `ws add` outside a git repo | `"ws add must be run from within a git repository"`, exit 1 |
| `ws add` with invalid name | `"invalid workspace name '<name>': must contain only alphanumeric characters, hyphens, and underscores"`, exit 1 |
| `ws add` with existing name | `"workspace '<name>' already exists, use 'ws resume <name>' to reconnect"`, exit 1 |
| `ws remove` / `ws resume` unknown name | `"workspace '<name>' not found"`, exit 1 |
| `ws resume` worktree path missing | `"worktree path for workspace '<name>' no longer exists at <path>"`, exit 1 |
| `ws remove` worktree already gone | Skip worktree removal, continue cleanup |
| `ws remove` tmux session already gone | Skip session teardown, continue cleanup |
| `ws remove` not inside tmux | Skip session switching, kill target session if exists |
| `ws remove` in target session, no other sessions | Detach from tmux, then kill session and clean up |
| Hook command fails (non-zero exit) | Abort operation, no rollback |
