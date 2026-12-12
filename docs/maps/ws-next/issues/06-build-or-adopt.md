# Build or adopt

Type: grilling
Status: resolved
Blocked by: 01, 02, 03

## Question

Using the candidate tables from tickets 01 and 02, and what Claude Code already covers from ticket 03, should Yousef adopt an existing tool, fork one, or keep `ws`? Apply the adoption bar from the map's Notes. If the answer is fork or keep, name the source tools whose features are worth copying.

## Answer

**Keep `ws` and copy features from other tools. Adopt nothing and fork nothing.**

**Why:**
- A workspace is a long-lived slot, not a branch: 19 of 30 workspaces were on a branch other than their name. workmux, the only candidate that came close, assumes one branch per worktree in its cleanup and merge commands.
- Ports and databases don't favour any tool. Under every tool they need hook scripts, plus two small changes in the app repos.
- Forking a fast-moving Rust tool (workmux v0.1.x) into a Go one would drift from upstream at once.
- The features `ws` needs are small and now well understood.
- Owning a small tool shaped to this workflow beats following upstream changes.

**Also checked and ruled out as tools to adopt:**
- herdr: no setup by config, an uncertain future, and no way to import tmux sessions.
- Rex: not open source.
- Rune: a graphical editor with no setup or status features.
- Orca and T3 Code: graphical apps whose sessions must start inside them.

**Pains added during this ticket, all in scope:**
- **Phone access.** See status, get push notifications, answer prompts, and send follow-ups to the same live Claude session as the desk, with no phone terminal and no creating workspaces from the phone.
  - It's delivered by Claude Code Remote Control. Its traffic goes through Anthropic's servers: encrypted in transit but not end to end, and that's accepted if the work account's plan and policy allow it.
  - SSH into tmux over Tailscale is the fallback when an end-to-end encrypted route is needed.
- **A dynamic workspace list.**
  - It's a popup (`ws pick`) rather than a sidebar.
  - Each row shows live state: status, branch, last activity and window count.
  - Workspaces that need you sort to the top, with a jump key.
  - You can create, remove, rename and resume from inside the list.
  - A short "needs you" list sits in the status bar.
- **Resume after restart.**
  - `ws resume --all` is run by hand, never automatically, and restores every workspace and every window, including ones you added.
  - Each Claude window reopens its exact conversation with its original launch flags.
  - Other programs come back as a shell in their directory.
  - `ws` owns restore, not tmux-resurrect and not zellij, using three pieces:
    - its own stable pane ids: an environment variable for panes it creates, and a tmux pane option for panes you add, because tmux pane ids and window names don't survive a restart
    - a layout save refreshed by hooks and a timer
    - an agent-agnostic `ws pane set-resume -- <command…>`, which per-agent hook scripts call with their full resume command, filtered by an allow-list. Rex and zellij work this way.

**State:**
- Runtime state moves to SQLite at `$XDG_STATE_HOME/ws/ws.db`, defaulting to `~/.local/state/ws/ws.db`. Runtime state means workspaces, panes and their ids, resume commands, status, layout saves, slots and setup runs.
- It uses plain tables rather than an event log, with write-ahead logging, a busy timeout, numbered migrations and a private state directory. This follows T3 Code, minus its event log.
- `config.toml` stays the hand-edited config file. Logs go in `~/.local/state/ws/logs/`.
- The 30 JSON records are imported on the first run, and the old files are moved to `~/.config/ws/workspaces.bak/`. One stale record was removed during this ticket.

**Features to copy, by source:**
- **workmux:** status markers in window names, the no-output fallback, delayed notifications, setup run in a window, jump keys for the last agent and the next one that needs you.
- **agent-deck:** a "needs you" list in the status bar, and acknowledging *needs you* when you look.
- **herdr:** a workspace identified by its directory, *done* kept until viewed, sorting by priority then most recent change, and an "explain" command for a wrong status.
- **forestui:** separate icons for waiting on approval and waiting on an answer.
- **Rex:**
  - status that clears itself
  - a labelled run with `wait` that returns its exit code
  - resume commands that the program reports itself
  - trust rules on what may be replayed
  - its OSC 7501 status protocol, which Claude Code 2.1.295 and later may emit natively (unverified through tmux)
- **Worktrunk:** reflink copying of ignored files with `.worktreeinclude`, stable ports, and a prune with a minimum age and a dry run.
- **Conductor:** a block of ports per workspace.
- **T3 Code:** how its SQLite database is run.

**Research:**
- [Phone access patterns](../../../research/2026-12-05-phone-access-patterns.md)
- [herdr evaluation](../../../research/2026-12-05-herdr-evaluation.md)
- [Session restore across tools](../../../research/2026-12-05-session-restore-across-tools.md)
- [T3 Code state storage](../../../research/2026-12-05-t3-code-state-storage.md)
- Tickets 01–05
