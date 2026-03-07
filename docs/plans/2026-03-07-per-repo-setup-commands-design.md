# Per-Repo Setup Commands

## Problem

`setup_commands` in `~/.config/wt/config.toml` are global — they apply identically to every project. Setup commands are inherently project-specific (e.g., `npm install` for Node, `go mod download` for Go), so a global field doesn't make sense.

## Decision

Replace the global `setup_commands` field with per-repo sections in the config, keyed by normalized git remote URL. Remove global `setup_commands` entirely.

## Config Schema

```toml
worktree_dir = "~/worktrees"
default_base_ref = "main"

[[windows]]
name = "editor"
command = "nvim ."

[[windows]]
name = "terminal"
command = ""

[repos."github.com/acme/frontend"]
setup_commands = ["npm install"]

[repos."github.com/acme/api"]
setup_commands = ["go mod download", "cp .env.example .env"]
```

Updated types:

```go
type RepoConfig struct {
    SetupCommands []string `toml:"setup_commands"`
}

type Config struct {
    WorktreeDir    string                `toml:"worktree_dir"`
    DefaultBaseRef string                `toml:"default_base_ref"`
    Windows        []Window              `toml:"windows"`
    Repos          map[string]RepoConfig `toml:"repos"`
}
```

Note: the top-level `SetupCommands` field is removed.

## Remote URL Matching

Keys are normalized remote URLs. Normalization strips protocol, auth, and `.git` suffix:

- `https://github.com/acme/app.git` -> `github.com/acme/app`
- `git@github.com:acme/app.git` -> `github.com/acme/app`
- `ssh://git@github.com/acme/app` -> `github.com/acme/app`

## Resolution Logic

New method `Config.SetupCommandsForRepo(remoteURL string) []string`:

1. Normalize the remote URL
2. Look up in `Repos` map
3. If found, return repo-specific `setup_commands`
4. If not found, return nil (no setup commands run)

## Remote Detection

New function `DetectRemoteURL() (string, error)`:

- Runs `git remote get-url origin` from the current directory (source repo)
- Returns raw URL string
- Returns empty string if no remote configured

## Integration Point

In `create.go`, replace:

```go
for _, setupCmd := range cfg.SetupCommands { ... }
```

With:

```go
remoteURL, _ := config.DetectRemoteURL()
setupCmds := cfg.SetupCommandsForRepo(remoteURL)
for _, setupCmd := range setupCmds { ... }
```

## Edge Cases

- **No remote configured**: No setup commands run.
- **Remote URL doesn't match any repo key**: No setup commands run.
- **Empty `setup_commands = []` in repo config**: No setup commands run.

## Scope

Only `setup_commands` is supported per-repo for now. The `RepoConfig` struct can be extended later if needed.
