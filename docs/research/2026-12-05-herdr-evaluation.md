# Is herdr a replacement for `ws`?

Researched 2026-12-05 against herdr's default branch `master` (shallow clone at `fc0f99a`, committed 2026-12-05 21:06 UTC), its published docs, its releases, and GitHub metadata from `gh`. Nothing was installed or run. Except where marked *preview*, every feature cited here is in the latest stable release, v0.9.5, because `docs/next` differs from `docs/versions/0.9.5` only in the install, index, agent-skill, connecting-machines and CLI-reference pages, and those changes are wording. Related: ws-next map and [multi-agent tools and status](2026-12-05-multi-agent-tools-and-status.md), which covered herdr in one paragraph. That note links to `blob/main/`, but herdr's default branch is `master`.

Links are abbreviated. `docs/…` means `https://github.com/herdrdev/herdr/blob/master/docs/next/website/src/content/docs/…`, and `src/…` means `https://github.com/herdrdev/herdr/blob/master/src/…`.

## Summary

herdr is a Rust terminal multiplexer built for coding agents. It replaces tmux instead of running on top of it. Its strengths line up with three of the user's newer criteria. A workspace is identified by its checkout path, not its branch. The sidebar rolls up live agent state, branch and ahead/behind counts. After a server or Mac restart, every workspace, tab and pane returns, and each Claude pane runs `claude --resume <id>` with the exact conversation that pane last reported.

It has nothing built in for setup: no per-repo hooks, no copying of ignored files, no ports and no databases. It also has no config for per-workspace layouts. A third-party plugin confirms that "herdr's built-in worktree commands have no hook system." All of that has to be written as a plugin, which is code rather than config. Its phone story is SSH into the TUI. Push notifications and answer buttons come only from third-party apps such as ColliePWA.

**Verdict: a feature source, not an adopt candidate under the map's "config alone" rule.** It's the closest thing to "adopt plus one plugin", but adopting means leaving tmux and porting `ws`'s hooks, layouts and 31 workspaces into a plugin. That plugin is roughly the size of `ws` itself, so it doesn't save the code it was meant to save.

## 1. What it is

