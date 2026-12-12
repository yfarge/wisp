# Which multi-agent tools fit, and how they detect status

Type: research
Status: resolved

## Question

Which open-source tools for running several coding agents at once meet the map's hard requirements, and how does each one detect and show session status?

- Terminal candidates: Claude Squad, uzi, agent-deck, ccmanager, and any other maintained terminal tool found along the way.
- GUI tools are sources of features to copy only, never candidates to adopt: Crystal, Conductor, vibe-kanban, Sculptor.
- For each tool, record:
  - License, date of last commit, and whether it runs on macOS.
  - Whether it uses tmux, zellij or its own terminal, and how it meets the tmux requirements.
  - Per-repo setup hooks.
  - How it detects *working*, *needs you* and *idle*: reading the screen, Claude Code hooks, or the session's transcript files. Note how reliable each method is.
  - Where status shows: a list, a picker, the status bar, or notifications.
  - Which agents it supports, and whether omp is among them or could be added.
- End with a table of tools against requirements, and rank the status detection methods by how reliable they are.

## Answer

No terminal multi-agent tool meets every hard requirement and both pains with config alone. **workmux** (MIT, Rust, last commit 2026-12-01) comes closest. It's tmux-native, opens a session per worktree with named windows that each start their own command, has per-repo `post_create` hooks plus `files.copy` and `files.symlink`, shows working, waiting and done in tmux window names (clearing on focus), and sends macOS notifications. It has no built-in port or database isolation, and its per-repo config is a `.workmux.yaml` in the repo, which can sit untracked in the main checkout. **agent-deck** (MIT, Go) has the most thorough status engine and an exact match for the three states (running, waiting, then idle once acknowledged), but it runs one agent pane per session with no window layout config. **agent-of-empires** maps `Stop` to idle, so a finished turn never counts as *needs you*. **herdr** replaces tmux with its own server and needs plugins for setup and layouts. **claude-squad** has only two states, from hashing the pane output. **ccmanager** sessions don't survive closing the terminal. **uzi** is stale (last commit June 2025). The GUI tools (Crystal, vibe-kanban, Sculptor) get exact status from Claude's stream-json control protocol, which only works if the tool owns the agent's UI. Conductor's source isn't public. Reliability ranking for an interactive Claude Code in tmux: (1) the structured protocol, which is ruled out here; (2) lifecycle hooks or extensions, which are instant and rarely change, but miss interrupts, dialogs dismissed with Esc and thinking before the first tool; (3) reading the screen with rule manifests, which works without installing anything but needs constant upkeep (13 commits to herdr's Claude manifest in six months); (4) transcript JSONL, which is good supporting evidence but a poor live signal; (5) hashing the pane output. The best design is a hybrid: hooks as the main signal, a pane-staleness fallback, and a focus acknowledgement that turns *needs you* into *idle*. omp's extension events (`agent_start`, `tool_call`, `agent_end`) fit the same seam, and workmux, herdr and agent-deck already support omp. See [the research](../../../research/2026-12-05-multi-agent-tools-and-status.md).
