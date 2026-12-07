# ws

A workspace is a git worktree with its own tmux session. `ws` creates one in a second, runs its setup in a window of its own, shows which Claude needs you, and gets you there with one key.

## Install

```bash
go build -o ~/.local/bin/ws .
```

Then, once:

```bash
ws install-hooks              # Claude Code reports its status to ws (~/.claude/settings.json)
```

and add to `~/.tmux.conf`:

```tmux
run-shell "ws tmux-init"
```

`ws tmux-init` sets up what the status needs (focus events, a 5-second status bar, window icons, the queue on the right), binds `prefix + s` to the picker and `prefix + N` to the agent waiting longest. It's safe to run again.

The first `ws` command moves the old JSON records (`~/.config/ws/workspaces/`) into the state database and keeps them in `workspaces.bak/`. `ws import --dry-run` previews that.

## Daily use

```
ws add <name> [base-ref]     create a workspace from the repo you're in and switch to it
ws resume <name>             switch to it, rebuilding its session if it isn't running
ws resume --all              after tmux restarts: bring back every session it lost
ws remove <name>             remove the worktree and session (the branch stays)
ws setup [name]              run setup again
ws list [--json]             list workspaces
ws info [name]               a workspace in full: path, branch, windows, agents, setup
ws explain <name | %N>       a pane's recent status changes, for a status that looks wrong
ws jump                      switch to the agent waiting on you longest (prefix + N)
ws pick                      the picker (prefix + s runs it, always open, in session _ws)
```

A name is `repo/name`, or just `name` when you're in that repo or it's the only one.

### The picker

`prefix + s` shows every workspace grouped by status: *needs you*, *done*, *working*, *idle*. On the right are the selected workspace's agents, each with its title, what it waits on, and its recap or last exchange.

- `enter` switches, or starts a workspace with no session.
- `→` moves into the agents, and `enter` there goes straight to that agent's window.
- `n` jumps to the longest wait.
- `/` filters the side you're on.
- `.` shows workspaces with no session.
- `s` reruns setup, `c` creates a workspace in the same repo, and `x` removes one. It refuses when there are uncommitted changes.
- `?` lists every key, and `esc` goes back to where you were.

### Status

