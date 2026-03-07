# wt plugin install-local Design

**Goal:** Add `wt plugin install-local <path>` to build and install plugins from local Go project directories.

## Behavior

`wt plugin install-local <path>`:

1. Resolves `<path>` to an absolute path
2. Derives binary name from directory name, stripping `wt-plugin-` prefix (e.g. `wt-plugin-gitspice` → `gitspice`)
3. Runs `go build -o <tmpdir>/<name> .` in the source directory
4. Copies binary to `~/.config/wt/plugins/<name>`
5. Adds manifest entry with source set to the absolute local path, version `"local"`

## Example

```
wt plugin install-local ../wt-plugin-gitspice
# → wt: installing from ~/projects/wt-plugin-gitspice...
# → wt: installed gitspice
```

## Changes

- `internal/command/plugin.go`: Add `install-local` case in `RunPlugin` switch, add `runPluginInstallLocal` function
- `internal/command/plugin.go`: Update `printPluginUsage`
- `main.go`: Update `printUsage` to include `install-local`
