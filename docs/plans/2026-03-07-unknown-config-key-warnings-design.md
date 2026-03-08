# Unknown Config Key Warnings

## Problem

The config file at `~/.config/wt/config.toml` silently ignores unknown keys. A top-level `setup_commands` field (which isn't part of the `Config` struct) causes no warning, leading users to believe setup commands are configured when they're actually being discarded by the TOML parser.

## Solution

Detect and warn about unknown config keys after TOML decoding using `toml.MetaData.Undecoded()`.

### Behavior

- After decoding `config.toml`, iterate over `meta.Undecoded()` keys
- Print a warning to stderr for each: `wt: warning: unknown config key "setup_commands"`
- Do not error — warnings only, so the tool still works
- No changes to the `Config` struct or `SetupCommandsForRepo` logic

### Config migration

Move setup commands from top-level into per-repo sections:

```toml
# Before (broken — silently ignored)
setup_commands = ["mise trust", "yarn install"]

# After (correct — per-repo)
[repos."github.com/acme/backend"]
setup_commands = ["mise trust", "yarn install"]
```

Repos without a `[repos."..."]` section run no setup commands.

### Scope

- ~10 lines changed in `internal/config/config.go`
- Capture `toml.MetaData` from `toml.DecodeFile` (currently discarded as `_`)
- Iterate `meta.Undecoded()` and print warnings to stderr
- Add test coverage for the warning behavior
- Update user's config file
