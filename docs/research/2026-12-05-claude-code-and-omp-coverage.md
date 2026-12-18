# What Claude Code and omp already cover, and what's left for ws

Researched 2026-12-05 against Claude Code **2.1.337** (`claude --version` on this machine), the official docs at code.claude.com (fetched the same day as `.md`), and oh-my-pi (`can1357/oh-my-pi`, release v19.4.5 of 2026-12-05). The comparison is with `ws` on branch `ws` at `~/worktrees/ws/ws` and the config at `~/.config/ws/config.toml`. Part of the ws-next map, ticket 03.

## Summary

Claude Code now handles worktrees end to end for its own sessions. It creates them, copies ignored files into them, cleans them up, resumes across them, and runs sessions in the background. But its layout is fixed: worktrees go under `<repo>/.claude/worktrees/<name>` on a branch called `worktree-<name>`. It has no hook that runs after a git worktree is created. It has nothing for ports, databases or tmux window layouts. So it doesn't replace `ws`'s main job: worktree, setup and a tmux session with named windows.

What it does replace is status detection. `claude agents --json` is the documented way to read session state from a script. It lists every live session, interactive ones included, with `status` set to `busy`, `waiting` or `idle`, and `waitingFor` saying why a session is waiting. Those three values are the map's *working*, *needs you* and *idle*. I checked this on this machine: the interactive sessions running in `~/worktrees/backend/*` tmux windows appear with `busy` or `idle`. Hooks give the same three states as push events if `ws` wants the tmux window to change without polling. A short shell script, using the inherited `$TMUX_PANE` plus `tmux set-option` and `osascript`, covers the window marker and the macOS notification.

omp ("oh-my-pi") is real, MIT-licensed and very active. It calls itself a fork of Mario Zechner's Pi. Its hooks are in-process TypeScript extensions rather than shell commands, but they include `agent_start`, `agent_end` and `tool_approval_requested`. Its terminal title already shows three states: a spinner while working, `>` when it's your turn, `!` when it's waiting on you. An agent seam in `ws` is feasible: for Claude, read `claude agents --json` or hooks; for omp, read the title or an extension.

## Claude Code worktree features

### `claude --worktree` / `-w`

