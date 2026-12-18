# ws next: adopt, fork or keep

Status: draft

## Destination

First, a locked build-or-adopt decision: adopt an open-source terminal tool, fork one, or keep `ws`. If the answer is keep or fork, a ranked spec for the next version of `ws`, with features copied from other worktree tools, ready to hand to implementation.

## Notes

- Project: `ws`, the workspace orchestrator CLI (Go, about 1.9k lines). Repo at `~/worktrees/ws/ws`, branch `ws`. Its design spec is `docs/superpowers/specs/2026-03-12-ws-restructure-design.md`. A workspace is a named record that ties one worktree to one tmux session, with nine lifecycle hooks configured globally or per repo. The README still describes the old `wt` and its plugins.
- The user's config is `~/.config/ws/config.toml`. The per-repo `after-worktree-create` hooks for `acme/backend` and `frontend` run `mise trust`, then `pnpm install`, then a cert setup step. There are 31 workspace records, the oldest from April 2026.
- Hard requirements for any candidate:
  - It runs in the terminal.
  - It's open source.
  - It supports per-repo setup hooks or an equivalent.
  - It runs on macOS.
  - It matches tmux on three things: workspaces survive closing the terminal and can be reattached; each workspace opens named windows or panes, each with its own startup command; and switching between workspaces is fast. Split panes and scrollback are nice to have. Running on top of tmux or zellij counts.
- Pains to solve:
  - **Session status.** Three states, *working*, *needs you* and *idle*, shown in a list or picker and in the status bar or window name, with a macOS notification when a session needs you.
  - **Phone access.** See status, get push notifications, answer prompts and send follow-ups to the same live Claude session as the desk. *Since ruled out of scope (see below).*
  - **A dynamic workspace list.** A popup with live state, sorted by who needs you, with actions.
  - **Resume after restart.** Every workspace and window comes back, and each Claude reopens its exact conversation.
  - **Setup.** All five problems: slow `pnpm install`; ignored files like `.env` and certs not copied; port clashes between parallel worktrees; worktrees sharing one local database; and setup that blocks the session from opening instead of running in a window you can watch.
- Agents: Claude Code is the only agent for now. Status detection shouldn't rule out switching to omp later.
- When to adopt: a candidate meets every hard requirement, covers both pains with config alone (no code changes), and has had commits in the last three months. If a candidate is close but needs code changes, fork it or copy its features into `ws`, whichever costs less. Otherwise keep `ws`. Moving the 31 workspaces and the hooks over is a real cost.
- A workspace is a long-lived slot, not a branch. Branch switches must never break it, and a merged branch never makes it stale.
- Users: only Yousef.
- Skills: `grilling` and `domain-modeling` in grilling sessions, `research` for research tickets. The `ws` glossary is `GLOSSARY.md` in the `ws` repo, not `~/work/docs/GLOSSARY.md`.

## Decisions so far

- Destination: a build-or-adopt decision first. A spec for the next version follows only if the decision is keep or fork.
- Pains in scope: session status and setup (all five problems above), plus phone access, a dynamic workspace list and resume after restart, added during Build or adopt, and names colliding between repos, added with Names, tasks and task folders. Not a pain: fitting with git-spice.
- Candidates in scope: worktree command-line tools, tools that run several agents at once, and Claude Code's own worktree support. GUI-only tools are sources of features to copy, never candidates to adopt.
- [Which terminal worktree managers fit](issues/01-terminal-worktree-managers.md): only workmux (MIT, Rust, active) meets every hard requirement and covers session status by config alone. Worktrunk has the best setup features (reflinked ignored files, hash ports, prune) but no real tmux support. lazyworktree qualifies but works only through its TUI. Every other tool fails a hard requirement.
- [What Claude Code and omp already cover](issues/03-claude-code-native-worktrees.md): Claude Code 2.1.337 makes detecting session status and resuming conversations redundant. `claude agents --json` reports busy, waiting or idle for every live session, and its hooks can drive tmux and macOS notifications, though interrupting with Esc fires no hook. Worktree layout, per-repo setup, ports and databases, named windows, and resume and remove stay `ws`'s job. omp has equivalent events, so a small status adapter per agent is enough.
- [How ports and databases are kept apart](issues/05-port-and-database-isolation.md): today two worktrees of one repo can't run side by side. The backend's port is hard-coded, both repos' dev scripts kill whatever already holds their port, and dev and test both share the `appdb` database. The workflow engine, queue, cache and search are shared, and so are login cookies. The recommended scheme is a numbered slot per workspace, ports offset by 10×slot, and an `appdb_<name>` clone of an idle template database that is dropped on remove. The database half works today. The port half needs two one-line app changes.
- [Which multi-agent tools fit, and how they detect status](issues/02-agent-multiplexers.md): no multi-agent terminal tool meets every requirement and both pains with config alone. workmux comes closest, though it has no port or database isolation and keeps its config per repo. agent-deck has the most thorough status engine but is better as a source of features. The most reliable status signal is Claude Code's lifecycle hooks, plus a fallback that treats a pane with no output as interrupted and an acknowledgement when you focus it. Reading the screen and hashing pane output come last. omp's events fit the same seam.
- [How to make setup fast and complete](issues/04-setup-speed-and-completeness.md): setup blocks a new session for about 28 s on backend and 15 s on frontend, and a failed hook is never re-run. So the main fix is running setup in a tmux window, which a per-repo `after-session-create` hook can already do. Cloning `node_modules` pays off only as a whole-directory `clonefile`, about 5–9 s, which Apple discourages. Almost nothing needs copying. The real gaps are frontend pre-commit hooks broken in worktrees (fixed by `pnpm setup:precommit-hooks`), and hooks running with the caller's Node version instead of the worktree's.
- [Build or adopt](issues/06-build-or-adopt.md): keep `ws` and copy features. Nothing qualified for adoption: workmux assumes one branch per worktree, herdr has no setup by config, Rex isn't open source, and Orca and T3 Code only see sessions they start. Phone access comes from Claude Code Remote Control. `ws` owns restore, using its own stable pane ids, a layout save, and an agent-agnostic `ws pane set-resume`. State moves to SQLite at `$XDG_STATE_HOME/ws/ws.db`, while `config.toml` stays the config file.
- [How session status works](issues/07-session-status.md): each Claude pane is *working*, *needs you* (approval, question or failed turn), *done* (finished, unseen) or *idle*. A session shows its most urgent pane. Status comes from Claude Code hooks installed in user settings, checked against `claude agents --json` every 5 s. It shows as icons in the tmux window list, a named queue in the status bar with `prefix + N`, a Bubble Tea popup and debounced macOS notifications. tmux stays.
- [How setup works](issues/08-setup.md): `ws add` opens the session at once, and setup runs in a `setup` window under a new `setup` config key, with `mise exec` in front of each command. It reports through the status system, reruns on resume after a failure, and is flagged *stale* when lockfiles change. `mise trust` is dropped, frontend gains its pre-commit hooks, and tools gets `mise install` and `uv sync`. No `node_modules` cloning.
- [How ports and databases are kept apart](issues/09-ports-and-databases.md): each workspace gets a **number** for life, shared within a task. Its ports are base plus 10 × number (since moved to a block at `20000 + 10 × number` by When a workspace is stale), and it gets an `appdb_<name>` database cloned from a template. Per-repo scripts write these into `mise.local.toml`. At most one backend worker runs at a time, by an async-off default. Three small app changes are prerequisites for running several backends.
- [Names, tasks and task folders](issues/17-names-and-tasks.md): names are unique per repo (`backend/split-billing`), with a stable id behind them. A task is made explicitly, with `--repos` or from another repo; a shared name alone doesn't make one (changed 2026-12-07). A task gets a folder with a real worktree per repo, one tmux session, and one Claude at the top. A parent config written by hand supplies the hooks Claude won't load from the repos there.