Every Claude pane is *working*, *needs you* (`!` approval, `?` question, `✗` failed turn or failed setup), *done* (finished while you weren't looking) or *idle*.
- **Where it shows:** an icon before each window's name, and the sessions waiting on you on the right of the status bar. A notification follows after 2 s, unless you're looking at that pane.
- **Where it comes from:** Claude Code's hooks call `ws hook claude <event>`. Every 5 s, `ws status-line` checks against `claude agents --json`, which catches an Esc interrupt or a Claude that exited.
- **Other agents** can report too, with `ws pane status <working|needs_you|done|idle|none> [--reason …]`.

### Restore after a restart

`ws` keeps a **snapshot** of each session: its windows, splits and layouts, and each pane's directory and command. Each Claude pane also keeps a **resume command**, `claude --resume <conversation>` plus the flags that shape a session (`--model`, `--permission-mode` and so on).
- **When they're saved:** the snapshot every 5 s when something changed, and at once when windows and panes come, go or are renamed. The resume command on Claude's `SessionStart` and `CwdChanged` hooks.
- **What comes back:** `ws resume --all` rebuilds the sessions that were running when tmux died, most recently active first, and resumes their agents 4 at a time.
  - Agents on `restore.allow` resume in their conversation.
  - `[[windows]]` commands run again.
  - Anything else, `pnpm dev` say, is typed at the prompt but not run, so nothing starts behind your back.
- **What doesn't:** a session you stopped yourself while tmux ran stays stopped; `ws resume <name>` still rebuilds it. A Claude you quit isn't revived.
- **When something's missing:**
  - a worktree that's gone is skipped;
  - a directory that's gone opens at the worktree root;
  - a conversation whose transcript is gone gets a fresh agent;
  - two panes on one conversation: only the more recent one resumes;
  - a resume that fails starts a fresh agent once, and isn't tried again.

Other agents can record their own resume command with `ws pane set-resume -- <command…>` (`--clear` forgets it).

## Configuration

`~/.config/ws/config.toml`:

```toml
worktree_dir = "~/worktrees"
exec         = "mise exec --"        # in front of every setup command and hook

[[windows]]
name    = "claude"
command = "claude"

[[windows]]
name           = "server"
command        = "pnpm dev"
wait_for_setup = true                # start once setup has succeeded

[restore]
allow = ["claude", "omp"]            # agents that resume on restore (the default)

[repos."github.com/acme/backend"]
setup = ["pnpm install", "pnpm run setup:cert"]

[repos."github.com/acme/backend".hooks]
before-workspace-remove = ["./scripts/drop-db.sh"]
```

Setup runs in a `setup` window: one heading per command, logged to `~/.local/state/ws/logs/`. The window closes when setup succeeds. When it fails, the window stays open with `r` to retry. `ws resume` reruns a failed setup. Setup goes *stale* when `pnpm-lock.yaml` or `uv.lock` changes, and the picker then offers `s`.

The lifecycle hooks still run, blocking, for quick steps. They get `WS_NAME`, `WS_REPO`, `WS_WORKTREE_PATH`, `WS_SESSION_NAME` and, once setup has run, `WS_NUMBER`:
- `before-workspace-create`, `after-worktree-create`, `before-session-create`, `after-session-create`, `after-workspace-create`
- `before-workspace-remove`, `before-session-remove`, `after-session-remove`, `after-workspace-remove`

### Numbers, ports and databases

Each workspace gets a **number** at its first setup: the lowest one free, kept until `ws remove`. `ws` passes it as `WS_NUMBER` to setup, the hooks and the tmux session, and `ws info` shows it. Nothing else about ports or databases is built into `ws`: per-repo setup scripts turn the number into them.

`scripts/setup/` has Acme's, to copy to `~/.config/ws/scripts/`. They give each workspace a block of 10 ports at `20000 + 10 × number` (API +0, consumer +1, Vite +2, Storybook +3), written to its untracked `mise.local.toml`:
- `backend.sh` clones the workspace's database `appdb_<name>` from `appdb_template`, migrates it to the branch, and sets `APP_DEV_NO_ASYNC=true` so only the main checkout runs background work.
- `backend-remove.sh` drops that database, as a `before-workspace-remove` hook.
- `frontend.sh` sets the Vite and Storybook ports and the backend URL in the same block. Start Vite with `pnpm exec vite --port $WS_VITE_PORT --strictPort`.
- `refresh-template.sh` copies `appdb` to `appdb_template`. Run it by hand, with the main checkout's backend stopped.

```toml
[repos."github.com/acme/backend"]
setup = ["pnpm install", "pnpm --filter @acme/backend run setup:cert", "~/.config/ws/scripts/backend.sh"]

[repos."github.com/acme/backend".hooks]
before-workspace-remove = ["~/.config/ws/scripts/backend-remove.sh"]
```

Two backends at once also need the backend to take its port from `APP_PORT`, and the frontend its API URL from `VITE_APP_DEV_API_URL`; until then a workspace's frontend runs against the main checkout's backend.

## State

Everything `ws` knows is in `~/.local/state/ws/ws.db` (SQLite):
- workspaces, with their numbers;
- sessions, with their snapshots;
- each pane's status and its history (7 days kept), and its resume command;
- setup runs (the last 20 per workspace).

`ws` writes a backup each day to `backups/` beside it and keeps 7. `ws db restore` puts the newest one back.

`XDG_STATE_HOME` moves the state folder. `WS_TMUX_SOCKET` points `ws` at another tmux server (`tmux -L`), which is how the tests stay off your real sessions. `WS_NOTIFIER=off` turns notifications off.
