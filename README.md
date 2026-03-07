# wt

Git worktree + tmux session manager. One command to create a branch, worktree, and tmux session with your preferred window layout. One command to tear it all down.

## Install

```bash
go install github.com/youseffarge/wt@latest
```

Or build from source:

```bash
git clone git@github.com:youseffarge/wt.git
cd wt
go install .
```

## Usage

```
wt create <branch-name> [base-ref]    # create branch + worktree + tmux session
wt delete <branch-name>               # tear down session + worktree + branch
wt resume <branch-name>               # reattach to an existing session
wt list [--json]                       # list worktrees and session status
wt plugin install <go-import-path>     # install a plugin
wt plugin install-local <path>         # install a plugin from local source
wt plugin remove <name>                # remove a plugin
wt plugin list [--json]                # list installed plugins
```

Pass `-v` for debug logging.

## How it works

**Create** (`wt create feature-login main`):
1. Creates git branch `feature-login` from `main`
2. Creates git worktree at `~/worktrees/feature-login`
3. Runs setup commands (e.g., `npm install`)
4. Creates a tmux session with configured windows (editor, claude, terminal)
5. Attaches to the session

**Delete** (`wt delete feature-login`):
1. Checks if the branch has been merged into `origin/HEAD` (ancestry check, similar to [git-spice](https://github.com/abhinav/git-spice))
2. If merged, deletes automatically. If unmerged, prompts for confirmation.
3. Removes the worktree
4. Deletes the branch
5. Kills the tmux session

**Resume** (`wt resume feature-login`):
1. Verifies branch and worktree exist
2. Creates the tmux session if it doesn't exist (e.g., after a reboot)
3. Attaches to the session

## Configuration

Config lives at `~/.config/wt/config.toml`:

```toml
worktree_dir = "~/worktrees"
default_base_ref = "main"

[[windows]]
name = "editor"
command = "nvim ."

[[windows]]
name = "claude"
command = "claude"

[[windows]]
name = "terminal"
command = ""

[repos."github.com/acme/frontend"]
setup_commands = ["npm install"]

[repos."github.com/acme/api"]
setup_commands = ["go mod download", "cp .env.example .env"]
```

All fields are optional. Defaults: worktrees in `~/worktrees`, three windows (editor, claude, terminal). Setup commands are configured per-repo, keyed by normalized git remote URL (protocol and `.git` suffix stripped).

## Plugins

Plugins are Go binaries that communicate over gRPC. They receive lifecycle hooks during create and delete operations.

### Available hooks

| Hook | Fired during | Context |
|------|-------------|---------|
| `after-branch-create` | create | branch name, base ref |
| `after-worktree-create` | create | branch, base ref, worktree path |
| `after-session-create` | create | branch, base ref, worktree path, session name |
| `after-worktree-remove` | delete | branch, worktree path, session name |
| `before-branch-delete` | delete | branch name |

### Writing a plugin

A plugin implements the `WtPlugin` interface and calls `plugin.Serve`:

```go
package main

import (
    "context"
    "wt/plugin"
)

type myPlugin struct{}

func (p *myPlugin) Hook(ctx context.Context, hookCtx *plugin.HookContext) error {
    switch hookCtx.HookName {
    case "after-worktree-create":
        // do something
    }
    return nil
}

func main() {
    plugin.Serve(&myPlugin{})
}
```

### Example: git-spice integration

The [wt-plugin-gitspice](https://github.com/youseffarge/wt-plugin-gitspice) plugin runs `gs branch track` on worktree creation and `gs branch untrack` before branch deletion.

```bash
wt plugin install-local ../wt-plugin-gitspice
```

## Requirements

- Go 1.25+
- git
- tmux
