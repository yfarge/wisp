# Which terminal worktree managers fit

Researched 2026-12-05 for the ws next map, ticket 01. Sources are each project's GitHub repo: README, docs in the repo, and `gh api` metadata (stars, license, last commit, commits since 2026-09-05) pulled on 2026-12-05. GitHub timestamps are UTC, so a few read 2026-12-06. Claims are from documentation, not from running the tools. Anything inferred or unverified is marked.

The bar comes from the map: it runs in the terminal, it's open source, it has per-repo setup hooks, it runs on macOS, and it matches tmux on persistence, named windows with their own commands, and fast switching. Adoption also needs both pains (session status and setup) covered by config alone, plus commits in the last three months, meaning since 2026-09-05.

## Summary

Only **workmux** meets every hard requirement natively. It's a tmux-first tool: in session mode each worktree gets its own tmux session with named windows, each running its own command. It also covers the session status pain by config alone, with *working*, *waiting* and *done* shown in tmux window names, a sidebar, a dashboard and `workmux list`, plus native desktop notifications. Status comes from Claude Code hooks, and omp is supported. On setup it covers copying ignored files, symlinking shared directories, and running setup in a pane you can watch. It has no copy-on-write copying, and ports and databases need scripts. Its per-repo config is a `.workmux.yaml` in the repo, not a table in the user's global config keyed by remote URL as in `ws`.

**Worktrunk** has the strongest setup features of any tool here. `wt step copy-ignored` reflinks files on APFS, the `hash_port` filter gives each branch a stable port, there's a documented database-per-worktree recipe, and `[projects."github.com/…"]` user config is keyed by remote the way `ws` is. But its tmux support is a hand-written hook recipe, its agent marker merges *needs you* and *idle* into one icon, and it has no notifications.

**lazyworktree** is the third tool close to qualifying. Its tmux and zellij sessions have named windows with commands, `.wt` hooks run on create and remove, and an agent pane is fed by Claude Code hooks. Status shows only inside its TUI, and no notifications were found.

All the others fail a hard requirement or the activity bar: gwq, wtp, branchlet, git-worktree-runner, git-wt, gwm, forestui and rabi.

## Hard requirements by tool

Everything listed is open source, terminal-based and documented to install on macOS. Activity counts commits on the default branch since 2026-09-05.

