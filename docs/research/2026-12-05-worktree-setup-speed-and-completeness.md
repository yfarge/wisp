# Making worktree setup fast and complete

Researched 2026-12-05 for the ws-next plan, ticket 04. Sources are pnpm, Apple, mise, tmux and tool docs, the worktrunk source (commit `0cf5d8c`), the `ws` source on branch `ws`, and read-only inspection of `~/work/api`, `~/work/web` and the worktrees under `~/worktrees/`. "Measured" means I timed it on this Mac. "Inferred" means I reasoned it from code or docs but didn't run it.

## Summary

The setup hook doesn't take long, but it blocks. Measured from each workspace record's `created_at` to the moment the hook chain wrote its last file, api setup takes 20 to 44 seconds (median 28, 22 workspaces) and web setup takes 13 to 20 seconds. The tmux session doesn't exist until the hook finishes. If the hook fails, `ws add` exits with no session, and `ws resume` never re-runs `after-worktree-create`. Four of the 29 workspace records for api and web have neither `node_modules` nor a cert, which fits that failure path. The cause isn't confirmed.

The biggest win is running setup in a tmux window instead of before the session opens. That cuts the wait from 20 to 44 seconds to zero, and you can watch the setup and see when it fails. It also avoids a mise pitfall: hooks run `pnpm` with the caller's PATH, which may pin a different Node from the branch.

Copy-on-write cloning of `node_modules` only pays off as a single whole-directory `clonefile(2)` call: about 5 seconds for web and 7 to 9 seconds for api. `cp -c -R` took 27 to 35 seconds, which is slower than the `pnpm install` it would replace. pnpm already clones every file from its store on APFS. A cloned tree still needs a `pnpm install` to reconcile it, and I didn't measure how long that takes. pnpm's global virtual store is the other speed lever. pnpm's benchmarks show a 4× gain, but the feature is experimental and has to be set in the repo's tracked `pnpm-workspace.yaml`.

Almost nothing needs copying. The api repo's `.env*` files are tracked, and the web repo has none. What worktrees lack is generated state: certs, which the hook already regenerates, and the web repo's `.husky/_`. Web worktrees don't have `.husky/_`, so their pre-commit hook silently doesn't run. The `mise trust` step is probably redundant now.

## Current state

### How `ws` runs setup today

- `ws add` saves the workspace record, runs `after-worktree-create` synchronously with output streamed to the caller's terminal, then creates the tmux session and attaches (`command/add.go`). Any failing command calls `fatal`: the worktree and record stay, but no session is created. The spec says "Abort operation, no rollback" (`docs/superpowers/specs/2026-03-12-ws-restructure-design.md`).
- `ws resume` re-creates a missing session and fires `before-session-create` and `after-session-create`, but not `after-worktree-create` (`command/resume.go`). So a workspace whose setup failed is never set up again.
- Hooks run as `sh -c <cmd>` with the caller's environment plus `WS_NAME`, `WS_REPO`, `WS_WORKTREE_PATH` and `WS_SESSION_NAME` (`hook/hook.go`). There's no variable for the main checkout's path.
- Windows (`[[windows]]`) are global only. `RepoConfig` holds only `hooks` (`config/config.go`).
- User config, `~/.config/ws/config.toml`:
  - api: `after-worktree-create = ["mise trust", "pnpm install", "pnpm --filter @acme/api run setup:cert"]`
  - web: `after-worktree-create = ["mise trust", "pnpm install", "pnpm setup:cert"]`

### Measured setup time (blocking)

Measured from the workspace record's `created_at` (set before the worktree is created) to the mtime of `localhost-cert.pem`, which the last hook command writes. This includes `git worktree add`, which took under a second.

| Repo | Workspaces | Seconds |
|---|---|---|
| api | 22 | 20, 23, 23, 24, 25, 26, 27, 27, 28, 28, 28, 28, 29, 30, 31, 32, 32, 34, 34, 34, 41, 44 (median 28) |
| web | 2 | 13, 20 |

Four records have no `node_modules` and no cert: one web workspace, two api ones, and one whose worktree is gone. A failed hook would explain this. That's inferred, not confirmed.

### pnpm setup in the two repos

