# Plugin Lifecycle Hooks Design

**Goal:** Replace hardcoded integrations (git-spice) with a discoverable plugin system using HashiCorp go-plugin and gRPC, allowing third-party binaries to hook into the wt create/delete lifecycle.

## Architecture

A `plugin` package defines the gRPC interface and host/client wiring using HashiCorp go-plugin. Each plugin is a standalone binary that implements a `Plugin` gRPC service with a single method: `Hook(name, context)`. At startup, `wt` scans `~/.config/wt/plugins/` for executables matching `wt-plugin-*`, starts each one via go-plugin, and holds the gRPC clients. The create/delete commands call each plugin at the appropriate lifecycle points. If any plugin returns an error, `wt` fatals.

## Lifecycle Hooks

| Hook | When | Context Fields |
|------|------|---------------|
| `after-branch-create` | After `branch.Create()` | branchName, baseRef |
| `after-worktree-create` | After `worktree.Create()` | branchName, baseRef, worktreePath |
| `after-session-create` | After tmux session + windows set up | branchName, baseRef, worktreePath, sessionName |
| `before-session-kill` | Before `tmux.KillSession()` | branchName, worktreePath, sessionName |
| `after-worktree-remove` | After `worktree.Remove()` | branchName, worktreePath, sessionName |

All plugins receive all hooks. A plugin that doesn't care about a hook returns nil.

### Protobuf Definition

```protobuf
syntax = "proto3";
package plugin;
option go_package = "wt/plugin/proto";

message HookRequest {
  string hook_name = 1;
  string branch_name = 2;
  string base_ref = 3;
  string worktree_path = 4;
  string session_name = 5;
}

message HookResponse {}

service WtPlugin {
  rpc Hook(HookRequest) returns (HookResponse);
}
```

Error is communicated via gRPC status.

## Plugin Discovery & Execution

**Discovery:** On startup, `wt` scans `~/.config/wt/plugins/` for executable files matching `wt-plugin-*`. Each match gets started as a go-plugin subprocess with gRPC transport.

**Execution:** At each hook point, the manager iterates all plugins and calls `Hook(request)`. If any plugin errors, `wt` fatals immediately.

**Ordering:** Plugins execute in lexicographic order of their filename. Deterministic, user controls order by naming.

**Cleanup:** Plugin subprocesses are cleaned up when `wt` exits (go-plugin handles this).

## Package Structure

```
plugin/
  plugin.go         — Plugin interface, gRPC service definition, go-plugin handshake config
  manager.go        — Discovery (scan dir), start subprocesses, dispatch hooks, cleanup
  proto/
    plugin.proto     — Protobuf definition
    plugin.pb.go     — Generated
    plugin_grpc.pb.go — Generated

cmd/
  create.go          — Remove git-spice block, add manager.RunHook() calls at 3 hook points
  delete.go          — Add manager.RunHook() calls at 2 hook points

config/config.go     — Remove GitSpice field (replaced by plugin)

cmd/gitspice/
  main.go            — wt-plugin-gitspice binary, implements Hook gRPC service
```

## Migration

- The hardcoded `if cfg.GitSpice` block in `cmd/create.go` is removed
- The `GitSpice bool` field in `config/config.go` is removed
- The `git_spice = true` line in user's config.toml becomes unused (no breakage, TOML ignores unknown keys)
- `wt-plugin-gitspice` binary replaces the hardcoded integration
- `setup_commands` stays as-is — different concern (per-worktree shell setup)
