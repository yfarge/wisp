# How restore after a restart works

Type: grilling
Status: resolved

## Question

How exactly do saving and `ws resume --all` work?

- **Stable pane ids:** `WS_PANE_ID` for panes `ws` creates, and a tmux pane option set by a tmux hook for panes you add.
- **What a layout save holds:** windows, names, directories and order.
- **When it saves:** on hook events, on a timer, or both.
- **The `SessionStart` hook record:** what it stores, and how it handles `/clear`, `/resume`, forks and compaction.
- **The `ws pane set-resume` contract:** what the command looks like, which flags are kept, and the allow-list.
- **Restoring:** in what order and how fast, fallbacks when a directory or transcript is missing, panes that aren't agents, and what `ws resume <name>` does for a single workspace.

Inputs: [session restore research](../../../research/2026-12-05-session-restore-across-tools.md), and the herdr and Rex sections in ticket 06.

- Tasks, from [Names, tasks and task folders](17-names-and-tasks.md): a task has one session with a Claude at the task folder and each repo's windows, so restore rebuilds sessions per task, not per workspace.

## Answer

**`ws` keeps a snapshot of every session while tmux runs, records each agent's own resume command against a pane id that survives a restart, and `ws resume --all` rebuilds the sessions that were running when tmux died, resuming each agent in its exact conversation.**

