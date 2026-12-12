# How session status works

Type: grilling
Status: resolved

## Question

How should `ws` detect, combine, show and notify session status (*working*, *needs you*, *idle*) for every Claude pane?

- **Signals.** Which Claude Code hooks map to which state. Whether Claude's own OSC 7501 output can be read through tmux. A no-output fallback for interrupts. Checking against `claude agents --json`. Acknowledging *needs you* when you focus the pane.
- **States.** Whether to keep Rex's reasons for being blocked (permission, question, sign-in) and an *error* state, and how status clears itself.
- **Combining.** How several Claudes in one workspace (up to 6 today) roll up into one workspace status.
- **Display.** A marker in each tmux window name, and a "needs you" list in the status bar with jump keys.
- **Notifications.** Delayed, and skipped for the pane you're looking at. terminal-notifier with an osascript fallback.
- **The agent seam.** A `ws` command that Claude's hooks and a future omp extension both call.

Inputs: tickets 02 and 03, and the resolution of ticket 06.

## Answer

**Every Claude pane has its own status, set by Claude Code hooks, checked against `claude agents --json`, and shown in tmux's window list and status bar.**

**States:**
- *working*, *needs you*, *done* or *idle*, per pane.
- *needs you* always carries a reason: approval (`!`), question (`?`) or a failed turn (`✗` with `rate limit`, `sign-in`, `billing` and so on). Only answering clears it. A failed turn is a reason, not a fifth state.
- *done*: a turn finished while you weren't looking. Focusing the pane turns it *idle*.
- Roll-up: a session's status, and so a task's, is its most urgent pane's, in the order *needs you*, *done*, *working*, *idle*. A count shows when several panes need you.

**Signals:**

| Hook | Status |
|---|---|
| `UserPromptSubmit`, `PostToolUse` | working |
| `PreToolUse` for `AskUserQuestion` | needs you (question) |
| `PermissionRequest` | needs you (approval), the moment Claude asks |
| `Notification` with `permission_prompt` or an elicitation type | needs you. A backup only: it fires about 6 s late |
| `Stop` | done, or idle if you're looking at the pane |
| `StopFailure` | needs you (failed turn, with the `error` value as the reason) |
| `SessionStart` | idle |
| `SessionEnd` | removes the pane's status |
| `idle_prompt`, `SubagentStop`, auth notifications | ignored |

- **Checking:** on every status-bar redraw (the interval drops from 15 s to 5 s), `ws` reads `claude agents --json`, which takes 0.1 s. It matches each Claude's `pid` to a tmux pane and corrects any status the hooks got wrong. This is what catches an Esc interrupt, which fires no hook.
- **Seeing:** tmux focus events go on, and tmux's pane- and session-change hooks mark a *done* pane *idle* once you look at it.
- OSC 7501 is dropped. The docs don't describe it, and nothing depends on it.

**Display:**
- An icon in front of each entry in the tmux window list, drawn by `window-status-format` from a tmux option that `ws` keeps up to date. The icons are a spinner for working, `!`, `?`, `✗` and `✓`. `ws` never renames windows.
- The right of the status bar names the sessions waiting on you, *needs you* first, then oldest first. `prefix + N` jumps to the one waiting longest, and `prefix + L` jumps back. `prefix + 1`–`9` stay tmux's window keys.
- `ws pick` is a Bubble Tea and Lip Gloss app in a tmux popup, grouped *needs you*, *done*, *working*, *idle*, with a task's workspaces together. Its layout is for [How the workspace list looks and behaves](11-workspace-list.md).

**Notifications:**
- They fire for *needs you* and *done*, after about 2 s.
- None for the pane you're looking at while the terminal is in front, and none for the first state `ws` sees after it starts.
- They sit behind a Go notifier interface. Only the macOS backend is built for now: `terminal-notifier` from Homebrew, which jumps to the pane on click, with `osascript` as the fallback. Linux (`notify-send`) can follow when it's needed.

**The agent seam:**
- `ws install-hooks` writes the status hooks into `~/.claude/settings.json`, so every Claude reports, whether in a repo, a task folder or a window opened by hand. No repo's committed settings change.
- Each hook calls one `ws` status command that finds its pane through `$TMUX_PANE`. A future omp extension calls the same command.

**tmux stays.** A multiplexer of our own was weighed again and kept out of scope. It would mean months of terminal emulation before matching tmux, and restore after restart gets no easier. Full control of the UI comes from Bubble Tea apps, in the popup and in an optional sidebar pane.

**Prior art:** workmux (hooks into a window option, clearing on focus), forestui (icons), agent-deck (a named queue in the status bar), herdr (the four states, roll-up, notifier fallback), T3 Code ("send and go to next").

**Facts found, 2026-12-06:**
- 24 interactive Claudes were running across 13 tmux sessions of 3–9 windows each.
- `claude agents --json` takes 0.1 s and gives `pid`, `cwd`, `sessionId`, `name` and `status`. When a session is waiting, the docs add `waitingFor`: `permission prompt`, `input needed`, `sandbox request`, `worker request` or `dialog open`.
- `~/.tmux.conf` sets almost nothing: `status-interval` is 15 and `focus-events` is off.
- No notifier is installed.
- Claude Code hook behaviour comes from [hooks](https://code.claude.com/docs/en/hooks) and [agent view](https://code.claude.com/docs/en/agent-view). Still unverified: whether any hook fires when a permission dialog is dismissed with Esc, and whether `PermissionRequest` fires when auto mode's classifier approves.
