# Which terminal worktree managers fit

Type: research
Status: resolved

## Question

Which open-source, terminal-based git worktree managers meet the map's hard requirements, and how do they handle the two pains?

- Start with worktrunk, gwq, wtp, branchlet and git-worktree-runner, then add any other maintained tool found along the way.
- For each tool, record:
  - License, language, date of last commit and activity.
  - Whether it runs on macOS.
  - Per-repo setup hooks, or an equivalent.
  - Terminal multiplexer integration (tmux or zellij): whether workspaces survive closing the terminal, whether named windows can start with their own commands, and how fast switching between workspaces is.
  - Setup features: copying ignored files, copy-on-write or shared dependency directories, background setup, per-worktree ports or environment.
  - Agent awareness or session status, if any.
  - Cleanup and prune of merged worktrees.
- End with a table of tools against requirements, and name the features worth copying into `ws` even from tools that don't qualify.

## Answer

As of 2026-12-05, only **workmux** (MIT, Rust, 354 commits since September) meets every hard requirement natively. In session mode it gives each worktree its own tmux session with named windows and their own commands. It also covers the status pain by config alone: *working*, *waiting* and *done* in tmux window names, a sidebar and `workmux list`, driven by Claude Code hooks, with debounced macOS notifications and omp support. On setup it covers copying ignored files, symlinks and setup in a watchable pane, but it has no copy-on-write copying, ports and databases need scripts, and per-repo config is a `.workmux.yaml` in the repo rather than a table in global config keyed by remote. **Worktrunk** (12.9k stars, 717 commits) has the best setup features: `copy-ignored` reflinks on APFS, a `hash_port` filter, a database-per-worktree recipe, `[projects."<remote>"]` config, prune and tether. But tmux only works through a hand-written hook, *needs you* and *idle* share one icon, and there are no notifications. **lazyworktree** also passes, through TUI-driven tmux and zellij sessions and hook-fed agent status, but status shows only in its TUI. gwq, wtp, branchlet (stale), git-worktree-runner (archived), git-wt, gwm, forestui (no setup hooks) and rabi (now a task factory) all fail. The ranked list of features to copy into `ws` leads with hook-driven status in a tmux window option plus notifications (workmux), setup run as a window command, reflink copying, and `hash_port` (Worktrunk). See [the research file](../../../research/2026-12-05-terminal-worktree-managers.md).
