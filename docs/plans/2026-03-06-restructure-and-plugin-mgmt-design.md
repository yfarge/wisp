# Project Restructure + Plugin Management Design

## Overview

Restructure the project to follow Go conventions, extract the gitspice plugin to its own repo, and add plugin install/remove/list commands.

## Project Layout

### Current

```
main.go
cmd/
  create.go, delete.go, list.go   # package cmd (library)
  wt-plugin-gitspice/main.go      # package main (binary) — conflict
config/
branch/
worktree/
tmux/
plugin/
```

### New

```
main.go                            # sole binary, go install .
internal/
  command/                         # create.go, delete.go, list.go
  config/                          # TOML config parsing
  branch/                          # git branch operations
  worktree/                        # git worktree operations
  tmux/                            # tmux session/window operations
plugin/                            # public — external plugins import this
```

- `main.go` stays at root. Single binary, `go install .` works.
- Private packages move under `internal/` to signal they're not public API.
- `cmd/` is renamed to `internal/command/` to resolve the naming conflict and follow convention.
- `plugin/` stays at root — it's the public API that external plugin repos import.

### Import Path Changes

- `wt/cmd` → `wt/internal/command`
- `wt/config` → `wt/internal/config`
- `wt/branch` → `wt/internal/branch`
- `wt/worktree` → `wt/internal/worktree`
- `wt/tmux` → `wt/internal/tmux`
- `wt/plugin` → stays `wt/plugin`

## Gitspice Plugin Extraction

The gitspice plugin (`cmd/wt-plugin-gitspice/`) is removed from this repo. It moves to its own Go module (e.g., `github.com/yousef/wt-plugin-gitspice`) that imports `wt/plugin`.

## Plugin Management

Three new subcommands under `wt plugin`:

### `wt plugin install <go-import-path>`

1. Runs `go install <path>@latest`
2. Finds the resulting binary (last segment of the import path)
3. Copies it to `~/.config/wt/plugins/`
4. Records an entry in `~/.config/wt/plugins/.manifest.json`

### `wt plugin remove <name>`

1. Deletes the binary from `~/.config/wt/plugins/`
2. Removes its entry from `.manifest.json`

### `wt plugin list`

1. Reads `.manifest.json`
2. Displays name, source, and version for each installed plugin

### Manifest File

Location: `~/.config/wt/plugins/.manifest.json`

```json
{
  "plugins": [
    {
      "name": "wt-plugin-gitspice",
      "source": "github.com/yousef/wt-plugin-gitspice",
      "version": "v0.1.0",
      "installed_at": "2026-03-06T12:00:00Z"
    }
  ]
}
```

### Runtime Discovery

The plugin manager (`plugin/manager.go`) continues to scan `~/.config/wt/plugins/` for executables at runtime. The manifest is for metadata only — binary presence is the source of truth for whether a plugin is available.

## Build

`go install .` — unchanged from today.