- [When a workspace is stale](issues/10-workspace-cleanup.md): a workspace with no session and no activity for 30 days is *dormant*. `ws archive` (stop the session, keep everything) is the usual way to put one away. `ws remove` is permanent, deletes the folder too and refuses to lose work without `--force`. `ws prune` is a dry run by default. The import adopts the 80 unrecorded worktrees as archived. Numbers are now given at first setup, and ports move to a block of 10 at `20000 + 10 × number`.
- [How the workspace list looks and behaves](issues/11-workspace-list.md): `ws pick` replaces `prefix + s`, full screen from an always-running process. Workspaces in status sections on the left; on the right the selected workspace's agents with title, what each waits on and a short recap. Move into the agents to switch to one's window; `/` filters the side you're on. No preview. Prototype on branch `prototype/ws-pick`.
- [How restore after a restart works](issues/12-restore-after-restart.md): every pane carries a stable `@ws_pane` id. The 5-second status check and tmux hooks keep a snapshot of each session (windows, splits, panes, directories, commands). A Claude `SessionStart` hook records `claude --resume <id>` with its session-shaping flags through `ws pane set-resume`. `ws resume --all` rebuilds the sessions running when tmux died, resumes agents 4 at a time, and types other panes' commands without running them. `cleanupPeriodDays` goes to 180.
- [How the state database is designed](issues/15-state-store.md): `ws.db` is the one source of truth, status included; tmux options are a copy. A sessions row per lone workspace or task holds the tmux name, folder, number, snapshot and stopped mark, so tasks need no table; panes hold status, agent facts and resume records. Every `ws` process opens it directly with `modernc.org/sqlite` (1–5 ms a write) and T3 Code's settings and named-migration checks. First run imports the JSON records; daily `VACUUM INTO` backups, 7 kept.
- [Rank the features and assemble the spec](issues/16-spec.md): the spec is the ERD [ws next](../../erds/ws-next.md). Eight milestones, each usable alone: foundation (`ws.db`), setup in a window, session status, the picker (1–4 ship first), then restore, numbers and ports, cleanup, and tasks last (1 of 124 names spans repos). Each milestone has build slices to file in Linear once the ERD is approved.

## Not yet specified

Nothing. The way to the spec is ticketed from 07 to 17.

## Out of scope

- Moving the workspaces to another tool, and forking one. [Build or adopt](issues/06-build-or-adopt.md) chose to keep `ws`.
- Replacing tmux with zellij, Rex, Rune or a multiplexer of our own. Stable identity and restore are built in `ws` on top of tmux.
- Phone access, including Remote Control ([Check that Remote Control works for ws sessions](issues/13-verify-remote-control.md), [How phone access is wired](issues/14-phone-access.md)): dropped on 2026-12-07, since Yousef doesn't need it for now. A terminal or creating workspaces from the phone were already out.
- Installing and distributing the tool for teammates. Only Yousef uses it.
- Agents other than Claude Code and omp.
- A Docker stack or hostname per workspace. [How ports and databases are kept apart](issues/09-ports-and-databases.md) shares the workflow engine, queue, cache, search and cookies instead.