**Pane identity:**
- Every pane in a `ws` session carries one tmux pane option, `@ws_pane`, its stable id.
- `ws` sets it on the panes it creates and on each pane it rebuilds after a restart. tmux's `after-new-window` and `after-split-window` hooks set it on panes you add in a `ws` session.
- A hook finds its pane by reading `@ws_pane` through `$TMUX_PANE`, never with an empty target (`tmux display -t ""` resolves to whatever pane you're looking at).
- There's no `WS_PANE_ID` environment variable, as [Build or adopt](06-build-or-adopt.md) first planned: panes you add would never get it, and a rebuilt pane would need it injected again. workmux and tmux-claude-continuity also go through `$TMUX_PANE`.

**The snapshot**, the shape of a session as last seen while tmux ran:
- Its windows in order, each with its name and tmux layout string (splits and sizes), and which window and pane were active.
- Each pane's id, directory, running command with its full arguments, and its resume command if it has one.
- No scrollback.

**When it saves:**
- The 5-second status check from [How session status works](07-session-status.md) already lists the panes. It writes the snapshot when something changed.
- tmux hooks also save at once when a window or pane is created, killed or renamed.
- Nothing saves while tmux is down, so the last snapshot before a crash stands.
- A session that disappears while tmux is still running was stopped on purpose (`kill-session`, `ws archive`). Its snapshot is kept, so `ws resume <name>` brings it back as it was, but it's marked *stopped*, so `--all` skips it.

**Recording an agent's conversation:**
- A Claude Code `SessionStart` hook with no matcher, `ws hook claude`, installed in `~/.claude/settings.json`. It fires on start, `/clear`, `/resume`, compaction and fork, and each time overwrites the pane's resume command with `claude --resume <session_id>`.
- It skips subagents (`agent_type` set), `-p` runs and panes outside `ws` sessions.
- A `CwdChanged` hook keeps the recorded directory current when Claude moves into a worktree.
- `SessionEnd` never deletes a record, because a dying tmux ends every Claude too. Instead, when the 5-second check finds that a pane's agent has exited while tmux is still running, it clears that pane's resume command, so a Claude you quit isn't revived.
- Rex, Orca, agent-deck, agent-of-empires and tmux-claude-continuity all take the session id from a hook like this. `--continue` and anything keyed by directory are out: one directory holds up to 6 Claudes.

**The `ws pane set-resume` contract:**

```
ws pane set-resume [--pid <owner>] [--cwd <dir>] -- <command…>
ws pane set-resume --clear
```

- It finds the pane through `$TMUX_PANE`. `--cwd` defaults to the current directory.
- The owner defaults to `$PPID`, the agent, and is stored with its start time so a reused pid isn't mistaken for it. The 5-second check clears the record when the owner exits.
- Each agent has an adapter that builds its own command. Claude's is built in (`ws hook claude`) and keeps only the flags that shape a session: `--permission-mode`, `--model`, `--effort`, `--add-dir`, `--mcp-config`, `--settings`, `--plugin-dir` and `--dangerously-skip-permissions`. It drops `--continue`, `--resume`, `--session-id`, `-p` and any prompt. omp gets its own adapter later.
- On restore, a resume command runs only if its program is on `restore.allow` in `config.toml`, which defaults to `claude` and `omp`. Anything else is treated like any other pane.
- This is Rex's split: the program reports its own command, and a trust rule decides whether it's replayed. Saved commands live in the private state database, since a command line can hold a secret.

**Panes that aren't agents:** commands from `[[windows]]` (`nvim .`) run again. Everything else (shells, dev servers, `tail`) gets a shell in its old directory with the old command typed at the prompt but not run, so one Enter restarts it. That's zellij's "Press ENTER to run" without the banner; tmux-resurrect and Rex give only a shell.

**`ws resume --all`** (run by hand, never on its own):
- Restores only the sessions that were running when tmux died, not stopped or archived ones, most recently active first.
- Creates every session and window at once, sets `@ws_pane` on each pane, and starts agents at most 4 at a time, since each Claude takes a second or two of CPU to start.
- Switches you to the session you were in last, and ends with a summary: "14 sessions, 19 agents resumed, 1 started fresh (transcript gone)".

**When something's missing:**
- **Worktree folder gone:** skip that workspace and report it.
- **Recorded directory gone** (a removed `.claude/worktrees/x`): run from the worktree root. `claude --resume <id>` still finds the conversation.
- **Transcript gone:** start the agent fresh with its kept flags, and say so in the summary.
- **Two panes on one conversation:** resume it in the more recently active pane and start the other fresh, because two writers lose messages.
- **One try only:** each record is marked as tried. If a resumed agent exits within about 2 s, the pane gets a fresh agent and the record is marked failed, so a crash during restore never loops (Rex's "never tries twice", agent-of-empires' failure marker).

**`ws resume <name>`**, for one workspace or task:
- If its session is running, it switches there, as today.
- Otherwise it rebuilds the session from its snapshot, or from `[[windows]]` when it has none (new, or adopted by the import), reruns setup if the last run failed ([How setup works](08-setup.md)), and switches.
- A task's name resumes the task's one session ([Names, tasks and task folders](17-names-and-tasks.md)).
- The picker's `enter resume` and `enter start` ([How the workspace list looks and behaves](11-workspace-list.md)) call the same thing.

**Transcripts outlive archive:** Claude Code deletes transcripts after `cleanupPeriodDays`, 30 by default, which is the age at which a workspace turns dormant and gets archived. Yousef sets `cleanupPeriodDays` to 180 in `~/.claude/settings.json` (about 7 GB at today's 1.2 GB a month), and `ws` warns on resume when a transcript is already gone. Copying conversations into `ws`'s own state on archive was weighed and left out: more code, and how Claude writes to a resumed `.jsonl` path is unverified.

**Facts behind it** (2026-12-07): 15 sessions, 65 windows; panes are 24 shells, 14 nvim, about 20 Claudes, 2 node and a `tail`. tmux has only tpm, no tmux-resurrect. The machine had been up 27 days. 201 transcripts, 50 of them past 25 days old.

**Not chosen:**
- **Restoring on its own when tmux starts**, as continuum does. [Build or adopt](06-build-or-adopt.md) kept restore manual.
- **Minting the id at launch** (`claude --session-id <uuid>`), as agent-deck and T3 Code do. `SessionStart` fires at once on start, and `/clear` changes the id without changing the command line anyway.
- **Reading `~/.claude/sessions/<pid>.json`'s `tmux` field.** It names the pane directly but is undocumented; the `claude agents --json` join does the same job.
