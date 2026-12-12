# What Claude Code and omp already cover

Type: research
Status: resolved

## Question

What do Claude Code's own worktree features and hooks cover today, what would omp offer, and what does that leave for `ws` to do?

- Claude Code worktree features: `claude --worktree` and the EnterWorktree and ExitWorktree tools. Where worktrees are created, how they're named, whether setup runs, and how cleanup works.
- Claude Code hooks that could signal the three session states, such as Notification and Stop. What each one carries, and whether one shell script per hook can set a tmux window name or status, or send a macOS notification.
- Any way Claude Code lists or resumes sessions across worktrees.
- omp (oh-my-pi): confirm what it is, and whether it has comparable hooks or events for detecting status.
- Conclude with which parts of `ws` Claude Code now makes redundant, and which remain `ws`'s job.

## Answer

Checked against Claude Code 2.1.337. Claude Code handles worktrees well for its own sessions:

- `claude -w <name>` and EnterWorktree create `<repo>/.claude/worktrees/<name>` on branch `worktree-<name>`, from `origin/<default>` or `HEAD`.
- `.worktreeinclude` copies ignored files, and `worktree.symlinkDirectories` symlinks directories such as `node_modules`.
- Clean, unnamed worktrees are removed automatically at exit, and Claude asks before removing others.
- The resume picker covers every worktree of the repo (`Ctrl+W`), and resume by name or ID works across them.
- `--tmux` and `--bg` give some persistence.

But it has no hook that runs after a git worktree is created; WorktreeCreate *replaces* creation. It has nothing for ports, databases or setup in a watchable window, and no named-window tmux layout. So worktree layout, setup, tmux sessions and `ws resume`/`remove` remain `ws`'s job.

What Claude Code does make redundant is status detection:

- **Polling.** `claude agents --json` is the documented interface and lists interactive sessions too. `status` `busy`/`waiting`/`idle`, plus `waitingFor`, maps onto working/needs you/idle. Verified live against `ws` worktrees. Join on `cwd`, and combine when a worktree has several sessions.
- **Hooks.** `UserPromptSubmit`/`PostToolUse` mean working; `PermissionRequest` (immediate) and `PreToolUse` on `AskUserQuestion` mean needs you; `Stop`/`StopFailure` mean idle. A `Notification` hook fires about 6 seconds after a prompt, or 60 seconds after going idle, and suits the macOS ping. One script using the inherited `$TMUX_PANE` can run `tmux set-option -w @agent_state` and `osascript`. Caveat: an Esc interrupt fires no event.

omp is `can1357/oh-my-pi`: MIT, very active (v19.4.5), and self-described as a fork of the Pi coding agent. It has TypeScript extension events (`agent_start`, `agent_end`, `tool_approval_requested`; `pi.exec` can call the same script). Its title already shows spinner, `>` or `!` for the three states, so an agent adapter seam in `ws` is cheap.

Full findings: [research/2026-12-05-claude-code-and-omp-coverage.md](../../../research/2026-12-05-claude-code-and-omp-coverage.md).
