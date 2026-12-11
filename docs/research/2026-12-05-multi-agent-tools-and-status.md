# Which multi-agent tools fit, and how they detect status

Researched 2026-12-05 against each project's default branch (shallow clones taken that day) and GitHub metadata from `gh`. Commit dates are UTC. Related: ws-next map, ticket 02.

## Summary

No terminal tool meets every hard requirement and both pains with config alone. **workmux** comes closest. It's tmux-native, runs a session per worktree with named windows that each start their own command, has per-repo hooks and file copying, shows working, needs-you and done states in tmux window names, and sends macOS notifications. It has no built-in port or database isolation, and its per-repo config lives in a `.workmux.yaml` in the repo, not in a global config keyed by remote. **agent-deck** has the most thorough status engine and an exact match for the three states, but it runs one agent pane per session with no layout config. **herdr** has excellent status display, but it replaces tmux with its own multiplexer and needs plugins for setup and layouts. **claude-squad**, **uzi** and **ccmanager** fall short. claude-squad and uzi have only two states and no notifications (uzi is also stale), and ccmanager sessions don't survive closing the terminal.

For Claude Code in a tmux window, the most reliable way to detect status is **Claude Code's lifecycle hooks, backed by a cheap pane check** for the cases hooks miss: an interrupt, or a dialog dismissed with Esc. A **"needs you until you look" acknowledgement rule** then separates *needs you* from *idle*. Reading the screen works, but needs steady upkeep. Transcripts make good supporting evidence but a poor primary signal. Hashing the pane output is the weakest method. omp exposes extension events (`agent_start`, `tool_call`, `agent_end`) that fit the same hook seam, and workmux, herdr and agent-deck already support it.

## Tools against requirements

✅ = yes, ❌ = no, ◐ = partly or only with code. "Persist" means sessions survive closing the terminal and can be reattached. "Windows" means named windows or panes, each starting its own command, set in config.

