# git-spice Integration Design

**Goal:** Optionally track branches created by `wt` with git-spice, so they participate in stacking, restacking, and PR submission workflows.

## Config

Add a `git_spice` boolean to `~/.config/wt/config.toml`:

```toml
git_spice = true  # default: false
```

## Behavior

### When `git_spice = true`

After `git branch` succeeds, run:

```
gs branch track <branch-name> --base <base-ref>
```

- `wt create feature-x main` → track with `--base main`
- `wt create feature-y feature-x` → track with `--base feature-x`
- If no base-ref provided and `default_base_ref` is set in config, use that as `--base`
- If no base-ref at all, omit `--base` and let git-spice guess

### When `git_spice = false` (default)

No change from current behavior.

### `wt delete`

No changes. git-spice branch lifecycle is managed separately by the user.

## Files Affected

- `config/config.go` — add `GitSpice bool` field with `toml:"git_spice"`, default `false`
- `cmd/create.go` — after `branch.Create()`, conditionally run `gs branch track`
