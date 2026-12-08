# wisp

A workspace is a git worktree with its own tmux session. `wisp` creates one in a second, runs its setup in a window of its own, shows which Claude needs you, and gets you there with one key.

## Install

```bash
go build -o ~/.local/bin/wisp .
ln -sf wisp ~/.local/bin/ws     # the short name still works
```

wisp was called ws. Its first run moves `~/.config/ws` to `~/.config/wisp` (pointing `config.toml`'s paths into it at the new folder) and the state in `~/.local/state/ws` to `~/.local/state/wisp`. Setup commands and hooks get `WISP_*` variables (`WISP_NAME`, `WISP_NUMBER` …) in place of `WS_*`.

Then, once:

```bash
wisp install-hooks              # Claude Code reports its status to wisp (~/.claude/settings.json)
```

and add to `~/.tmux.conf`:

```tmux
run-shell "wisp tmux-init"
```

`wisp tmux-init` sets up what the status needs (focus events, a 5-second status bar, window icons, the queue on the right), binds `prefix + s` to the picker and `prefix + N` to the agent waiting longest. It's safe to run again.

For Tab completion of commands and workspace names (for `wisp` and `ws`), add to `~/.zshrc`:

```zsh
eval "$(wisp completion zsh)"
```

The first `wisp` command moves the old JSON records (`~/.config/wisp/workspaces/`) into the state database and keeps them in `workspaces.bak/`. `wisp import --dry-run` previews that.

## Daily use

```
wisp add <name> [base-ref]     create a task with the repo you're in and switch to it
                               (a branch with a remote copy, such as main, starts from
                               origin/main, fetched first)
wisp add <name> --repos a,b    create a task: a worktree of each repo, in one session
wisp resume <name>             switch to it, rebuilding its session if it isn't running
wisp resume --all              after tmux restarts: bring back every session it lost
wisp archive <name>            stop its session and hide it; wisp resume brings it back
wisp remove <task>[/<repo>]    remove it for good: worktrees, folder, session (the branch stays);
                               <task>/<repo> removes one repo's worktree
wisp rename <old> <new>        rename a stopped workspace or task; --branch renames the branch too
wisp prune                     list workspaces untouched for 30 days, to archive or remove
wisp setup [<task>[/<repo>]]   run setup again, for each repo or one
wisp list [--all] [--json]     a row per task, with its repos; --all includes archived ones
wisp info [<task>[/<repo>]]    a task, or one repo's worktree, in full: paths, branches, windows, agents, setup
wisp explain <name | %N>       a pane's recent status changes, for a status that looks wrong
wisp jump                      switch to the agent waiting on you longest (prefix + N)
wisp pick                      the picker (prefix + s runs it, always open, in session _wisp)
```

A task is named by its name, `ENG-1`; one repo's worktree in it by `ENG-1/backend`, or just `backend` when you're inside the task. With no name, a command takes the task you're in. The old order, `backend/ENG-1`, is refused with the new form. A record from before tasks (the old layout, under `worktree_dir`) still shows in `wisp list`, `wisp info` and the picker; every command that changes it says to run `wisp migrate` first.

### Tasks

A task is work under one name, in one repo or several. `wisp add ENG-1` makes one with the repo you're in; `wisp add ENG-1 --repos backend,frontend` makes:
- **A task folder**, `~/.wisp/tasks/ENG-1/`, with a worktree of each repo in it (`backend/`, `frontend/`). Each worktree (`ENG-1/backend`) has its own setup, but they share one number.
- **One session** named `ENG-1`. Each `[[windows]]` agent window opens once, at the task folder. Every other window opens once per repo, as `backend:server`, and each repo's setup runs in its own `backend:setup` window.
- **A Claude settings link:** with `[task] settings = "~/work/.claude/settings.json"`, the task folder's `.claude/settings.json` links to it, so an agent started there follows the repos' rules. The old key, `claude_settings`, is ignored with a warning.

`wisp add ENG-1` from another repo, such as `tools`, adds that repo to the task, and to its session if it's running. `wisp archive`, `wisp resume` and `wisp rename` take the task's name and act on the whole task; `wisp setup` and `wisp info` take the task, or one repo's worktree, such as `ENG-1/backend`. In the picker, a task is one row: `a` and `x` act on the whole task, `s` reruns setup for its repos whose setup failed or is stale, and `c` makes a new task with its first repo. `wisp remove ENG-1` removes every repo and the folder; `wisp remove ENG-1/frontend` removes one repo and closes only its windows, and removing the last repo removes the task.

`wisp rename ENG-1 ENG-2` moves the task folder, or a lone workspace's worktree, and renames the session and the records. With `--branch`, it also renames each branch still called `ENG-1`. It checks every collision (names, folder, branches, sessions) before changing anything. The session must be stopped (`wisp archive` first) because its agents and servers hold the old paths. Agents resume in their conversations afterwards: `wisp` links Claude's conversation folder for the new path to the old one. The `after-workspace-rename` hook gets `WISP_OLD_NAME`, to rename what's named after the workspace.

### The picker

`prefix + s` shows every workspace grouped by status: *needs you*, *done*, *working*, *idle*. On the right are the selected workspace's agents, each with its title, what it waits on, and its recap or last exchange.

- `enter` switches, or starts a workspace with no session.
- `→` moves into the agents, and `enter` there goes straight to that agent's window.
- `n` jumps to the longest wait.
- `/` filters the side you're on.
- `.` shows workspaces with no session.
- `s` reruns setup in the session's setup window (start a workspace with no session first: `enter` starts it, and reruns setup that failed), `c` creates a workspace in the same repo, `a` archives one, and `x` removes one. Remove refuses when there are uncommitted changes. A workspace whose worktree folder is gone can't start, so `x` is what's left.
- `?` lists every key, and `esc` goes back to where you were.

There is one picker, shared by every terminal attached to tmux. With two terminals showing it at once, `enter` and `esc` act for the one that pressed `prefix + s` last.

### Status

Every Claude pane is *working*, *needs you* (`!` approval, `?` question, `✗` failed turn or failed setup), *done* (finished while you weren't looking) or *idle*.
- **Where it shows:** an icon before each window's name, and the sessions waiting on you on the right of the status bar. A notification follows after 2 s, unless you're looking at that pane.
- **Notifications** come from *wisp Notifier*, a small app with Wisp, the wisp mascot, as its icon. Wisp's face matches the event: alert for *needs you*, happy for *done*, worried for *failed*. Clicking a notification switches tmux to the agent's pane and brings the terminal forward. `notifier/install.sh` builds it into `~/Applications` (it needs the Xcode command line tools). Allow its notifications when macOS asks, or later in System Settings → Notifications → Wisp. Without it, `wisp` falls back to `terminal-notifier`, then to AppleScript, which can't jump.
- **Where it comes from:** Claude Code's hooks call `wisp hook claude <event>`. Every 5 s, `wisp status-line` checks against `claude agents --json`, which catches an Esc interrupt or a Claude that exited.
- **Other agents** can report too, with `wisp pane status <working|needs_you|done|idle|none> [--reason …]`.

### Putting workspaces away

- **Archive** (`wisp archive`, `a` in the picker) saves the session's snapshot and stops it. The worktree, database and number stay. The workspace is hidden from `wisp list` (`--all` shows it), and `wisp resume` brings it back with its agents.
- **Remove** (`wisp remove`) is for good. It:
  - runs the hooks (the backend's drops its database);
  - stops its session (or, for one repo of a task, closes that repo's windows);
  - stops whatever still listens in the workspace's port block (a task's, only once its last repo goes);
  - removes the worktree and its folder, and frees the number.

  It refuses uncommitted changes, or commits that no remote has, unless you pass `--force`. The branch stays; `--delete-branch` deletes it if it's merged into the base branch (as the remote has it), its own upstream or the remote's default branch. A squash-merged branch doesn't count: its commits aren't in main. The worktree is moved into `<tasks_dir>/.trash` and deleted in the background, so `wisp remove` returns in a few seconds; `~/.local/state/wisp/logs/purge.log` logs it, and the next `wisp add` or tmux start finishes a deletion that was interrupted. Run from a window that the removal closes, `wisp remove` finishes in the background; `~/.local/state/wisp/logs/cleanup.log` gets its output, and tmux shows a message if it fails. It also refuses if git can't tell what would be lost (`--force` overrides), and it never removes a repository's main checkout, even with `--force`.
- **Dormant** (☾) means no session and no activity for 30 days. Activity is a status change, a focus, or a commit.
- **Prune:** `wisp prune` lists dormant and long-untouched archived workspaces, and records whose worktree is gone. It shows their unsaved work and disk use. `wisp prune --yes` asks about each: archive, remove or skip. It never forces a removal.

The first run also adopts the worktrees under `worktree_dir` (the old root) that have no record, as archived, so they go through the same checks.

### Restore after a restart

`wisp` keeps a **snapshot** of each session: its windows, splits and layouts, and each pane's directory and command. Each Claude pane also keeps a **resume command**, `claude --resume <conversation>` plus the flags that shape a session (`--model`, `--permission-mode` and so on).
- **When they're saved:** the snapshot every 5 s when something changed, and at once when windows and panes come, go or are renamed. The resume command on Claude's `SessionStart` and `CwdChanged` hooks.
- **What comes back:** `wisp resume --all` rebuilds the sessions that were running when tmux died, most recently active first, and resumes their agents 4 at a time.
  - Agents on `restore.allow` resume in their conversation.
  - `[[windows]]` commands run again.
  - Anything else, `pnpm dev` say, is typed at the prompt but not run, so nothing starts behind your back.
- **What doesn't:** a session you stopped yourself while tmux ran stays stopped; `wisp resume <name>` still rebuilds it. A Claude you quit isn't revived.
- **When something's missing:**
  - a worktree that's gone is skipped;
  - a directory that's gone opens at the worktree root;
  - a conversation whose transcript is gone gets a fresh agent;
  - two panes on one conversation: only the more recent one resumes;
  - a resume that fails starts a fresh agent once, and isn't tried again.

Other agents can record their own resume command with `wisp pane set-resume -- <command…>` (`--clear` forgets it).

## Configuration

`~/.config/wisp/config.toml`:

```toml
tasks_dir        = "~/.wisp/tasks"   # where every task's folder lives
# worktree_dir   = "~/worktrees"     # the old root, only to adopt or migrate worktrees from; no default
default_base_ref = "main"            # what wisp add branches from (else the current HEAD)
exec             = "mise exec --"    # in front of every setup command and hook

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

Setup runs in a `setup` window: one heading per command, logged to `~/.local/state/wisp/logs/`. The window closes when setup succeeds. When it fails, the window stays open with `r` to retry. `wisp resume` reruns a failed setup. Setup goes *stale* when `pnpm-lock.yaml` or `uv.lock` changes, and the picker then offers `s`.

The lifecycle hooks still run, blocking, for quick steps. They get `WISP_NAME`, `WISP_REPO`, `WISP_WORKTREE_PATH`, `WISP_SESSION_NAME` and, once setup has run, `WISP_NUMBER`:
- `before-workspace-create`, `after-worktree-create`, `before-session-create`, `after-session-create`, `after-workspace-create`
- `before-workspace-remove`, `before-session-remove`, `after-session-remove`, `after-workspace-remove`
- `after-workspace-rename`, with `WISP_OLD_NAME` too

### Numbers, ports and databases

Each workspace gets a **number** at its first setup: the lowest one free, kept until `wisp remove`. `wisp` passes it as `WISP_NUMBER` to setup, the hooks and the tmux session, and `wisp info` shows it. Nothing else about ports or databases is built into `wisp`: per-repo setup scripts turn the number into them.

`scripts/setup/` has Acme's, to copy to `~/.config/wisp/scripts/`. They give each workspace a block of 10 ports at `20000 + 10 × number` (API +0, consumer +1, Vite +2, Storybook +3), written to its untracked `mise.local.toml`:
- `backend.sh` clones the workspace's database `appdb_<name>` from `appdb_template`, migrates it to the branch, and sets `APP_DEV_NO_ASYNC=true` so only the main checkout runs background work.
- `backend-remove.sh` drops that database, as a `before-workspace-remove` hook.
- `backend-rename.sh` renames it to the new name and runs `backend.sh` again, as an `after-workspace-rename` hook.
- `frontend.sh` sets the Vite and Storybook ports and the backend URL in the same block. Start Vite with `pnpm exec vite --port $WISP_VITE_PORT --strictPort`.
- `refresh-template.sh` copies `appdb` to `appdb_template`. Run it by hand, with the main checkout's backend stopped.

```toml
[repos."github.com/acme/backend"]
setup = ["pnpm install", "pnpm --filter @acme/backend run setup:cert", "~/.config/wisp/scripts/backend.sh"]

[repos."github.com/acme/backend".hooks]
before-workspace-remove = ["~/.config/wisp/scripts/backend-remove.sh"]
after-workspace-rename  = ["~/.config/wisp/scripts/backend-rename.sh"]
```

Two backends at once also need the backend to take its port from `APP_PORT`, and the frontend its API URL from `VITE_APP_DEV_API_URL`; until then a workspace's frontend runs against the main checkout's backend.

## State

Everything `wisp` knows is in `~/.local/state/wisp/wisp.db` (SQLite):
- workspaces, with their numbers;
- sessions, with their snapshots;
- each pane's status and its history (7 days kept), and its resume command;
- setup runs (the last 20 per workspace).

`wisp` writes a backup each day to `backups/` beside it and keeps 7. `wisp db restore` puts the newest one back.

`XDG_STATE_HOME` moves the state folder. `WISP_TMUX_SOCKET` points `wisp` at another tmux server (`tmux -L`), which is how the tests stay off your real sessions. `WISP_NOTIFIER=off` turns notifications off.