| Tool | License · language | Last commit · commits since 2026-09-05 · stars | Per-repo setup hooks | Survives closing the terminal | Named windows with their own commands | Switching | Meets all hard requirements |
|---|---|---|---|---|---|---|---|
| **workmux** ([raine/workmux](https://github.com/raine/workmux)) | MIT · Rust | 2026-12-01 · 354 · 3,120 | Yes: `post_create`, `pre_merge` and `pre_remove` in `.workmux.yaml` | Yes, it runs on tmux. Zellij, WezTerm, kitty and Rex backends are experimental. `workmux resurrect` reopens agents after a tmux crash | Yes. `mode: session` plus `windows: [{name, panes: [{command}]}]` | tmux switch. `last-agent`, `last-done`, a sidebar and a dashboard | **Yes** |
| **Worktrunk** ([max-sixty/worktrunk](https://github.com/max-sixty/worktrunk)) | MIT or Apache-2.0 · Rust | 2026-12-06 · 717 · 12,952 | Yes: 10 hook types in `.config/wt.toml` or `[projects."<remote>"]` in user config | Only through a hand-written `pre-start` hook that runs `tmux new-session` (docs recipe) | Only through the same recipe, scripted with `send-keys` | `wt switch` changes the directory. The tmux recipe uses `-x tmux -- attach` | Partly: tmux is DIY |
| **lazyworktree** ([chmouel/lazyworktree](https://github.com/chmouel/lazyworktree)) | Apache-2.0 · Go | 2026-11-30 · 56 · 318 | Yes: `init_commands` and `terminate_commands` in a `.wt` file in the repo, trusted on first use | Yes: tmux, zellij or Herdr sessions, opened from the TUI | Yes. `tmux.windows: [{name, command, cwd}]` with `on_exists: switch` | From the TUI, or a key bound to a custom command | **Yes**, but the TUI drives everything |
| gwq ([d-kuro/gwq](https://github.com/d-kuro/gwq)) | Apache-2.0 · Go | 2026-10-02 · 9 · 484 | Yes: `[[repository_settings]]` keyed by repo path, with `setup_commands` and `copy_files` | `gwq tmux run` only, for long-running processes | No | `gwq cd` with fuzzy finding | No |
| wtp ([satococoa/wtp](https://github.com/satococoa/wtp)) | MIT · Go | 2026-11-11 · 9 · 637 | Yes: `post_create` in `.wtp.yml`, typed `copy`, `symlink` or `command` | No tmux support | No | `wtp cd` | No |
| branchlet ([raghavpillai/branchlet](https://github.com/raghavpillai/branchlet)) | MIT · TypeScript | 2026-04-13 · 0 · 505 | Yes: `postCreateCmd` in `.branchlet.json` | No tmux support | No | — | No, and stale |
| git-worktree-runner ([coderabbitai/git-worktree-runner](https://github.com/coderabbitai/git-worktree-runner)) | Apache-2.0 · Bash | 2026-11-17 · 63 · 1,817 | Yes: `gtr.hook.postCreate` and `postCd` in git config or `.gtrconfig` | No tmux support | No | `git gtr go` | No. **The repo is archived on GitHub** (`isArchived: true`, checked 2026-12-05). The README gives no reason |
| git-wt ([k1LoW/git-wt](https://github.com/k1LoW/git-wt)) | MIT · Go | 2026-10-08 · 57 · 566 | Yes: `wt.hook` and `wt.deletehook` in git config, so local git config makes them per repo without committing anything | A README recipe runs `tmux neww` from a hook | One window per worktree, through the recipe | `git wt <branch>` | No |
| gwm ([kbrdn1/gwm-cli](https://github.com/kbrdn1/gwm-cli)) | MIT or Apache-2.0 · Rust | 2026-10-27 · 235 · 156 | Yes: six hook phases in `.gwm.toml` | No. Its TUI embeds shell and lazygit panes rather than using tmux | No | TUI, or the `gcd` fuzzy jump | No |
| forestui ([flipbit03/forestui](https://github.com/flipbit03/forestui)) | MIT · Rust | 2026-12-06 · 4 · 26 | **None found** in the README | Yes, it runs inside tmux | Claude, editor and custom-button windows, one tmux window each | TUI | No: no setup hooks |
| rabi, formerly phantom ([yoiailabs/rabi](https://github.com/yoiailabs/rabi)) | MIT · Rust | 2026-12-03 · — · 215 | Yes (`docs/hooks.md`) | No tmux support. It has become a task factory that runs implementation through to merge | No | — | No: out of scope now |
| *ws, for reference* | — · Go, 1,174 non-test lines | 2026-03-12 | 9 lifecycle hooks, global or `[repos."<remote>"]` | Yes, one tmux session per workspace | Yes, `[[windows]] name/command` | `ws resume` attaches or switches | Yes |

## Pains by tool

This covers only the tools that meet the hard requirements or come close.

| | workmux | Worktrunk | lazyworktree | ws today |
|---|---|---|---|---|
| **Status states** | 🤖 working, 💬 waiting, ✅ done. Done clears on focus, which leaves idle. A *working* agent with no pane output for 10 seconds is treated as interrupted | 🤖 working, 💬 "waiting or idle", so *needs you* and *idle* share an icon | Thinking or waiting for input, in its agents pane | None |
| **How status is detected** | Claude Code hooks: `SessionStart`, `UserPromptSubmit`, `PostToolUse`, `Notification` (`permission_prompt`, `elicitation_dialog`) and `Stop` | Agent-plugin hooks that write a marker into git config | Agent hooks call `lazyworktree agent-event`, which writes an event file with the agent's PID. The PID check confirms the agent is still alive | — |
| **Where status shows** | tmux window names (it sets `window-status-format` automatically), sidebar, dashboard, `workmux list` | `wt list` and `wt list statusline`, which can feed Claude Code's or tmux's status bar | The TUI only, as far as the docs show (not verified) | — |
| **macOS notification** | Yes: `notifications.desktop: [waiting, done]`, with a delay to absorb brief states. Uses `mac-notification-sys` on macOS (from `Cargo.toml`) | No | None found | — |
| **omp** | Supported (status extension) | Supported (`wt config plugins omp install`) | Not listed. It supports Claude, Codex, Copilot and pi | — |
| **Copying ignored files** | `files.copy` and `files.symlink` globs. `workmux sync-files --all` re-applies them | `wt step copy-ignored` copies every ignored file, or only those matched by `.worktreeinclude`. Re-running is safe | The `link_topsymlinks` built-in, or `cp` in `init_commands` | Hooks only |
| **Copy-on-write or shared dependencies** | Symlinks only. Not documented as copy-on-write | **Reflinks on APFS**: a 14 GB `target/` goes from 2 min to 20 s with almost no extra disk. Docs also show a `node_modules` symlink recipe | Symlinks | — |
| **Setup in a window you can watch** | Yes. A pane command such as `pnpm install && pnpm run dev` runs in a pane, so the window opens straight away. `post_create` hooks still block | `post-start` runs in the background with logs (`wt config state logs`). It's not a window | Not documented | No. `after-worktree-create` blocks before tmux starts |
| **Port per worktree** | A README recipe: a script hashes the handle and writes `.env.local` | Built in: the `{{ branch \| hash_port }}` filter gives a stable port from 10000 to 19999. `[list] url` shows it | Hooks only | — |
| **Database per worktree** | Hooks only | Documented recipe: per-branch vars, `hash_port`, `sanitize_db`, a Docker Postgres, and teardown in `pre-remove` | Hooks only | — |
| **Prune and cleanup** | `workmux rm --gone` (fetches with `--prune`, then removes worktrees whose upstream is gone), `rm --all`, `merge` cleans up, `reap-agents`, `claude prune` | `wt step prune` removes worktrees merged into the default branch. Has `--dry-run`, a 1-day minimum age, and JSON output. `wt step tether` kills dev servers on remove | Cleans up merged worktrees and keeps uncommitted changes | — |

## Per-tool notes

### workmux

Repo: [raine/workmux](https://github.com/raine/workmux). Docs: [workmux.dev](https://workmux.dev), sourced from `docs/src/content/docs/`. MIT, Rust, 3,120 stars. Release v0.1.286 on 2026-12-01, 354 commits since 2026-09-05, and 73 open issues. Installs with Homebrew on macOS.

- **Model.** The default `mode: window` makes one tmux window per worktree in the current session. `mode: session` makes one session per worktree, and the mode is stored per worktree. `windows:` gives each window a name and a pane layout with commands, which is the same shape as `ws`'s `[[windows]]` ([README, Session mode](https://github.com/raine/workmux#session-mode)). Session mode is limited to the tmux and Rex backends.
- **Config.** Global config is `~/.config/workmux/config.yaml`. The project file is `.workmux.yaml`, found by walking up from the current directory, and `"<global>"` merges global lists into project lists ([configuration.md](https://github.com/raine/workmux/blob/main/docs/src/content/docs/guide/configuration.md)). No user-level table keyed by repo was found. To keep the `acme/api` and `web` hooks out of their repos, the file would have to be gitignored or listed in `.git/info/exclude`. Whether `workmux add` finds such a file when run from a worktree that isn't the main checkout is **unverified**.
- **Hooks.** It has `post_create`, which runs before the window opens and blocks it, plus `pre_merge` and `pre_remove`. Hooks get `WM_HANDLE`, `WM_WORKTREE_PATH`, `WM_PROJECT_ROOT` and `WM_CONFIG_DIR`. Three hooks against `ws`'s nine. Nothing fires when a session is created or resumed.
- **Status.** The `workmux-status` Claude Code plugin ([.claude-plugin/plugin.json](https://github.com/raine/workmux/blob/main/.claude-plugin/plugin.json)) maps `UserPromptSubmit` and `PostToolUse` to working, `Notification` with `permission_prompt|elicitation_dialog` to waiting, and `Stop` to done. Status goes into a per-window tmux option, `@workmux_status`, which the format string reads. Desktop notifications are global-only config with a `delay_seconds` debounce ([status-tracking.mdx](https://github.com/raine/workmux/blob/main/docs/src/content/docs/guide/status-tracking.mdx)). Supported agents include Claude Code, Codex, OpenCode, Gemini, Pi and Oh My Pi, so omp is covered.
- **Migrating.** `workmux open <name>` opens a window or session "for a pre-existing git worktree", so the 31 existing worktrees probably don't need re-creating. `worktree_dir` supports `{project}`, so `~/worktrees/{project}` could match `ws`'s layout. The handle is the directory name, and `window_prefix` defaults to `wm-`. **Not tested.** `workmux list` covers one repo. `--all` finds only repos that have a tracked agent, so there's no global list of all 31 workspaces the way `ws list` gives one.
- **Extras.** `--wait` for scripts, a sandbox (containers or Lima), remote agents over SSH, and LLM branch names. In Node projects `pre_remove` by default moves `node_modules` aside and deletes it in the background.

### Worktrunk

Repo: [max-sixty/worktrunk](https://github.com/max-sixty/worktrunk). Docs: [worktrunk.dev](https://worktrunk.dev), sourced from `docs/src/content/docs/`. MIT or Apache-2.0, Rust, 12,952 stars, by far the most active tool here. Release v0.83.0 on 2026-11-21, and 717 commits since 2026-09-05.

- **Hooks** ([hook.md](https://github.com/max-sixty/worktrunk/blob/main/docs/src/content/docs/hook.md)): `pre-`/`post-` pairs for switch, start (create), commit, merge and remove. `pre-*` hooks block. `post-*` hooks run in the background with logged output. A hook can be one string, a table whose commands run concurrently, or a `[[hook]]` pipeline of ordered steps. Hooks use Jinja-style template variables, and project commands need approval the first time they run.
- **Per-repo config without committing.** `[projects."github.com/user/repo"]` in user config takes hooks, aliases and settings, appended after the global ones ([config.md](https://github.com/max-sixty/worktrunk/blob/main/docs/src/content/docs/config.md)). This is the same keying `ws` uses.
- **Setup** ([step.md](https://github.com/max-sixty/worktrunk/blob/main/docs/src/content/docs/step.md), [tips-patterns.md](https://github.com/max-sixty/worktrunk/blob/main/docs/src/content/docs/tips-patterns.md)):
  - `copy-ignored` reflinks per file on APFS. It never copies tracked files and skips files that already exist.
  - `.worktreeinclude` is the same filename Claude Code desktop uses.
  - `hash_port` and `sanitize_db` are template filters.
  - `wt config state vars` stores per-branch variables.
  - `wt step tether` ties a process group to the worktree's life.
  - `wt step prune` removes merged worktrees.
- **Multiplexer.** No built-in tmux management. The docs give a hook recipe that runs `tmux new-session` and `send-keys`, and recipes for zellij and cmux. Nothing re-creates a session that died, which is what `ws resume` does.
- **Agents** ([claude-code.md](https://github.com/max-sixty/worktrunk/blob/main/docs/src/content/docs/claude-code.md)): plugins for Claude Code, Codex, OpenCode, Pi, oh-my-pi and Antigravity. They set 🤖 or 💬 markers, which are cleared when the session ends. The Claude Code plugin also routes Claude's own `WorktreeCreate`/`WorktreeRemove` hooks through `wt`, and `wt list statusline --format=claude-code` supplies a status line.

### lazyworktree

Repo: [chmouel/lazyworktree](https://github.com/chmouel/lazyworktree). Apache-2.0, Go (Bubble Tea), 318 stars. Last commit 2026-11-30, 56 commits since 2026-09-05. Installs with a Homebrew cask.

- Hooks are `.wt` files with `init_commands` and `terminate_commands`. They run with `WORKTREE_*` and `MAIN_WORKTREE_PATH` variables and are trusted on first use, or set to `never` or `always` ([lifecycle-hooks.md](https://github.com/chmouel/lazyworktree/blob/main/docs/configuration/lifecycle-hooks.md)). Only an in-repo file was documented.
- The multiplexer integration is a custom command with a `tmux` or `zellij` block. That block sets `session_name`, `on_exists: switch|attach|kill|new`, and `windows` with `name`, `command` and `cwd` ([multiplexer-integration.md](https://github.com/chmouel/lazyworktree/blob/main/docs/guides/multiplexer-integration.md)).
- `lazyworktree setup-hooks` installs Claude Code, Codex and Copilot hooks. These write event files with the agent's PID, and the agents pane shows thinking or waiting ([setup-hooks.md](https://github.com/chmouel/lazyworktree/blob/main/docs/cli/setup-hooks.md)). Detection used to scan the process table with `ps` and `lsof`; that's now deprecated in favour of hooks.
- It's built around its TUI. It's a good choice if a picker is the main way in, and a weaker one as a set of command-line commands.

### Tools that don't qualify

- **gwq.** `[[repository_settings]]` in global config is keyed by repo path, with `copy_files` globs and templated `setup_commands` ([README](https://github.com/d-kuro/gwq#per-repository-setup)). `gwq tmux` only runs single processes in detached sessions. `gwq status --watch` is a dashboard of git state, not agent state. `gwq prune` only wraps `git worktree prune`. It's active, but only just: 9 commits since 2026-09-05.
- **wtp.** Its typed `post_create` steps are neat: `copy` takes paths relative to the main worktree and works even when the file is ignored, `symlink` does the same for links, `optional: true` lets a missing file through, and `command` takes `env` and `work_dir` ([README](https://github.com/satococoa/wtp#configuration)). No tmux support and no agent awareness.
- **branchlet.** Its `.branchlet.json` has `worktreeCopyPatterns`, `postCreateCmd` and `terminalCommand`. No commits since 2026-04-13.
- **git-worktree-runner (gtr).** Archived on GitHub as of 2026-12-05, after v3.1.0 on 2026-11-17. Its last commits were security fixes. Worth copying: `copy.includeDirs`, which copies `node_modules` while excluding `node_modules/.cache`; `git gtr clean --merged/--closed`, which uses PR state from `gh` or `glab`; and cleanup of locked registry entries whose directory is gone ([README](https://github.com/coderabbitai/git-worktree-runner#git-gtr-clean-options)).
- **git-wt.** All its config is git config (`wt.hook`, `wt.copyignored`, `wt.copy`, `wt.nocopy`, `wt.symlink`, `wt.deletehook`, `wt.remover`), so `git config --local` gives per-repo settings without a file ([README](https://github.com/k1LoW/git-wt#configuration)). tmux is a one-line hook recipe.
- **gwm.** No tmux support. It detects agents (Claude Code, Codex, opencode, Mistral Vibe) from their files on disk, so it needs no hooks; a dead recorded PID drops a session to idle. It also has a JSON-RPC daemon with a `subscribe` stream that feeds `gwm statusline`, regex deny-lists on copied files, and `gwm undo` ([README](https://github.com/kbrdn1/gwm-cli)).
- **forestui.** Needs tmux but has no setup hooks. Its agent status is the most polished here. One Claude Code plugin shows working with a spinner, `!` for waiting on approval, `?` for waiting on an answer, and `✓` or `✗` for finished, but only while you weren't looking. Icons appear in tmux tabs, the sidebar and the terminal's own tab title. It also links tab names to Claude session names in both directions, and shows "live elsewhere" for sessions running outside tmux ([README](https://github.com/flipbit03/forestui#agent-status)). Claude only.
- **rabi** (renamed from aku11i/phantom). Its workspace commands survive, but the tool is now an agent pipeline from task to merge, with gates. Out of scope.
- Many small tools combine worktrees with tmux: sarj, wts, twine, worktree-sessionizer, grove and treewright. Each has fewer than 10 stars, and they weren't assessed in depth. Agent multiplexers such as dev-3.0, Claude Squad and agent-deck belong to ticket 02.

## Features worth copying into ws

Ranked by how directly each one hits a pain. The source is in brackets.

1. **Agent status from Claude Code hooks, written into a tmux window option** [workmux, also forestui and lazyworktree]. Map `UserPromptSubmit`/`PostToolUse` → working, `Notification(permission_prompt|elicitation_dialog)` → needs you, `Stop` → done. Clear done on focus to get idle. Set `@ws_status` on the window and include it in `window-status-format`. Run `ws set-status <state>` as the hook command, so another agent such as omp only needs its own hook shim.
2. **Debounced macOS notification on *needs you*** [workmux `notifications.delay_seconds`]. Waiting a second absorbs permission prompts the user answers straight away.
3. **Setup as a window command, not a blocking hook** [workmux panes]. Let a `[[windows]]` entry such as `setup = "pnpm install && …"` run setup inside the session, so the session opens at once. Keep blocking hooks for what must finish first, such as `mise trust`.
4. **Copy ignored files with reflinks** [Worktrunk `copy-ignored`, plus `.worktreeinclude`]. On APFS, `cp -c` or `clonefile` copies `node_modules`, `.env` and certs at near-zero disk cost. Use the `.worktreeinclude` filename for compatibility with Claude Code desktop. Then run `pnpm install` on top to reconcile.
5. **Stable per-workspace port** [Worktrunk `hash_port`]. Hash the workspace name into a range and export `WS_PORT` (with variants such as `WS_PORT_DB`) to hooks and windows. Deterministic, so no registry is needed.
6. **Per-workspace variables and a database recipe** [Worktrunk `state vars` and `sanitize_db`]. Store values per workspace in the workspace record, and expose them as environment variables to hooks and windows.
7. **Prune merged or gone workspaces** [Worktrunk `step prune` with a minimum age and `--dry-run`, workmux `rm --gone`, gtr `clean --merged`]. This is the cleanup item in "Not yet specified".
8. **Jump to the next agent that needs you, and toggle to the last agent** [workmux `last-done`, `last-agent`]. Two tmux key bindings.
9. **Resurrect after a tmux crash, resuming Claude with `--continue`** [workmux `resurrect`]. `ws resume` already re-creates sessions; adding `claude --continue` in the agent window would close the gap.
10. **Process tether** [Worktrunk `step tether`]. Kill a workspace's dev servers when it's removed, even when something else removed the worktree.
11. **Run setup again** [workmux `sync-files --all`, `open --run-hooks`]. Re-apply copies and hooks to existing workspaces after the config changes.
12. **Hook pipelines with concurrent steps** [Worktrunk]. Ordered steps where each step can run several commands in parallel, such as copy, then install, then build and server together.