- **Location and naming.** `claude --worktree feature-auth` creates `<repo>/.claude/worktrees/feature-auth/` on a new branch `worktree-feature-auth`. With no name, Claude makes one up, such as `bright-running-fox`. If a worktree with that name already exists, Claude opens it instead of creating a new one ([worktrees](https://code.claude.com/docs/en/worktrees)).
- **Base.** `worktree.baseRef` accepts only `"fresh"` (the default, `origin/<default-branch>`, fetched if older than 24 hours) or `"head"`. You can't set it to a branch name ([worktrees § Choose the base branch](https://code.claude.com/docs/en/worktrees); [settings-reference § worktree.baseRef](https://code.claude.com/docs/en/settings-reference)). `--worktree "#1234"` or a PR or MR URL checks out that PR's head into `.claude/worktrees/pr-1234`.
- **Setup.** Claude runs no setup step. The docs say to "ask Claude to install dependencies, or run your project's setup yourself". Three features help:
  - `.worktreeinclude` (`.gitignore` syntax) copies matching gitignored files, such as `.env` or certificates, into every worktree Claude creates with git.
  - `worktree.symlinkDirectories` (for example `["node_modules"]`) symlinks directories from the main checkout.
  - `worktree.sparsePaths` sets up a sparse checkout.

  ([worktrees § Copy gitignored files](https://code.claude.com/docs/en/worktrees); [settings-reference § worktree](https://code.claude.com/docs/en/settings-reference).) Not verified: whether a symlinked `node_modules` works for pnpm workspaces when worktrees are on different branches with different lockfiles. It probably doesn't when dependencies differ.
- **The `WorktreeCreate` hook doesn't run after creation; it replaces it.** The hook gets `{name}` and has to create the directory itself and print its path. When the hook is set, `.worktreeinclude` isn't processed. This is how you would put worktrees somewhere else, for example `~/worktrees/<repo>/<name>`. Claude has no hook that runs *after* a git worktree is created ([hooks § WorktreeCreate](https://code.claude.com/docs/en/hooks)).
- **`--tmux`** "Create a tmux session for the worktree. Requires `--worktree`. Uses iTerm2 native panes when available; pass `--tmux=classic` for traditional tmux" ([cli-reference](https://code.claude.com/docs/en/cli-reference); also in local `claude --help`). Not verified: the docs don't say how the tmux session is named or laid out, and I didn't start a session to find out. Nothing suggests it supports configured named windows. With `--tmux` the session is *not* isolation-enforced, and a WorktreeCreate hook from a *plugin* doesn't run ([worktrees § How Claude Code enforces isolation](https://code.claude.com/docs/en/worktrees); [hooks § WorktreeCreate](https://code.claude.com/docs/en/hooks)).
- **Isolation.** A session started with `--worktree` (without `--tmux`) or moved with EnterWorktree can't edit files in, or run git commands against, the main checkout ([worktrees § How Claude Code enforces isolation](https://code.claude.com/docs/en/worktrees)).

### EnterWorktree and ExitWorktree tools

- EnterWorktree creates a worktree mid-session and switches into it, or switches into an existing one when given a `path`. Paths outside `.claude/worktrees/` ask for approval. From inside a worktree session, it can switch only to other worktrees under `.claude/worktrees/` ([tools-reference § EnterWorktree](https://code.claude.com/docs/en/tools-reference)).
- ExitWorktree returns to the original directory. With `discard_changes: true` it can also remove the worktree.
- The transcript moves with the session. `${CLAUDE_PROJECT_DIR}` in hooks stays at the launch root, while the hook's `cwd` input follows the worktree ([worktrees § Ask Claude to create a worktree](https://code.claude.com/docs/en/worktrees); [§ Transcript location](https://code.claude.com/docs/en/worktrees)).
- If `permissions.blockWritesOutsideWorkingDirectories` is on, Claude Code removes both tools.

### Cleanup

These rules come from [worktrees § Clean up worktrees](https://code.claude.com/docs/en/worktrees) and [§ Clean up subagent and background-session worktrees](https://code.claude.com/docs/en/worktrees).

- **When you exit an interactive `--worktree` session:**
  - If the worktree is clean and the session is unnamed, Claude removes the worktree and its branch automatically.
  - If the session is named or the worktree has work in it, Claude asks whether to keep or remove it.
  - If another session is still in the worktree, Claude keeps it.
  - Gitignored files don't count as work, so `.env` can be lost when Claude removes a worktree.
- **`-p` runs** never clean up, and leave a git worktree lock behind until a later sweep releases it.
- **Subagent and background-session worktrees** are swept once they're older than `cleanupPeriodDays`, unless they hold work.
- **Worktrees you made yourself** with `git worktree add` outside `.claude/worktrees/`, which includes everything `ws` creates, are never touched.

### Background sessions (agent view)

`claude --bg` and `claude agents` run sessions under a supervisor process. They survive closing the terminal, and you reattach with `claude attach <id|name>`. `claude rm <id>` deletes a session and its Claude-made worktree ([agent-view](https://code.claude.com/docs/en/agent-view)). This does part of tmux's persistence job, but only for the Claude process. It doesn't cover the `editor` and `terminal` windows from `ws`'s config.

## Session state: built-in signals

### `claude agents --json` (polling; verified locally)

The docs call this "the supported way to read session state from outside Claude Code, for example from a status bar" ([agent-view § Read session state from a script](https://code.claude.com/docs/en/agent-view)). It prints every live session, interactive and background. `claude agents --help` on 2.1.337 says it "works without a terminal".

| Field | Meaning | Maps to |
|---|---|---|
| `status` (while the process is alive) | `busy` / `waiting` / `idle` | working / needs you / idle |
| `waitingFor` (when `waiting`) | `permission prompt`, `input needed`, `sandbox request`, `worker request`, `dialog open` | why it needs you |
| `state` (background sessions only) | `working`, `blocked`, `done`, `failed`, `stopped` | `blocked` = needs you |
| `cwd`, `kind`, `startedAt`, `sessionId`, `name`, `pid`, `id` | identity | join on `cwd` = `worktree_path` |

Checked on this machine: the command returned 26 entries. The interactive entries had the keys `cwd, kind, name, pid, sessionId, startedAt, status`, and their `cwd` values were `ws` worktree paths such as `~/worktrees/api/tidy-config`. `status` was `busy` or `idle`, and I saw no `waiting` entries at the time. `claude daemon status` still read `not running` afterwards, so a `--json` call doesn't start the supervisor.

Caveats for `ws`:

- **More than one session per worktree.** I saw five sessions with `cwd` `~/worktrees/api/bench`. `ws` has to combine them, for example "needs you" if any session is waiting.
- **`cwd` follows the session.** It changes with `/cd` and EnterWorktree, so a session can leave its workspace's directory.
- **No tmux pane in the output.** The internal file `~/.claude/sessions/<pid>.json` has a `tmux` field (for example `"api/lint-hooks:@12.%12"`), but it's undocumented. Don't depend on it.
- **`idle` covers both "finished, your turn" and "never prompted".** If `ws` wants *finished but unseen* to count as needs-you, it has to track that itself, for example by noting when a session goes from `busy` to `idle`.

### Terminal title and built-in notifications

- **Status glyph in the title.** Claude Code puts a status glyph at the start of the terminal title in terminals that don't implement OSC 7501. Inside tmux, it checks tmux for OSC 7501 support instead of the outer terminal ([terminal-config § See session status in your terminal](https://code.claude.com/docs/en/terminal-config)). Every `claude` pane's `#{pane_title}` showed `✳ <session title>`, busy sessions included, so I couldn't match glyphs to states. The docs don't say which glyph means which state. Not verified, and not a reliable signal.
- **Built-in notifications.** `preferredNotifChannel` (`auto`, `terminal_bell`, `iterm2`, `kitty`, `ghostty`, ...) sends Claude's own notification. Inside tmux it needs `set -g allow-passthrough on`, or `all` on tmux 3.4 and later so that panes you're not looking at can send it. This machine runs tmux 3.8 with `allow-passthrough` **off** ([settings-reference § preferredNotifChannel](https://code.claude.com/docs/en/settings-reference); [hooks § Get terminal notifications inside tmux](https://code.claude.com/docs/en/hooks)).

## Hooks that signal the three states

Every hook gets these common fields on stdin: `session_id`, `prompt_id`, `transcript_path`, `cwd`, `permission_mode`, `effort`, `hook_event_name`. A command hook "inherits the parent environment", so `$TMUX_PANE` is there when Claude runs in a tmux pane ([hooks § Common input fields](https://code.claude.com/docs/en/hooks); hooks.md line "A hook process inherits the parent environment").

| State | Event (matcher) | Extra payload | When it fires |
|---|---|---|---|
| working | `UserPromptSubmit` | `prompt`, `session_title?` | A prompt is submitted. Also fires for `/loop` ticks, background subagents reporting back, and messages from other sessions |
| working (again) | `PostToolUse` | `tool_name`, `tool_input`, `tool_response`, `tool_use_id` | After a tool runs. Use it to go from needs-you back to working once a permission is approved |
| needs you | `PermissionRequest` (tool-name matcher) | `tool_name`, `tool_input`, `permission_suggestions?` | **Immediately**, when Claude is about to ask for permission |
| needs you | `PreToolUse` with matcher `AskUserQuestion` (also `ExitPlanMode`) | `tool_name`, `tool_input`, `tool_use_id` | Claude is about to ask you a multiple-choice question or present a plan |
| needs you | `Notification` with `permission_prompt`, `elicitation_dialog`, `elicitation_url_dialog` or `agent_needs_input` | `message`, `title?`, `notification_type` | Only after about 6 seconds with no typing, so it's "you seem away". Good for the macOS notification, too late for the status marker |
| idle | `Stop` | `stop_hook_active`, `last_assistant_message`, `background_tasks[]`, `session_crons[]` | Claude finished responding. **Doesn't fire on a user interrupt (Esc).** A non-empty `background_tasks` means the session is paused while background work runs, not finished |
| idle (error) | `StopFailure` (matcher on `error`) | `error`, `error_details?`, `last_assistant_message?` | The turn ended on an API error such as a rate limit |
| idle (long) | `Notification` with `idle_prompt` | `message`, `notification_type` | About 60 seconds after Claude finishes, if you haven't typed and nothing is running in the background |
| gone | `SessionEnd` (`clear`, `resume`, `logout`, `prompt_input_exit`, `other`) | `reason` | The session ends. Default time limit 1.5 seconds |
| started | `SessionStart` (`startup`, `resume`, `clear`, `compact`, `fork`) | `source`, `model?`, `session_title?` | The session starts or resumes |

Sources: [hooks](https://code.claude.com/docs/en/hooks), sections SessionStart, UserPromptSubmit, PermissionRequest, PreToolUse, Notification, Stop, StopFailure and SessionEnd. Three hook features matter here:

- **`async: true`** (command hooks only) runs the hook without blocking Claude.
- **`terminalSequence`** in a hook's JSON output makes Claude write an allowlisted OSC sequence (0, 1 or 2 for titles; 9, 99 or 777 for notifications; or BEL) on the hook's behalf. It works only from hooks that aren't async.
- **Hooks that block.** `UserPromptSubmit` has a 30-second default time limit and holds up the prompt until it finishes, so keep it fast or async.

**Gap:** an Esc interrupt fires no event, so a hook-driven state stays at "working". Fix it by reconciling with `claude agents --json` when listing, or at the next `UserPromptSubmit` or `Stop`.

### Sketch: one script, registered on several events

```bash
#!/usr/bin/env bash
# ~/.config/ws/hooks/claude-state.sh <working|needs-you|idle|gone>
# Sets a per-window tmux option and notifies on needs-you. Reads hook JSON on stdin.
state="$1"; input=$(cat)
[ -n "$TMUX_PANE" ] || exit 0          # not in tmux: nothing to mark
if [ "$state" = gone ]; then
  tmux set-option -w -u -t "$TMUX_PANE" @agent_state
else
  tmux set-option -w -t "$TMUX_PANE" @agent_state "$state"
fi
if [ "$state" = needs-you ]; then
  where=$(tmux display -p -t "$TMUX_PANE" '#{session_name}')
  msg=$(jq -r '.message // .tool_name // "Claude needs you"' <<<"$input")
  osascript -e "display notification \"${msg//\"/}\" with title \"$where\"" &
fi
exit 0
```

```jsonc
// ~/.claude/settings.json (sketch, not applied)
{ "hooks": {
  "UserPromptSubmit":  [{ "hooks": [{ "type": "command", "async": true, "command": "~/.config/ws/hooks/claude-state.sh working" }]}],
  "PostToolUse":       [{ "hooks": [{ "type": "command", "async": true, "command": "~/.config/ws/hooks/claude-state.sh working" }]}],
  "PermissionRequest": [{ "hooks": [{ "type": "command", "async": true, "command": "~/.config/ws/hooks/claude-state.sh needs-you" }]}],
  "PreToolUse":        [{ "matcher": "AskUserQuestion|ExitPlanMode",
                          "hooks": [{ "type": "command", "async": true, "command": "~/.config/ws/hooks/claude-state.sh needs-you" }]}],
  "Stop":              [{ "hooks": [{ "type": "command", "async": true, "command": "~/.config/ws/hooks/claude-state.sh idle" }]}],
  "StopFailure":       [{ "hooks": [{ "type": "command", "async": true, "command": "~/.config/ws/hooks/claude-state.sh idle" }]}],
  "SessionEnd":        [{ "hooks": [{ "type": "command", "command": "~/.config/ws/hooks/claude-state.sh gone" }]}]
}}
```

The status bar or window name reads that option, for example `set -g window-status-format '#I:#W#{?#{==:#{@agent_state},needs-you}, ●,}#{?#{==:#{@agent_state},working}, …,}'`. A `ws list` or picker can read the same option with `tmux show -wv -t <session>:claude @agent_state`, or skip hooks altogether and join `claude agents --json` on `cwd`.

Not tested; it's a sketch:

- `tmux set-option -w -t <pane-id>` resolves to that pane's window. That's standard tmux behaviour, but I didn't check it against 3.8.
- `osascript display notification` is the documented macOS example ([hooks-guide](https://code.claude.com/docs/en/hooks-guide)). macOS shows these notifications as coming from Script Editor, which I didn't verify.
- `rename-window` would also work, but it turns off `automatic-rename` for that window. That setting is on here.

## Listing and resuming sessions across worktrees

These come from [sessions](https://code.claude.com/docs/en/sessions).

- **Storage.** Transcripts are stored per project directory. `claude --continue` reopens the most recent session in the current directory.
- **Picker.** The `claude --resume` and `/resume` picker shows the current worktree by default. `Ctrl+W` widens it to every worktree of the repo, `Ctrl+A` to every project, and `Ctrl+B` filters to the current branch. Picking a session from another worktree of the same repo resumes it *in place*, in its own worktree.
- **By name or ID.** `claude --resume <name>` resolves across the repo's worktrees. `claude --resume <session-id>` works from any directory: it looks in the current project and its worktrees first, then every other project.
- **Defaults.** Unnamed interactive sessions get a display name such as `bench-f7`, which isn't a resume handle, and a generated title, which is.
- **Live sessions across all projects.** `claude agents` and `claude agents --json` list them, as described above.

So Claude Code covers finding and resuming the *conversation* in any worktree. `ws resume` remains the thing that recreates the tmux session and its windows for a workspace. Claude has no idea of "the editor and terminal windows that go with this worktree".

## omp (oh-my-pi)

- **What it is.**
  - Repo: [`can1357/oh-my-pi`](https://github.com/can1357/oh-my-pi), described as "Coding agent with the IDE wired in. Built by Stencil Labs.", MIT-licensed.
  - Activity: about 40.6k stars; the latest release is v19.4.5 (2026-12-05) and the last push was 2026-12-06 (`gh repo view`, `gh api releases/latest`).
  - Lineage: the README says "omp is a fork of [Pi](https://github.com/badlogic/pi-mono) by Mario Zechner". GitHub doesn't record it as a fork (`isFork: false`).
  - Install: the command is `omp`, and state lives in `~/.omp`.
- **Hooks and events.** These are in-process TypeScript extensions or hook factories, not shell commands ([docs/hooks.md](https://github.com/can1357/oh-my-pi/blob/main/docs/hooks.md), [docs/extensions.md](https://github.com/can1357/oh-my-pi/blob/main/docs/extensions.md)). Each is a module that default-exports `(pi) => { pi.on(event, handler) }`, and `pi.exec()` can run shell commands, so it can call the same `claude-state.sh`. Discovery paths are `<cwd>/.omp/hooks/pre|post/*.ts` plus configured extension paths. The events that matter here:
  - working: `agent_start`, `turn_start`, `before_agent_start`, `input`.
  - needs you: `tool_approval_requested` and `tool_approval_resolved` (emitted only when an approval handler is registered), `plan_review_requested`, and `tool_call` for the `ask` tool. Not verified: that the tool is named `ask`. The docs page is `docs/tools/ask.md`.
  - idle: `agent_end`, `turn_end`, `session_stop`.
  - session: `session_start`, `session_shutdown`.
- **Built-in status in the title.** The `tui.titleState` setting (default `true`): "Show the agent run state in the terminal title's separator — an animated spinner while working ..., `>` when it's your turn, `!` when the agent is waiting on you" ([docs/settings.md](https://github.com/can1357/oh-my-pi/blob/main/docs/settings.md)). That's the three states with no code, readable from tmux's `#{pane_title}`. Not verified: whether tmux passes the title through unchanged.
- **Notifications.** There are `ask.notify` and `pty.notify` settings. Not verified: how they're delivered on macOS.
- **Worktrees.**
  - `omp worktree add|list|clear` (alias `wt`) creates a worktree at an explicit path and runs git's `post-checkout` hook ([docs/cli-reference.md](https://github.com/can1357/oh-my-pi/blob/main/docs/cli-reference.md); `packages/coding-agent/src/cli/worktree-cli.ts`).
  - With `worktree.clone`, every ignored file, `node_modules` and `.env` included, is carried into the new worktree as an independent copy.
  - `task` subagents get their own isolated worktrees.
- **Sessions.**
  - Sessions are stored per cwd under `~/.omp/agent/sessions/<encoded-cwd>/`.
  - `omp --resume` and `/resume` include other worktrees of the repo by default (`session.worktreeScope`: `repo` or `directory`). `--continue`, `--resume [id]` and `--session-id` exist.
  - Not found in the docs: a cross-session live status list like `claude agents --json`. Agent Hub covers only one session's subagents ([docs/agent-hub.md](https://github.com/can1357/oh-my-pi/blob/main/docs/agent-hub.md)). This absence is unverified.

What this means for the agent seam: `ws` should take session state from a small per-agent adapter.

- **Claude:** `claude agents --json`, or the hook script above.
- **omp:** an extension that runs the same `claude-state.sh` through `pi.exec()` on `agent_start`, `tool_approval_requested` and `agent_end`, or parses the `>` and `!` in the title.

Both can write the same tmux `@agent_state` window option, so the display side doesn't need to know which agent is running.

## Conclusion: what's redundant and what's still ws's job

| ws responsibility | Claude Code covers it? | Verdict |
|---|---|---|
| Create a worktree at `~/worktrees/<repo>/<name>` on branch `<name>` from `default_base_ref` | Only in its own layout (`.claude/worktrees/<name>`, branch `worktree-<name>`, base `fresh` or `head` only). A WorktreeCreate hook could rebuild `ws`'s layout, but then `.worktreeinclude` is skipped | **Still ws** (or a WorktreeCreate hook that `ws` provides) |
| Per-repo setup (`mise trust`, `pnpm install`, cert) | No hook that runs after a git worktree is created. A synchronous SessionStart holds up the first prompt; an async one has no visible window | **Still ws** |
| Run setup in a window you can watch, without blocking | No | **Still ws** |
| Copy ignored files (`.env`, certs) | `.worktreeinclude`, only for worktrees Claude creates | **Still ws** for `ws` worktrees. Copy the `.worktreeinclude` idea and format |
| Slow `pnpm install` | `worktree.symlinkDirectories` (pnpm safety unverified). omp's clone-first copies `node_modules` | **Still ws**. Features to copy, not adopt |
| Port clashes, shared local database | No (omp: no either) | **Still ws** |
| tmux session with configured named windows, reattach, fast switching | `--tmux` makes a tmux session for a worktree; layout and naming not documented, and no named windows found. Background sessions persist only the Claude process | **Still ws** |
| Detect working / needs you / idle | **Yes**: `claude agents --json` (`status`, `waitingFor`) and hooks (`UserPromptSubmit`, `PermissionRequest`, `Stop`, `Notification`) | **Redundant**. `ws` only reads it |
| Show status in the list, picker, status bar or window name | Only in Claude's own agent view, and as a title glyph whose meaning by state isn't documented | **Still ws**, but thin: join `claude agents --json` on `cwd`, or read a tmux option set by hooks |
| macOS notification when a session needs you | Built in (`preferredNotifChannel`), but needs tmux passthrough (off here) and fires only when you seem away. A one-line `osascript` Notification hook works anywhere | **Mostly redundant**. It's config, which `ws` could install or document |
| Find and resume a *conversation* across worktrees | **Yes**: `--resume` picker with `Ctrl+W`/`Ctrl+A`, resume by name across worktrees, `--resume <id>` from anywhere | **Redundant** |
| `ws resume` (recreate the tmux session and windows for a workspace) | No | **Still ws** |
| `ws remove` and pruning merged or stale workspaces | Cleans only worktrees Claude created, at exit or by the sweep | **Still ws** |
| Agent seam for omp | omp has its own events and a three-state title | **Still ws** (a small adapter) |

Bottom line: Claude Code (2.1.337) makes `ws`'s *status detection* and *conversation resume* redundant, and gives `ws` ideas worth copying (`.worktreeinclude`, symlinked dependency directories, omp's clone-first copies of ignored files). It doesn't cover the parts `ws` exists for: a worktree in `ws`'s layout, per-repo setup run in a window you can watch, ports and databases, and a tmux session with named windows that you can reattach. Using `claude --worktree --tmux` on its own would lose the editor and terminal windows, the per-repo hooks and the worktree layout.

## Sources

- Local: `claude --version` → `2.1.337 (Claude Code)`; `claude --help`; `claude agents --help`; `claude agents --json` (run read-only, 2026-12-05); `claude daemon status`; `tmux -V` → 3.8; `tmux show -gv allow-passthrough` → off.
- Claude Code docs, fetched 2026-12-05: [worktrees](https://code.claude.com/docs/en/worktrees), [hooks](https://code.claude.com/docs/en/hooks), [hooks-guide](https://code.claude.com/docs/en/hooks-guide), [cli-reference](https://code.claude.com/docs/en/cli-reference), [settings-reference](https://code.claude.com/docs/en/settings-reference), [sessions](https://code.claude.com/docs/en/sessions), [agent-view](https://code.claude.com/docs/en/agent-view), [terminal-config](https://code.claude.com/docs/en/terminal-config), [tools-reference](https://code.claude.com/docs/en/tools-reference), [env-vars](https://code.claude.com/docs/en/env-vars), [CHANGELOG](https://github.com/anthropics/claude-code/blob/main/CHANGELOG.md).
- omp: [README](https://github.com/can1357/oh-my-pi/blob/main/README.md), [docs/hooks.md](https://github.com/can1357/oh-my-pi/blob/main/docs/hooks.md), [docs/extensions.md](https://github.com/can1357/oh-my-pi/blob/main/docs/extensions.md), [docs/settings.md](https://github.com/can1357/oh-my-pi/blob/main/docs/settings.md), [docs/cli-reference.md](https://github.com/can1357/oh-my-pi/blob/main/docs/cli-reference.md), [docs/agent-hub.md](https://github.com/can1357/oh-my-pi/blob/main/docs/agent-hub.md), [docs/session-switching-and-recent-listing.md](https://github.com/can1357/oh-my-pi/blob/main/docs/session-switching-and-recent-listing.md), `packages/coding-agent/src/cli/worktree-cli.ts`.
- ws: `docs/superpowers/specs/2026-03-12-ws-restructure-design.md`, `command/*.go`, `~/.config/ws/config.toml`.