| Tool | Terminal | License | macOS | Persist | Windows | Per-repo setup | Last commit (default branch) | 3 states | macOS notification |
|---|---|---|---|---|---|---|---|---|---|
| [workmux](https://github.com/raine/workmux) | ✅ tmux or zellij | MIT | ✅ | ✅ tmux | ✅ `windows:` in session mode | ✅ `.workmux.yaml` `post_create`, `files.copy` and `files.symlink` | 2026-12-01 | ✅ working, waiting, done (clears on focus) | ✅ `notifications.desktop` |
| [agent-deck](https://github.com/asheshgoplani/agent-deck) | ✅ tmux | MIT | ✅ | ✅ tmux | ❌ one agent pane per session (shell split on a hotkey) | ✅ `.agent-deck/worktree-setup.sh` and `.worktreeinclude` (blocking, 60 s default timeout) | 2026-12-06 | ✅ running, waiting, idle once acknowledged | ✅ opt-in `notifications.desktop` |
| [agent-of-empires](https://github.com/agent-of-empires/agent-of-empires) (AoE) | ✅ tmux | MIT | ✅ | ✅ tmux | ◐ agent plus a paired terminal; no layout config found | ✅ `.agent-of-empires/config.toml` `on_create`, `on_launch` and `on_destroy`, plus global hooks | 2026-12-06 | ◐ waiting covers prompts only, and `Stop` maps to idle | ◐ `status_hooks.on_waiting` runs your command; web push |
| [herdr](https://github.com/herdrdev/herdr) | ✅ its own multiplexer | Apache-2.0 | ✅ | ✅ background server | ◐ only through plugins or the socket API | ◐ plugin event `worktree.created` | 2026-12-05 | ✅ working, blocked, idle; done stays until viewed | ✅ `system` (terminal-notifier, falling back to osascript) |
| [claude-squad](https://github.com/smtg-ai/claude-squad) | ✅ tmux | AGPL-3.0 | ✅ | ✅ tmux | ❌ one program per instance | ❌ none found | 2026-11-13 | ❌ Running, Ready | ❌ |
| [ccmanager](https://github.com/kbwo/ccmanager) | ✅ its own PTY, no tmux | MIT | ✅ | ❌ restore re-runs commands; processes die | ❌ | ✅ worktree post-creation hook (non-blocking), `.worktreeinclude` | 2026-10-27 | ◐ busy, waiting_input, idle (a finished turn reads as idle) | ◐ status-change hooks run your command |
| [uzi](https://github.com/devflowinc/uzi) | ✅ tmux | MIT | ✅ | ✅ tmux | ◐ fixed agent and dev windows | ◐ `uzi.yaml` `devCommand` with `$PORT` from `portRange` | **2025-06-04 (stale)** | ❌ running, ready | ❌ |
| [agent-manager](https://github.com/wainmann/agent-manager) | ✅ private tmux server | Apache-2.0 | ✅ | ✅ tmux | ❌ | ❌ global `hooks.toml` only | 2026-12-06 | ✅ working, waiting, finished, idle, errored | ✅ native banner |

GUI tools, which are feature sources only:

| Tool | License | Last commit | How it knows status | Setup features |
|---|---|---|---|---|
| [Crystal](https://github.com/stravu/crystal) | MIT | 2026-02-26 (deprecated, replaced by Nimbalyst) | Runs Claude with `--output-format stream-json` and a `--permission-prompt-tool` MCP bridge | build and run scripts; a `completed_unviewed` status |
| [vibe-kanban](https://github.com/BloopAI/vibe-kanban) | Apache-2.0 | 2026-12-05 | Claude stream-json control protocol (`control_request`, `can_use_tool`) | per repo: `setup_script`, `parallel_setup_script`, `dev_server_script`, `cleanup_script`, `copy_files` |
| [Sculptor](https://github.com/imbue-ai/sculptor) | MIT | 2026-12-02 | Claude as a "streaming JSON process with its control protocol enabled"; swaps in its own AskUserQuestion tool | per-repo setup command, per-repo `.sculptor/.env` |
| Conductor | Not open source; only a releases repo exists under `meltylabs` | n/a | Unverified (no source) | per-repo setup, run and archive scripts; `CONDUCTOR_PORT` gives each workspace 10 ports; "Files to copy" and `.worktreeinclude` ([docs](https://www.conductor.build/docs/core/scripts)) |
| [cmux](https://github.com/manaflow-ai/cmux) | GPL, per its README; GitHub reports NOASSERTION | 2026-12-06 | OSC 9/99/777 sequences plus `cmux notify` wired into agent hooks | none |

## Status detection methods, most to least reliable

These are ranked for an interactive Claude Code running in a tmux window, which is what `ws` launches.

1. **The agent's structured protocol** (stream-json control protocol, the SDK, or ACP). Every state comes as an explicit event, and a permission request is a callback the host must answer. Crystal, vibe-kanban and Sculptor use it ([crystal `claudeCodeManager.ts:72`](https://github.com/stravu/crystal/blob/main/main/src/services/panels/claude/claudeCodeManager.ts), [vibe-kanban `claude/protocol.rs`](https://github.com/BloopAI/vibe-kanban/blob/main/crates/executors/src/executors/claude/protocol.rs)). It's the most reliable method, but **not usable here**. The host has to own the agent's input and draw its UI, so you lose the interactive Claude Code TUI in a tmux window.
2. **Agent lifecycle hooks or extensions.** The agent pushes events, so updates are instant and deterministic. Claude Code documents 33 hook events on 2026-12-05 ([hooks reference](https://code.claude.com/docs/en/hooks)). The useful ones are `UserPromptSubmit`, `PreToolUse`, `PostToolUse`, `PermissionRequest`, `Notification` (matchers `permission_prompt`, `elicitation_dialog`, `agent_needs_input`, `idle_prompt`, `agent_completed` and others), `Stop`, `StopFailure` and `SessionEnd`. The hook config barely changes: workmux's Claude hook file had 1 commit in the six months to 2026-12-05. Known gaps:
   - Interrupts. workmux says a working agent that produces no pane output for 10 s "typically happens when a user presses Ctrl+C", and marks it interrupted from the pane ([status-tracking guide](https://github.com/raine/workmux/blob/main/docs/src/content/docs/guide/status-tracking.mdx)). The hooks reference doesn't say whether `Stop` fires on an interrupt (unverified).
   - Dialogs dismissed with Esc. "a dialog dismissed with Esc fires no further hook" ([agent-deck `status-detection.md`](https://github.com/asheshgoplani/agent-deck/blob/main/docs/status-detection.md)).
   - Thinking before the first tool. A turn Claude starts by itself has no `PreToolUse` until its first tool call ([agent-deck `claude-status-hooks.md`](https://github.com/asheshgoplani/agent-deck/blob/main/docs/claude-status-hooks.md)).
   - Lost or late hooks. agent-deck trusts a hook sample for only 2 minutes, then falls back to the pane, and it detects "hook-lag".
   - Installation. Hooks have to be written into `~/.claude/settings.json` without breaking the user's own hooks.

   omp has the same kind of seam. workmux's omp extension subscribes to `session_start`, `input`, `agent_start`, `tool_call` and `agent_end` ([`resources/omp/extensions/workmux-status.ts`](https://github.com/raine/workmux/blob/main/resources/omp/extensions/workmux-status.ts)).
3. **Reading the screen with maintained rule manifests.** This needs no install, and it sees prompts that hooks miss. herdr, AoE, agent-deck, ccmanager and agent-manager do it. It's brittle against changes to Claude Code's UI. In the six months to 2026-12-05, herdr's `src/detect/manifests/claude.toml` had 13 commits and AoE's Claude manifest had 8. herdr checks herdr.dev for remote manifest updates for that reason. Its docs say "Unusual new agent prompts may initially show as `idle` instead of `blocked` until Herdr learns that screen shape" ([agents.mdx](https://github.com/herdrdev/herdr/blob/master/docs/next/website/src/content/docs/agents.mdx)). ccmanager adds a 1.5 s idle debounce because Claude "sometimes appears idle in terminal output while still actively processing" ([`stateDetector/claude.ts`](https://github.com/kbwo/ccmanager/blob/main/src/services/stateDetector/claude.ts)). agent-deck scores its classifier against a golden pane corpus (`internal/tmux/testdata/status_corpus`).
4. **Transcript files** (`~/.claude/projects/**.jsonl`). These are good for facts after the fact: usage limits, pending background agents, workflows, how a turn ended. agent-deck uses transcripts only to hold or veto a pane or hook verdict, and to read the `usage-limit` and `account-blocked` substates ([status-detection.md](https://github.com/asheshgoplani/agent-deck/blob/main/docs/status-detection.md)). They're a poor live signal. A pending permission prompt and a running tool should both show as a `tool_use` with no result yet. That's an inference I haven't tested.
5. **Hashing the pane output** (claude-squad). The status is `Running` if the captured pane changed in the last 500 ms tick, and `Ready` otherwise ([`session/tmux/tmux.go` `HasUpdated`](https://github.com/smtg-ai/claude-squad/blob/main/session/tmux/tmux.go), [`app/app.go`](https://github.com/smtg-ai/claude-squad/blob/main/app/app.go)). The one prompt string it checks (`"No, and tell Claude what to do differently"`) only drives auto-yes. It can't tell *needs you* from *idle*.

**What works best is a hybrid.** Hooks are the main signal. A pane check covers their gaps, through staleness or a small prompt pattern. A **focus acknowledgement** turns *needs you* into *idle* once you look at the window. workmux clears `waiting` and `done` on window focus, agent-deck moves `waiting` to `idle` "once the operator attached", and herdr keeps "a done agent visible until you view it". For the three states, Claude Code's hooks map like this. *Working*: `UserPromptSubmit`, `PreToolUse`, `PostToolUse`, `ElicitationResult`. *Needs you*: `PermissionRequest`, `Notification` with matcher `permission_prompt|elicitation_dialog|agent_needs_input`, `PreToolUse` for `AskUserQuestion` (AoE's `waiting_tools`), `Stop` and `StopFailure`, each until acknowledged. *Idle*: you've acknowledged it, or `SessionStart`.

## Per-tool notes

### workmux (Rust, MIT, 3.1k stars, v0.1.286 on 2026-12-01)

- **Model.** By default each worktree gets a tmux window. With `mode: session`, it gets a tmux session whose `windows:` each have a `name` and `panes` with a `command`. That's the same shape as the `ws` window list ([README "Multiple windows per session"](https://github.com/raine/workmux/blob/main/README.md)). Zellij is also supported.
- **Setup.** Global config is `~/.config/workmux/config.yaml`, and the project config is `.workmux.yaml`, merged with `"<global>"`. `post_create` runs before the window opens and blocks it. Pane commands run inside the window, so `pnpm install` can run where you can watch it. `files.copy` and `files.symlink` take globs, and `workmux sync-files` re-applies them. In a linked worktree with no `.workmux.yaml`, workmux falls back to the one in the main worktree (`discover_project_config` in [`src/config.rs`](https://github.com/raine/workmux/blob/main/src/config.rs)), so the file can sit untracked in the main checkout. Port isolation is only a recipe that writes `.env.local` ([monorepos guide](https://github.com/raine/workmux/blob/main/docs/src/content/docs/guide/monorepos.md)). There's no database isolation. `pre_remove` cleans up `node_modules` quickly by default.
- **Status.** Hooks only. `workmux setup` installs a Claude plugin ([`.claude-plugin/plugin.json`](https://github.com/raine/workmux/blob/main/.claude-plugin/plugin.json)) that maps `UserPromptSubmit` and `PostToolUse` to working, `Notification` with `permission_prompt|elicitation_dialog` to waiting, and `Stop` to done. A working agent with no pane output for 10 s is marked interrupted.
- **Display.** Icons in tmux window names, through the `@workmux_status` window option and `window-status-format`. Also a sidebar, a dashboard, `workmux list` and `status`, and `workmux last-done`, which jumps to and cycles through finished or waiting agents.
- **Notifications.** `notifications.desktop: [waiting, done]` with `delay_seconds`, default 1. The first `done` workmux sees doesn't notify. On macOS the notification appears under Terminal ([`src/notifications.rs`](https://github.com/raine/workmux/blob/main/src/notifications.rs)).
- **Agents.** Claude, Codex, OpenCode, Copilot, Pi, **Oh My Pi**, Gemini, Grok, Antigravity.

### agent-deck (Go, MIT, 1.4k stars, commits on 2026-12-06)

- **Model.** A TUI over tmux sessions, one agent pane each. It's very large: more than 90 internal packages, a web UI, a Mac app, "conductor" orchestration.
- **Setup.** `.agent-deck/worktree-setup.sh` at the project root, approved by sha256. It runs after `.worktreeinclude` and blocks, with a 60 s timeout you can change ([worktrees guide](https://github.com/asheshgoplani/agent-deck/blob/main/docs/guide/worktrees.md)). A destruction script runs on removal.
- **Status.** The most thorough engine found. It has a frame classifier, `tmux.ClassifyPaneFrame`, plus hooks, plus transcript holds. Claude hooks drive running and waiting and are trusted for 2 minutes. `PreToolUse` is synchronous, so its status write can't be overtaken by a later event. States are `running`, `waiting`, `idle` (after acknowledgement), `error` and `stopped`, with substates such as `background-work`, `usage-limit` and `hook-lag` ([status-detection.md](https://github.com/asheshgoplani/agent-deck/blob/main/docs/status-detection.md)).
- **Display.** A TUI list, and a notification bar in the tmux status line listing waiting sessions, where Ctrl+b 1–6 jumps to one (`notifications.*` in [config-keys.md](https://github.com/asheshgoplani/agent-deck/blob/main/docs/reference/config-keys.md)). Desktop notifications are opt-in, through a macOS banner or cmux.
- **omp.** Built in, verified against omp v17.3.8, but its status is read only from the pane (`⟨esc⟩` footer, `Allow tool:` dialog) ([docs/tools/omp.md](https://github.com/asheshgoplani/agent-deck/blob/main/docs/tools/omp.md)).

### agent-of-empires (Rust, MIT, 5.3k stars, commits on 2026-12-06)

- **Model.** Plain tmux sessions you can `tmux attach` to, plus a TUI, a web dashboard, and Docker sandboxes. Its README says it's "inspired by agent-deck".
- **Setup.** `.agent-of-empires/config.toml` with `on_create` (a failure rolls back creation, and the TUI offers "Create without setup"), `on_launch` and `on_destroy`, behind a trust prompt. Global and profile hooks also exist ([repo-config guide](https://github.com/agent-of-empires/agent-of-empires/blob/main/docs/guides/repo-config.md)).
- **Status.** Rule manifests per agent in `src/tmux/detect/manifests/*.toml`, where a hook file counts as one rule (`region = "hook"`). Claude's hooks are in [`assets/agents/claude.toml`](https://github.com/agent-of-empires/agent-of-empires/blob/main/assets/agents/claude.toml). `PreToolUse` maps to running, except `AskUserQuestion`, which maps to waiting. `Notification` with `permission_prompt|elicitation_dialog|agent_needs_input` maps to waiting, and `Stop` maps to **idle**, so a finished turn doesn't count as *needs you*. An `omp.toml` manifest exists.
- **Display and notifications.** TUI and web. `[status_hooks] on_waiting` and `on_error` run shell commands with `AOE_OLD_STATUS` and `AOE_NEW_STATUS`. Web push and sounds are also available.

### herdr (Rust, Apache-2.0, 54k stars, commits on 2026-12-05)

- **Model.** Its own multiplexer: a background server, with workspaces, tabs and panes, and tmux-style prefix keys. The original processes don't survive a server or machine restart, though supported agents can resume. Worktrees can be created from the sidebar.
- **Setup and layout.** Only through plugins (`[[events]] on = "worktree.created"`, actions) or the socket API ([plugins.mdx](https://github.com/herdrdev/herdr/blob/master/docs/next/website/src/content/docs/plugins.mdx)).
- **Status.** Reads the screen through manifests ([`src/detect/manifests/claude.toml`](https://github.com/herdrdev/herdr/blob/master/src/detect/manifests/claude.toml)). Its Claude integration hook reports only the session identity. Remote manifest updates, local overrides, and `herdr agent explain` to debug a wrong state. Blocked detection is deliberately strict.
- **Display and notifications.** State rolls up from pane to tab to workspace in the sidebar, with toasts, system notifications and sounds. omp reports its own state through herdr's integration extension.

### claude-squad (Go, AGPL-3.0, 8.9k stars, commits on 2026-11-13)

A TUI over tmux sessions, with one program per instance and a worktree per instance. It has no setup hooks. Its states are `Running`, `Ready`, `Loading` and `Paused` ([`session/instance.go`](https://github.com/smtg-ai/claude-squad/blob/main/session/instance.go)), detected by hashing the pane output (method 5). There are no notifications.

### ccmanager (TypeScript, MIT, 1.3k stars, last default-branch commit 2026-10-27)

ccmanager uses its own PTY and says "No tmux dependency" in its README. On restart it re-runs each session's command, and neither the terminal output nor the conversation is restored ([README](https://github.com/kbwo/ccmanager/blob/main/README.md)). That fails the requirement to survive closing the terminal. It reads the screen per agent (`src/services/stateDetector/*.ts`). Its features worth noting are status-change hooks, non-blocking worktree hooks, `.worktreeinclude`, and copying Claude session data into a new worktree.

### uzi (Go, MIT, last commit 2025-06-04)

uzi is stale, so it fails the three-month rule. Its status scrapes the pane for `"esc to interrupt"` or `"Thinking"` ([`cmd/ls/ls.go`](https://github.com/devflowinc/uzi/blob/main/cmd/ls/ls.go)). Worth noting: `uzi.yaml` gives each worktree's dev server a free port from `portRange` through `$PORT`.

### agent-manager (Go, Apache-2.0, commits on 2026-12-06)

A tmux TUI on a private server (`tmux -L agentmgr`). Status rules ship in the binary for 14 CLIs, Oh My Pi among them. A global `hooks.toml` covers events like `session_state` and `notification`. There's no per-repo setup and no window layout.

## Agents and omp

omp is [can1357/oh-my-pi](https://github.com/can1357/oh-my-pi) (MIT, commits on 2026-12-06). Ticket 03 covers it in depth. Several tools already support it: workmux through an extension, herdr through an integration extension that reports state over its socket, agent-deck through pane patterns, AoE through a pane manifest, and agent-manager through built-in rules. omp's extension API emits `agent_start`, `tool_call`, `tool_execution_start` and `agent_end`, so a `ws` status seam built on "agent pushes events to `ws`" works for both Claude Code and omp.

## Features worth copying into `ws`

1. **Status written by hooks, displayed in tmux** (workmux). A `ws status set <state>` command called from Claude Code hooks (and an omp extension) sets a tmux user option such as `@ws_status`. `ws` adds it to `window-status-format` and the status bar, and clears *needs you* when the window gets focus.
2. **A staleness fallback** (workmux). If a session reads *working* but its pane hasn't changed for N seconds, treat it as interrupted, which ends up as *idle*.
3. **A list of who needs you, with jump keys** (agent-deck's notification bar; workmux `last-done`). `ws list` and a picker sorted by *needs you* first, plus a key to jump to the session that most recently started needing you.
4. **Debounced macOS notifications** (workmux `delay_seconds`; herdr's terminal-notifier with osascript fallback). Don't notify for a state that lasts under about 1 s, or for the first state `ws` sees after it starts.
5. **Hook install, status and heal commands that keep the user's own hooks** (agent-deck `hooks install` and `status`; workmux `setup`).
6. **Status-change hooks** (AoE `on_waiting`, ccmanager): user commands run on each transition.
7. **Setup in a window you can watch** (workmux pane commands) instead of blocking hooks. Also "Create without setup" when setup fails (AoE).
8. **Copying ignored files** (`.worktreeinclude` in agent-deck, ccmanager and Conductor; `files.copy` and `files.symlink` in workmux).
9. **A base port per workspace** (Conductor's `CONDUCTOR_PORT` plus 10 ports; uzi's `portRange` and `$PORT`). Ticket 05 covers this.
10. **Debugging a wrong status** (herdr `agent explain`), and a golden pane corpus to test any pane fallback against (agent-deck).