| | api | web |
|---|---|---|
| `packageManager` | `pnpm@12.22.0` on current branches (`pnpm@11.20.0` in the stale main checkout) | `pnpm@12.3.4` |
| Node (mise) | `26.13.1` on current branches (`24.13.0` in the main checkout) | `24.14.1` |
| `nodeLinker` | `isolated` (default) | `isolated` (default) |
| Notable `pnpm-workspace.yaml` settings | `publicHoistPattern` for two framework packages, `verifyDepsBeforeRun: false`, `trustLockfile: true`, `minimumReleaseAge: 0` | `dedupePeers: true`, overrides, one patched dependency |
| `.npmrc` | `@acme` scope on GitHub Packages, `always-auth` | same |
| Root `node_modules` | about 3 GB (`du`), ~200k files, ~8k symlinks | about 2 GB, ~145k files, ~8k symlinks |
| Nested `node_modules` | about 100 directories (workspace packages), each tiny | none |

- All checkouts share one store: `storeDir` in `node_modules/.modules.yaml` is `~/Library/pnpm/store/v11` (37 GB). It sits on the same APFS volume as `~/worktrees` and `~/work`. There's no global pnpm config.
- Files in `node_modules/.pnpm` have a link count of 1, so pnpm imported them by clone, not hardlink. That matches the docs: on macOS, `packageImportMethod: auto` tries "clone, then hardlink, then copy", because "APFS `clonefile` is that platform's cheap primitive" ([pnpm node-modules settings](https://pnpm.io/settings/node-modules)). A warm-store `pnpm install` is already a per-file copy-on-write clone. Its cost is file count and syscalls, not bytes.
- Symlinks inside `node_modules` are all relative. There are none with an absolute target. Workspace links look like `../../../../lib/<package>`. pnpm 12's `.bin` shims resolve their own directory at runtime and contain no absolute paths. But `node_modules/.pnpm-workspace-state-v1.json` does record absolute paths of the worktree it was installed in.
- The api repo uses a remote Turborepo cache (`remoteCache.apiUrl` in `turbo.json`), so there's no local `.turbo` worth copying.

## Technique 1: Run setup in a tmux window (background setup)

### How other tools do it

| Tool | Where setup runs | Blocks the session? | How failure is reported |
|---|---|---|---|
| worktrunk (`wt`) | `pre-start` blocks. `post-start` runs detached in the background. | `pre-*` blocks, and "failure aborts the operation". `post-*` doesn't block. | `post-*` output goes to log files under `.git/wt/logs/{branch}/{source}/{hook}/`, found with `wt config state logs`. `wt` exits 0 even when the background command fails; the failure lands only in `runner.log` (tests `post_start_commands.rs`, `user_hooks.rs`). There's no notification. ([hook docs](https://worktrunk.dev/hook/), [config docs](https://worktrunk.dev/config/)) |
| workmux (tmux) | `post_create` runs "before the tmux window opens, so keep them fast". Pane commands run inside the window. | `post_create` blocks. Pane commands don't: you get "immediate access to the tmux window while installation runs in the background". Its example pane command is `pnpm install`. | It's a normal tmux pane, so you read the output there. The README says nothing about `post_create` failure. ([README](https://github.com/raine/workmux)) |
| git-worktree-runner (`gtr`) | `gtr.hook.postCreate` | Not stated in the README. Hook output goes to stderr. | With `--porcelain`, "If a post-create hook fails, the command exits non-zero and emits no success records." The repo has been archived since 2026-11. ([README](https://github.com/coderabbitai/git-worktree-runner)) |
| Conductor (GUI) | A setup script runs "after Conductor creates a workspace", with `CONDUCTOR_ROOT_PATH` and `CONDUCTOR_PORT`. | **Unverified.** The docs don't say. | **Unverified.** The docs imply that a failing command fails setup (they suggest `\|\| true`) but don't describe the UI. ([scripts](https://www.conductor.build/docs/reference/scripts), [core/scripts](https://www.conductor.build/docs/core/scripts)) |
| Claude Code | No setup runner. The docs say to "ask Claude to install dependencies, or run your project's setup yourself". A `WorktreeCreate` hook replaces creation entirely and must print the path. | n/a | n/a ([worktrees docs](https://code.claude.com/docs/en/worktrees)) |

workmux has the same shape as `ws`, and its README states the trade-off directly: a blocking hook versus a pane you can watch.

### tmux primitives for reporting failure

From `man tmux` (tmux 3.8, the installed version):

- `remain-on-exit [on | off | failed | key | failed-key]`: with `failed`, a pane stays open "only when the program exit status is not zero". The pane can be rerun with `respawn-pane`.
- The `pane-died` hook runs "when the program running in a pane exits, but remain-on-exit is on". `#{pane_dead_status}` holds the exit status. A hook can rename the window (for example, to `setup!`) or send a macOS notification. That ties into the session-status ticket.
- `wait-for <channel>` / `wait-for -S <channel>` lets another window wait until setup finishes, for example to delay a dev server.

### Pitfalls

- **Races.** The `claude` window starts before `node_modules` exists. Claude may run tests or type checks too early. You can live with this (Claude usually installs or waits), or gate commands that need dependencies with `tmux wait-for`.
- **Resume re-fires session hooks.** Putting setup in `after-session-create`, the only per-repo hook that runs after the session exists, re-runs it on every `ws resume` that re-creates the session, for example after a reboot. `pnpm install` is idempotent, but `setup:cert` runs `rm -rf .cert` and regenerates the cert. That's harmless but wasteful. A marker file prevents it.
- **This fixes a mise pitfall (inferred).** Hooks inherit the PATH of the shell that ran `ws add`. With `mise activate zsh`, that PATH points at the caller's directory's tools. The api main checkout pins Node `24.13.0`, while current branches pin `26.13.1`. So `pnpm install` in the hook can run under the wrong Node and build native modules for the wrong ABI. pnpm's side-effects cache key includes "the Node.js major" ([pnpm build settings](https://pnpm.io/settings/build)). A command typed into a new tmux window gets mise's prompt hook in the worktree directory first, so it uses the branch's tools. In a hook, `mise exec -- pnpm install` has the same effect.

### Cost to build into `ws`

| Option | Code | What you get |
|---|---|---|
| A. Config only, today | none | Per-repo `after-session-create = ["tmux new-window -d -t \"$WS_SESSION_NAME:\" -n setup -c \"$WS_WORKTREE_PATH\" 'test -f .ws-setup-done \|\| (pnpm install && pnpm setup:cert && touch .ws-setup-done); echo exit=$?; exec $SHELL'"]`. The session opens straight away and the window shows the result. The marker file would need to be gitignored or kept outside the tree, for example under `.git/`. Failure appears only if you look at the window. |
| B. Per-repo `windows` | ~30 lines | Lets `[repos.X]` add a `setup` window with a command. It's cleaner than A but still has no state. |
| C. A first-class `setup` | ~150–250 lines | A per-repo `setup = [...]` list that runs in a dedicated window with `remain-on-exit failed` and a `pane-died` hook. `setup_status` (running, ok or failed) is stored in the workspace record and shown in `ws list`. `ws setup <name>` re-runs it, and a failed setup can be retried on resume. This is the only option that reports failure without you looking. |

## Technique 2: Copy-on-write clone of `node_modules`

### What the docs say

- `clonefile(2)`: "If src names a directory, the directory hierarchy is cloned as if each item was cloned individually." But it also says: "Cloning directories with these functions is strongly discouraged. Use copyfile(3) to clone directories instead." Source and destination must be on the same filesystem (`EXDEV` otherwise), and the destination must not exist (`EEXIST`). ([clonefile(2)](https://keith.github.io/xcode-man-pages/clonefile.2.html))
- `copyfile(3)` with `COPYFILE_CLONE`: "there is no support for cloning directories: if a directory is provided as the source … this will instead copy the directory". Recursive copying goes file by file (local `man 3 copyfile`).
- `cp -c`: "copy files using clonefile(2)", and it falls back to `copyfile(2)` across filesystems. `-R` doesn't follow symlinks, so pnpm's relative links are kept ([cp(1)](https://keith.github.io/xcode-man-pages/cp.1.html)). Like `copyfile`, it clones one file at a time.
- `golang.org/x/sys/unix` has `Clonefile(src, dst string, flags int) error` for darwin (checked in `x/sys@v0.50.0`, `zsyscall_darwin_arm64.go`). `ws` doesn't depend on `x/sys` yet.

### Measured

These were copies from an existing worktree into the session scratchpad on the same APFS volume. I deleted them afterwards.

| Copy | web `node_modules` (~2 GB, ~145k files) | api root `node_modules` (~3 GB, ~200k files) |
|---|---|---|
| `cp -R` (no clone) | 50.4 s | not run |
| `cp -c -R` (clone per file) | 29.5 s, 26.6 s | 34.9 s |
| `clonefile()` on the whole directory | 5.1 s, 4.9 s | 8.8 s, 7.4 s |
| api's ~100 nested `node_modules` | n/a | 0.09 s in total |

For comparison, the whole current hook takes 13 to 20 seconds for web and about 28 for api. A per-file clone (`cp -c -R`) is slower than the `pnpm install` it would replace. Only the whole-directory `clonefile` is clearly faster. I didn't measure worktrunk's approach, a per-file reflink run in parallel (rayon, `src/copy.rs`). Its docs warn that "copy time scales with file count" ([step docs](https://worktrunk.dev/step/)).

The cloned web tree worked at its new path: `require('react')` resolved inside the clone, and `.bin/tsc` and `.bin/vite` ran.

### Pitfalls

- **A reconcile install is still needed.** `.pnpm-workspace-state-v1.json` records the source worktree's absolute paths, and the new branch's lockfile can differ. Run `pnpm install --frozen-lockfile --offline` (or plain `pnpm install`) after cloning. The web repo keeps pnpm's default `verifyDepsBeforeRun: install`, so its first `pnpm run` would install anyway. The api repo sets `verifyDepsBeforeRun: false`, so a stale tree would be used without warning (inferred). pnpm's benchmarks suggest an install over an existing `node_modules` is fast, but I **didn't measure** the reconcile time, and it decides the net saving.
- **Choosing the source.** Every tool copies from the main checkout by default: worktrunk's default `--from`, Claude Code's `.worktreeinclude` and Conductor's Files to copy. The main checkouts are stale. The api repo's is detached at an August commit on pnpm 11 and Node 24, while branches use pnpm 12 and Node 26. Cloning from there means more reconcile work and native modules built for the wrong Node major. The most recently set-up sibling worktree is a better source.
- **Clone during an install.** Cloning while the source is mid-install copies a half-written tree. worktrunk fixed a bug of this kind ("skips a source file that vanishes mid-copy", CHANGELOG #3744).
- **Apple discourages directory clonefile.** The only fast option goes against Apple's guidance. The man page doesn't say why.
- **Disk.** Clones share blocks until either side writes, so the disk cost is near zero.
- worktrunk and Conductor advise against it. worktrunk calls `node_modules/` "large but mostly static" and suggests a symlink for projects without native deps. Conductor says copying `node_modules` "can make workspace creation slower" and to install from a setup script instead ([Files to copy](https://www.conductor.build/docs/reference/files-to-copy)). Symlinking a shared `node_modules` doesn't suit these repos: worktrees on different lockfiles would corrupt each other (inferred).

### Cost to build into `ws`

- Config only: `cp -c -R "$SRC/node_modules" node_modules && pnpm install --offline` works today but is slower than the status quo.
- In `ws`: a `clone = ["node_modules", "**/node_modules"]` per-repo option that calls `unix.Clonefile` per directory from the newest sibling worktree, about 80 to 120 lines plus the `x/sys` dependency. Worth building only after timing the reconcile install.

## Technique 3: pnpm's global virtual store

- With `virtualStoreType: global` (alias `enableGlobalVirtualStore: true`), "`node_modules` contains only symlinks to a central virtual store" in `<store-path>/links`. Its defaults are `project` and `false` ([node-modules settings](https://pnpm.io/settings/node-modules)). It arrived in v10.12 ([pnpm in 2025](https://pnpm.io/blog/2025/12/29/pnpm-in-2025)). pnpm's git-worktrees guide recommends it: "Subsequent installs in other worktrees are nearly instant because they only create symlinks to the same store" ([git worktrees](https://pnpm.io/git-worktrees)).
- Benchmarks on pnpm 12, 1 GB fixture: "cache + lockfile" takes 2.17 s by default and 519 ms with the global store. "Everything warm" takes 20 ms and 120 ms respectively ([benchmarks](https://pnpm.io/benchmarks), data from 2026-12-04).
- Caveats: it's "currently disabled by default for project installs and marked as experimental"; "some tools may not work with symlinked `node_modules`"; Node ignores `NODE_PATH` for ESM, so pnpm injects an `--import` resolve hook; and TypeScript can fail with `TS2307`, fixed through `packageExtensions` ([global virtual store](https://pnpm.io/global-virtual-store)). Settings that "define the structure of `node_modules`" can be set only in `pnpm-workspace.yaml` ([settings](https://pnpm.io/settings)). This one is probably among them, so the setting would go in a tracked, team-wide file. I haven't verified whether a user-level or CLI override works on pnpm 12. The api repo's `publicHoistPattern` comment about framework packages staying reachable after prod pruning suggests the api repo is sensitive to `node_modules` layout.
- Cost to `ws`: none. It's a repo experiment, best tried in one throwaway worktree with `pnpm install` and the test suite. It's outside `ws`'s scope.

## Technique 4: Copying ignored files

### Conventions

| Tool | Mechanism | Rules |
|---|---|---|
| Claude Code | A `.worktreeinclude` file at the project root, in `.gitignore` syntax. | "Only files that match a pattern and are also gitignored are copied." It applies to `--worktree`, subagent and desktop worktrees, but not when a `WorktreeCreate` hook replaces creation. ([docs](https://code.claude.com/docs/en/worktrees)) |
| Conductor | `.worktreeinclude`, then the "Files to copy" setting, then a default of `.env*`. | Gitignored files only, copied from the main checkout. "If `.worktreeinclude` exists, it wins". ([docs](https://www.conductor.build/docs/reference/files-to-copy)) |
| worktrunk | `wt step copy-ignored` | Copies all gitignored files by default, or with `.worktreeinclude` only files that are "both gitignored and in `.worktreeinclude`". Files are reflinked on APFS. Existing files are skipped unless `--force`. The docs recommend running it as a `post-start` (background) hook. ([docs](https://worktrunk.dev/step/)) |
| git-worktree-runner | `gtr.copy.include` / `exclude` / `includeDirs` in git config or `.gtrconfig` | Glob lists; the example includes `node_modules`. ([README](https://github.com/coderabbitai/git-worktree-runner)) |
| workmux | `files.copy` / `files.symlink` globs | Its example symlinks `node_modules` and `.pnpm-store`. ([README](https://github.com/raine/workmux)) |

`.worktreeinclude` is the closest thing to a shared convention: three tools read it, and all three take gitignore syntax and require the file to be gitignored.

### What the two repos actually need

From `git ls-files --others --ignored --exclude-standard` in each main checkout, compared with the worktrees:

| File | Repo | Needed in a worktree? | Best handling |
|---|---|---|---|
| `.env*` (15 files across the workspace packages) | api | Yes, but they're **tracked**, so every worktree already has them. | Nothing to do. |
| `.cert/localhost-{cert,key}.pem` | api | Yes, for HTTPS dev on the API's dev hostnames. | Already regenerated by `setup:cert` (mkcert). Copying with `cp -c` would also work and skip the mkcert dependency. |
| `.cert/localhost-{cert,key}.pem` | web | Yes: `vite.config.mts` reads them with `fs.readFileSync`, so `vite` fails without them. | Same as above (`pnpm setup:cert`). |
| `.husky/_/` | web | **Yes, and it's missing in every web worktree.** `core.hooksPath` is the relative `.husky/_` in the shared `.git/config`, and git runs hooks relative to the worktree root. So in worktrees the tracked `.husky/pre-commit` never runs. That's inferred from config and git's rules; I didn't test it with a commit. | Add `pnpm setup:precommit-hooks` (`husky`) to web setup. |
| `.husky/_/` | api | No. `core.hooksPath` is absolute (`~/work/api/.husky/_`), so all worktrees use the main checkout's copy. | Nothing to do. |
| A generated queries file | web | Generated. A codegen script touches it and runs the query compiler. | Don't copy; it's branch-specific. |
| Generated ORM client, schema files and build bundles | api | Generated by package scripts and the turbo build with its remote cache. | Don't copy, because they're branch-specific. |
| `.claude/settings.local.json` | both | No. Claude Code saves worktree approvals to the main checkout's `settings.local.json`, and they apply "in every other worktree of the repository" ([docs](https://code.claude.com/docs/en/worktrees)). | Nothing to do. |
| root `tmp/`, `.eslintcache` | both | Personal scratch and a lint cache. | Leave them. |

So these repos need no `.worktreeinclude` today. The completeness gap is the web repo's husky hooks, plus certs whenever setup fails.

### Cost to build into `ws`

- Config only: hooks can already copy, for example `cp -c -R "$(git rev-parse --path-format=absolute --git-common-dir)/../.cert" .cert`. Exporting `WS_MAIN_PATH` to hooks would make this readable, at about 5 lines.
- `.worktreeinclude` support: about 80 to 150 lines. Read the file from the main checkout, list ignored files with `git ls-files --others --ignored --exclude-standard`, match them with a gitignore library, clone each file with `cp -c` or `unix.Clonefile`, and skip existing files. It's worth having for compatibility with Claude Code, Conductor and worktrunk, but these repos don't need it yet.

## Technique 5: Dropping `mise trust`

- The api repo's `mise.toml` has `[hooks]` (`postinstall = 'npx corepack enable'`) and `[settings]`, so it needs trust. "Anything else needs trust, including … `[hooks]`, `[settings]`". With no TTY, an untrusted config fails with "Config files in <path> are not trusted" ([security](https://mise.jdx.dev/security.html)). That's why the hook runs `mise trust`.
- The installed mise (2026.11.6) says: "Trusting a config file in a repository's main checkout also trusts the same path in its git worktrees" (`mise trust --help`). The docs add that it applies when "the repository must list the worktree at its current location". `mise trust --show` reports `~/work/api` and `~/work/web` as trusted. So the `mise trust` hook step is probably redundant. I haven't checked this on a new worktree. Meanwhile `~/.local/state/mise/trusted-configs` holds 233 per-path records.
- Cost: none, since it's config only. To confirm, create one worktree without the step and run `mise trust --show` in it. `trusted_config_paths = ["~/worktrees"]` in the global mise config is the fallback ([security](https://mise.jdx.dev/security.html)).

## Ranking for the `ws` spec

1. **Background setup window** (Technique 1). It removes the 20 to 44 second wait, makes failure visible and fixes the mise pitfall. Option A works today with no code. Option C (`setup_status` in the record and `ws list`, a re-run command, and a `pane-died` hook that notifies) is the one to spec, and it shares plumbing with the session-status work.
2. **Completeness fixes in config:** add `husky` to web setup, drop `mise trust` after verifying, and keep `setup:cert`. These are a few minutes of config.
3. **Speed:** first time a reconcile `pnpm install` over a cloned tree, and separately try `virtualStoreType: global` in a throwaway web worktree. Build `clone` support into `ws` only if the clone plus reconcile clearly beats about 28 seconds for api. Once setup runs in the background, speed matters much less.
4. **`.worktreeinclude` support:** low priority for these repos, since almost nothing needs copying. Build it for compatibility if the spec wants it.

## Sources

- pnpm: [settings](https://pnpm.io/settings), [node-modules settings](https://pnpm.io/settings/node-modules), [build settings](https://pnpm.io/settings/build), [global virtual store](https://pnpm.io/global-virtual-store), [git worktrees](https://pnpm.io/git-worktrees), [benchmarks](https://pnpm.io/benchmarks), [pnpm in 2025](https://pnpm.io/blog/2025/12/29/pnpm-in-2025)
- Apple: [clonefile(2)](https://keith.github.io/xcode-man-pages/clonefile.2.html), [cp(1)](https://keith.github.io/xcode-man-pages/cp.1.html), local `man 3 copyfile`
- mise: [`mise trust`](https://mise.jdx.dev/cli/trust.html), [security / configuration trust](https://mise.jdx.dev/security.html), local `mise trust --help` (2026.11.6)
- tmux: local `man tmux` (3.8): `remain-on-exit`, `pane-died`, `pane_dead_status`, `wait-for`
- worktrunk: [hook](https://worktrunk.dev/hook/), [step](https://worktrunk.dev/step/), [config](https://worktrunk.dev/config/), source at `0cf5d8c` (`src/copy.rs`, `tests/integration_tests/post_start_commands.rs`, `tests/integration_tests/user_hooks.rs`, `CHANGELOG.md`); last push 2026-12-06
- git-worktree-runner: [README](https://github.com/coderabbitai/git-worktree-runner) (archived)
- workmux: [README](https://github.com/raine/workmux)
- Conductor: [scripts](https://www.conductor.build/docs/reference/scripts), [setup](https://www.conductor.build/docs/reference/scripts/setup), [Files to copy](https://www.conductor.build/docs/reference/files-to-copy)
- Claude Code: [worktrees](https://code.claude.com/docs/en/worktrees)
- `ws`: `command/add.go`, `command/resume.go`, `hook/hook.go`, `config/config.go`, `tmux/tmux.go`, the restructure design spec, and `~/.config/ws/config.toml` and `workspaces/*.json`
