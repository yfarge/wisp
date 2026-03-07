# wt-plugin-gitspice Design

**Goal:** A standalone wt plugin that tracks every branch created by `wt` with git-spice, supporting stacking via `--base`.

## Architecture

Sibling project at `~/projects/wt-plugin-gitspice` — a standalone Go module implementing the `wt` gRPC plugin interface.

## Hook Behavior

**`after-worktree-create`:** Runs `gs branch track` inside `WorktreePath`.
- If `BaseRef` is non-empty (user explicitly passed a base): `gs branch track --base <base-ref>`
- If `BaseRef` is empty: `gs branch track`

**All other hooks:** No-op (return nil).

## Why `after-worktree-create`

The create pipeline is: branch → worktree → tmux session. `gs branch track` needs to run inside a git working directory. `after-worktree-create` is the earliest hook where `WorktreePath` is available.

## Project Structure

```
wt-plugin-gitspice/
├── go.mod          (module wt-plugin-gitspice, depends on wt for plugin API)
├── go.sum
└── main.go         (implements WtPlugin, calls plugin.Serve)
```