- **Architecture.** One binary that runs as a background server and one or more TUI clients. "The server owns panes and process state. The client is the terminal UI attached to that server" ([concepts.mdx](https://github.com/herdrdev/herdr/blob/master/docs/next/website/src/content/docs/concepts.mdx)). It is its own multiplexer, with terminal emulation from a vendored `crates/ghostty-vt`. It isn't a client for tmux. Named sessions are separate server namespaces. There's a socket API (JSON over a Unix socket), and the whole CLI talks to it.
- **Language and license.** Rust, Apache-2.0 (`Cargo.toml`, `LICENSE`).
- **Maturity** (`gh`, 2026-12-05):
  - 54.4k stars, 4.4k forks, 524 open issues, 30 open PRs. Created 2026-03-27.
  - v0.1.0 shipped 2026-03-27, and there have been 61 stable releases since. The latest is **v0.9.5 (2026-10-14)**, a hotfix for v0.9.4. Stable releases came about weekly through September. None has shipped in the seven weeks since then, though daily *preview* builds continue (the latest is `preview-2026-12-05`).
  - 354 commits in the last 90 days.
- **Bus factor.** About 2. Of the 89 contributors, `ogulcancelik` has 1,322 commits. `JJLiebig` has 150 overall, 110 of them in the last 90 days. Bots and a long tail make up the rest. In the last 90 days the split was 133 commits from `ogulcancelik`, 110 from `JJLiebig`, 50 from `akbash-bot`, and 23 from `minatoaquaMK2`.
- **Strategic note.** On 2026-10-16 the same org created [`herdr-core`](https://github.com/herdrdev/herdr-core) (`hc`, a headless terminal server, 1.1k stars) and [`herdr-app`](https://github.com/herdrdev/herdr-app) (a desktop GUI, 3.9k stars). The pause in stable releases of the TUI started at the same time. Nothing in the herdr repo says the TUI is being replaced, but the project's investment is clearly spreading across three products. herdr-core reads status only from OSC 7501 ("It does not guess from screen text").
- **macOS.** Supported. There are stable binaries for `macos-x86_64` and `macos-aarch64`, plus `brew install herdr` ([install.mdx](https://github.com/herdrdev/herdr/blob/master/docs/next/website/src/content/docs/install.mdx)). Since v0.9.4, "Restarting a Mac … keeps your agents' sessions. Herdr saves before the system starts closing apps" ([CHANGELOG](https://github.com/herdrdev/herdr/blob/master/CHANGELOG.md)).

## 2. Sessions and layout

**Model.** A session holds workspaces, a workspace holds tabs, and a tab holds panes, which are split right or down ([concepts.mdx](https://github.com/herdrdev/herdr/blob/master/docs/next/website/src/content/docs/concepts.mdx)). A workspace maps to a `ws` workspace and a tab maps to a tmux window. Keys follow tmux style (prefix `ctrl+b`), and mouse support is first-class.

**Per-workspace named windows with startup commands.** There's no built-in config for this, only APIs:

- `herdr workspace create --cwd --label --env`, `herdr tab create --label --cwd --env`, `herdr pane split`, and `herdr pane run <pane> <cmd>` ([cli-reference.mdx](https://github.com/herdrdev/herdr/blob/master/docs/next/website/src/content/docs/cli-reference.mdx)).
- `layout.apply` (socket only) builds a tab from a declarative tree where each pane has a `label`, `cwd`, `env` and an argv `command` ([socket-api.mdx](https://github.com/herdrdev/herdr/blob/master/docs/next/website/src/content/docs/socket-api.mdx)).
- Plugins can run these calls on events such as `worktree.created`, `worktree.opened` and `workspace.created` ([plugins.mdx](https://github.com/herdrdev/herdr/blob/master/docs/next/website/src/content/docs/plugins.mdx), with the full list in `src/api/schema/events.rs` `PLUGIN_HOOK_EVENT_KINDS`).
- The vendor's example plugin `dev-layout-bootstrap` builds a three-pane layout as a manual action ([herdr-plugin-examples](https://github.com/ogulcancelik/herdr-plugin-examples)).
- A third-party tmuxinator equivalent, [`yuk1ty/herdr-spreader`](https://github.com/yuk1ty/herdr-spreader) (MIT), takes a YAML file of workspaces, tabs, panes and commands. It's per-project and applied by hand, not tied to worktree creation.

**Scriptable.** Yes, thoroughly. Most commands print JSON. Other features include `herdr api snapshot`, `events.subscribe` (lifecycle and agent-status events), `agent prompt --wait`, `agent wait`, and a JSON Schema (`herdr api schema`).

**Persistence** ([session-state.mdx](https://github.com/herdrdev/herdr/blob/master/docs/next/website/src/content/docs/session-state.mdx)):

| Case | Processes | Layout | Agent conversation |
| --- | --- | --- | --- |
| Close the client (`ctrl+b q`) | Keep running | Yes | Yes, the process never stopped |
| Server restart or reboot | Gone | Restored: workspaces, tabs, panes, cwd, labels, focus | Resumed for panes whose agent reported a session through an official integration |
| `herdr update --handoff` (experimental) | Kept, best effort | Yes | Yes |

- **What comes back after a restart.** Every pane comes back, including ad-hoc ones, because the snapshot stores every pane's cwd and label (`PaneSnapshot` in `src/persist/snapshot.rs`). Non-agent panes come back as **fresh shells**. Their startup commands (`nvim .`, dev servers) are not re-run. `launch_argv` is reapplied only for panes carried over by a live handoff (`src/persist/restore.rs` around lines 695–698). Screen history is off by default (`[experimental] pane_history`).
- **How a pane maps to a conversation.** `herdr integration install claude` adds a `SessionStart` hook to `~/.claude/settings.json`. That hook script reads `session_id` and `transcript_path` from the hook input and sends `pane.report_agent_session` with `HERDR_PANE_ID` from its environment. It ignores subagents and needs `python3` ([`src/integration/assets/claude/herdr-agent-state.sh`](https://github.com/herdrdev/herdr/blob/master/src/integration/assets/claude/herdr-agent-state.sh), integration v11). It matches the `startup`, `resume`, `clear`, `compact` and `fork` sources, so `/clear` and compaction update the reference ([integrations.mdx](https://github.com/herdrdev/herdr/blob/master/docs/next/website/src/content/docs/integrations.mdx)). Because the key is the pane, six Claude panes in one directory each resume their own conversation. If two panes claim the same session, only one resumes and the other restores as a shell (`duplicate_agent_session` in `restore.rs`).
- **The resume command** is exactly `["claude", "--resume", <id>]` (`plan()` in [`src/agent_resume.rs`](https://github.com/herdrdev/herdr/blob/master/src/agent_resume.rs)). **Launch flags are dropped**, so `ws`'s `claude --permission-mode=auto` would come back in the default mode unless that mode is set in Claude's settings.
- **Pacing.** Resumes start one at a time, 100 ms apart by default (`[session] startup_per_agent_delay_ms`), once a client attaches ([configuration.mdx](https://github.com/herdrdev/herdr/blob/master/docs/next/website/src/content/docs/configuration.mdx)).
- **No auto-start at login.** No launchd agent is documented. You run `herdr` after a reboot and it restores.
- **Closing a workspace** drops its tabs and panes from the session. You can reopen the checkout through `Open worktree…`, but its layout is gone.

## 3. Agent status

- **Detection.** For Claude Code, herdr reads the screen. It finds the agent in each pane's foreground process, then matches the live bottom of the pane against a TOML manifest of rules ([agents.mdx](https://github.com/herdrdev/herdr/blob/master/docs/next/website/src/content/docs/agents.mdx), [`src/detect/manifests/claude.toml`](https://github.com/herdrdev/herdr/blob/master/src/detect/manifests/claude.toml), 242 lines). Rules cover OSC title, live turn, background agents, permission prompts, forms, MCP elicitation, the prompt box and more.
  - The Claude integration reports **session identity only, not state**. "Claude Code state comes from Herdr's screen manifest detection."
  - Manifests update remotely from herdr.dev without a restart. Local overrides live in `~/.config/herdr/agent-detection/claude.toml`, and `herdr agent explain` shows how a pane was classified.
  - Blocked detection is "deliberately strict": "Unusual new agent prompts may initially show as `idle` instead of `blocked`."
- **Agent-reported state.** An agent can push its own state with `herdr pane report-agent --state …`, and pushed state overrides screen reading. That means a hook-based Claude reporter could be written (unverified). OSC 7501 program-status support landed in **preview** on 2026-12-05 (commit `3e31b84`, `src/pane/osc.rs`) and isn't documented yet.
- **States.** `working`, `blocked` (needs input or approval), `done` (finished, not yet viewed), `idle` (seen), and `unknown`. "Seen" is tracked per client.
- **Rollup.** "A blocked agent makes its pane, tab, and workspace look blocked … A done agent stays visible until you view it."
- **Notifications.** Set `[ui.toast] delivery` to `herdr` (in-app), `terminal` (outer terminal, works over SSH), `system` or `off`. On macOS, `system` tries `terminal-notifier`, then falls back to `osascript`. There's a `delay_seconds` debounce, popups are suppressed for the active tab, and per-agent sounds are configurable ([configuration.mdx](https://github.com/herdrdev/herdr/blob/master/docs/next/website/src/content/docs/configuration.mdx)). Status also appears in the outer terminal title and in a configurable `tab_bar_right` status area.
- **Claude Code and omp.** Claude Code is supported through screen detection plus the session hook. omp has an official integration, `~/.omp/agent/extensions/herdr-omp-agent-state.ts`, which reports **state and session**, and it resumes with `omp --resume=<id>` ([integrations.mdx](https://github.com/herdrdev/herdr/blob/master/docs/next/website/src/content/docs/integrations.mdx)).
- **tmux inside herdr.** "Agent detection does not inspect tmux sessions launched inside a Herdr pane." A Claude running inside tmux inside herdr would be invisible to it.

## 4. Worktrees

- **Creating from the sidebar.** The `New worktree` action on a Git workspace row creates a worktree, or checks out the branch if it already exists. It opens the checkout as a new workspace, grouped under the source workspace. `Open worktree…` lists existing checkouts. The CLI equivalents are `herdr worktree create|open|list|remove` with `--branch --base --path --label` ([configuration.mdx](https://github.com/herdrdev/herdr/blob/master/docs/next/website/src/content/docs/configuration.mdx), [cli-reference.mdx](https://github.com/herdrdev/herdr/blob/master/docs/next/website/src/content/docs/cli-reference.mdx)).
- **Naming.** The default path is `<[worktrees] directory>/<repo>/<branch-slug>` (default `~/.herdr/worktrees`). `--path` and `--label` override it, so a slot name that differs from the branch is possible. The automatic label is the repo name (`automatic_workspace_label` in `src/workspace/git/discovery.rs`), and `workspace rename` sets a custom name that persists.
- **Tied to a branch?** No. Worktree membership is stored as `key`, `repo_root` and `checkout_path` (`WorktreeSpaceMembership` in `src/workspace.rs`). The branch is read live from `HEAD` and cached for display. A detached HEAD shows no branch. A branch switch only changes the displayed branch.
- **Cleanup.** `Delete worktree checkout…` and `worktree remove` run `git worktree remove`, ask before `--force`, and **never delete the branch**. Closing a group "does not delete checkout folders or branches." There's no prune command and no cleanup based on merge status. Nothing would remove a slot because its branch merged.

## 5. Setup and per-repo config

- **Config location.** One global file, `~/.config/herdr/config.toml`. There's no per-repo config file and no lookup keyed by remote URL. Plugins are installed globally per user ([plugins.mdx](https://github.com/herdrdev/herdr/blob/master/docs/next/website/src/content/docs/plugins.mdx)).
- **Hooks.** Only plugin `[[events]]` (argv commands run with `HERDR_PLUGIN_EVENT_JSON`, which carries the workspace and worktree) and `[[startup]]` hooks. A plugin would need its own per-repo table, for example keyed by remote URL like `ws`'s `[repos."github.com/…"]`. Event hooks start asynchronously and are logged (`run_plugin_event_hooks` in `src/app/api/plugins/runtime.rs`), so a plugin can run setup without blocking, or open a visible tab with `pane run`.
- **Copying ignored files, ports and databases.** None of these exist. The third-party [`herdr-worktrunk`](https://github.com/devashish2203/herdr-worktrunk) plugin exists precisely because "herdr's built-in worktree commands have no hook system". It delegates to worktrunk's hooks.

## 6. Dynamic management

- **Sidebar.** Two panels, Spaces and Agents.
  - Default Space rows show the rolled-up state icon, the workspace name, the **branch** and **ahead/behind** counts. Agent rows show the state icon, machine, workspace, tab and agent. Rows are configurable with tokens, styling rules and custom `$tokens` that plugins can report, such as a port or a PR number ([configuration.mdx](https://github.com/herdrdev/herdr/blob/master/docs/next/website/src/content/docs/configuration.mdx)).
- **Sorting.**
  - The Agents panel supports `ui.agent_panel_sort = "priority"`. It sorts by status priority, then by most recent state change (`src/client/shell/agent_sidebar.rs`). A plugin can install a custom filtered and sorted view with `agent.view.set`, for example sorting by `attention` ([socket-api.mdx](https://github.com/herdrdev/herdr/blob/master/docs/next/website/src/content/docs/socket-api.mdx)).
  - The Spaces panel is ordered by hand (`workspace.move`).
- **Actions** (mouse or keys): new worktree, open worktree, rename, close, delete checkout, focus, and navigate mode. "Resume" isn't a separate action, because every workspace lives in one server. There's no "last activity" time token. `state_change_seq` exists only as a sort key.

## 7. Remote and phone access

- **Built in.** SSH plus the TUI. "Herdr works on your phone without a mobile app or web dashboard … The TUI adapts to narrow screens," and the docs suggest moshi on iPhone ([how-to-work.mdx](https://github.com/herdrdev/herdr/blob/master/docs/next/website/src/content/docs/how-to-work.mdx)). It's the same live session. Also built in are `herdr --remote <host>`, saved SSH machines in one sidebar, and `herdr agent attach` to attach one terminal directly. There are no built-in push notifications and no answer buttons.
- **Third party** (from the `herdr-plugin` GitHub topic):
  - [ColliePWA](https://github.com/AltanS/collie) (MIT, 1.7k stars, pushed 2026-12-04) is a self-hosted PWA over Tailscale. It has a dashboard with waiting agents first, prompts as buttons, push alerts, and replies to the live pane. "Herdr is fully supported."
  - Smaller options: `0cv/herdr-mobile-relay`, `dcolinmorgan/herdr-remote`, `cobanov/herdrchat` (App Store), and `ZingerLittleBee/Heeler`.
  - Claude Code Remote Control still works, since herdr leaves the `claude` process alone (see [phone access patterns](2026-12-05-phone-access-patterns.md)).

## 8. Compatibility and migration

- **Coexisting with tmux.** herdr can run *inside* tmux as the outer terminal. Running tmux inside a herdr pane hides agents from detection, and auto-attach rules should exclude `HERDR_ENV=1` ([agents.mdx](https://github.com/herdrdev/herdr/blob/master/docs/next/website/src/content/docs/agents.mdx)). It can't import or adopt existing tmux sessions or processes.
- **Moving the 31 workspaces.** Each `~/.config/ws/workspaces/*.json` record has `name`, `repo` and `worktree_path`, which is enough to script `herdr worktree open --cwd <repo checkout> --path <worktree_path> --label <name>`. That needs one parent workspace per repo, then a `layout.apply` per workspace for the named tabs.
  - Live processes can't move. Each Claude conversation has to be restarted once inside herdr with `claude --resume <id>` so the hook records it, and `ws` doesn't store those IDs today.
  - The per-repo `after-worktree-create` hooks (`mise trust`, `pnpm install`, cert setup) become a plugin that reads its own per-repo config.
  - Rough size: a day to script the move, plus writing and maintaining a plugin that reimplements `ws`'s hook and layout layer.

## Scorecard

| Criterion | herdr | Why |
| --- | --- | --- |
| Runs in the terminal | Meets | TUI client |
| Open source | Meets | Apache-2.0 |
| macOS | Meets | arm64 and x86_64 binaries, Homebrew |
| Survives closing the terminal and reattaches | Meets | Background server |
| Named windows with startup commands per workspace | Partly | Tabs exist. Layouts only through the CLI, socket API or a plugin, with no config |
| Fast switching | Meets | Sidebar, navigate mode, prefix keys |
| Per-repo setup hooks or equivalent | Partly | Global plugin event hooks only. Per-repo logic is code you write |
| Status: three states in a list and status bar | Meets | blocked, working, done, idle with rollup. Screen-read, strict on blocked |
| macOS notification when it needs you | Meets | `system` delivery through terminal-notifier |
| Setup: fast install, ignored files, ports, databases | No | Nothing built in |
| Setup that doesn't block opening | Partly | Plugin hooks run asynchronously, but you write them |
| Workspace is a slot, not a branch | Meets | Identity is the checkout path. Branch is live. Remove never deletes the branch. No merge-based cleanup |
| Phone: status, push, answer prompts, same live session | Partly | SSH TUI is the same session. Push and buttons only through third-party ColliePWA or similar |
| Dynamic list sorted by who needs you, with actions | Meets | Agents panel `priority` sort. Spaces show branch and ahead/behind. Create, remove and rename from the sidebar. Spaces aren't sorted by attention |
| Resume everything after restart, exact Claude conversation | Partly | All workspaces, tabs and ad-hoc panes return. Claude gets `--resume <id>` per pane, but launch flags are dropped, other commands come back as bare shells, and nothing starts at login |
| Claude Code now, omp later | Meets | omp integration reports state and session |
| Active in the last three months | Meets | 354 commits in 90 days. Last stable 2026-10-14 |
| Adopt by config alone | No | Setup and layouts need a plugin |

## Verdict

**A feature source.** It's not an adopt candidate under the map's rule, and "neither" undersells it. Worth copying into `ws`:

1. **Map each pane to its conversation through a `SessionStart` hook** that reports `session_id` keyed by the pane's ID. Then resume `claude --resume <id>` per pane, de-duplicate, and pace the restarts. `ws` should keep the launch flags that herdr drops.
2. **Identify a workspace by its checkout path and read the branch live**, and never delete a branch on remove.
3. **Keep "done" until it's been viewed**, roll status up from pane to workspace, and sort by priority, then by most recent change.
4. **An "explain" command** for wrong states, plus manifests that can be overridden.
5. **Notifications through terminal-notifier with an osascript fallback**, and suppressed for the pane you're viewing.

Reconsider adopting only if you're willing to leave tmux, and if herdr ships per-repo hooks or a layout config. Also watch whether the TUI keeps getting stable releases now that herdr-core and herdr-app exist.
