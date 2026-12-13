<p align="center">
  <img src="notifier/art/wisp.svg" width="160" alt="Wisp, the wisp mascot: a small teal flame with a face">
</p>

<h1 align="center">wisp</h1>

<p align="center">
  <b>Tasks for Claude Code across your repos.</b><br>
  A git worktree per repo, one tmux session per task, and a wisp that tells you which agent needs you.
</p>

<p align="center">
  <a href="https://github.com/yfarge/wisp/actions/workflows/ci.yml"><img src="https://github.com/yfarge/wisp/actions/workflows/ci.yml/badge.svg?branch=main" alt="CI"></a>
</p>

<p align="center">
  <img src="notifier/art/wisp-needs-you.svg" width="64" alt="Wisp, alert"> &nbsp;
  <img src="notifier/art/wisp-done.svg" width="64" alt="Wisp, happy"> &nbsp;
  <img src="notifier/art/wisp-failed.svg" width="64" alt="Wisp, worried"><br>
  <sub><i>needs you</i> · <i>done</i> · <i>failed</i></sub>
</p>

A **task** is work under one name, in one repo or several: a folder holding a git **worktree** of each **repo**, with one tmux session. `wisp` creates one in a second, runs each repo's setup in a window of its own, shows which Claude needs you, and gets you there with one key.

## Install

Upgrading: wispd migrates the state database when it starts on the new build. It restarts by itself within seconds of the install, and the first command after it asks it to; a hook or the status line that finds the database behind its build kicks wispd and does nothing until it has migrated. Install when no `wisp migrate` or `wisp setup` is running. Before it applies a migration, wispd copies the database as it was to `~/.local/state/wisp/backups/wisp-before-<N>.db`, where N is the newest migration it is about to apply, and keeps that copy for good. To roll back, stop wispd first, so it can't migrate the copy you put back, then install the previous build, restore that copy by its path, and install wispd again:

```bash
wisp daemon uninstall
go build -o ~/.local/bin/wisp .   # from the previous build's checkout
wisp db restore ~/.local/state/wisp/backups/wisp-before-18.db
wisp install-hooks
```

Anything recorded after the migration is lost: the copy is the database as it was before. After restoring, restart tmux: panes rebuilt after the upgrade carry qids the previous build can't match, and its check would end their agents. `wisp resume` re-tags the session only. The copy is written only once: after a rollback and a second upgrade, `wisp-before-18.db` is still the first copy. A notification still pending when you install may be lost, as one pending at a reboot is.

To see which migrations a database has, read `migration` (a database no wisp has migrated past 8 keeps them in `migrations`):

```bash
sqlite3 -readonly ~/.local/state/wisp/wisp.db "select id from migration"
```

Then build. The build itself needs only Go. `mise install` also installs the pinned `sqlc`. Query code for a table is generated from its `queries.sql` by sqlc, and CI's `lint` job fails when it is stale. The regeneration steps are under "SQL and sqlc" in "For contributors".

```bash
go build -o ~/.local/bin/wisp .
ln -sf wisp ~/.local/bin/ws     # the short name still works
```

wisp was called ws. Its first run moves `~/.config/ws` to `~/.config/wisp` (pointing `config.toml`'s paths into it at the new folder) and the state in `~/.local/state/ws` to `~/.local/state/wisp`. Setup commands and hooks get `WISP_*` variables (`WISP_NAME`, `WISP_NUMBER` …) in place of `WS_*`.

Then, once:

```bash
wisp install-hooks              # Claude Code reports its status to wisp (~/.claude/settings.json)
```

`install-hooks` also installs and loads wispd, the daemon, which `wisp` needs (see **Daemon** below). Then run `wisp doctor` to check that wispd is up.

After installing, when you're upgrading:

- **Move the old hooks** in `config.toml`: a config written before tasks may use them. Each run warns about every one still there: a remove hook that now runs as teardown, `after-workspace-rename`, which runs as `after-worktree-rename`, and every other hook, which no longer runs. The **Upgrading** table under Configuration, below, lists them and the three warnings.
- **Save open editors, then move the old layout into tasks:** `wisp migrate` prints the plan; `wisp migrate --yes` moves it. It stops each task's session the way `wisp archive` does, then builds it again at the new path, so anything unsaved in its panes is lost. A worktree named like a repo needs a new task name, given as `--name <old>=<new>`; this repo's own worktree `ws/ws` is one, since `ws` is a repo's name:

  ```bash
  wisp migrate --yes --name ws/ws=wisp
  ```

  A rerun with the same `--name` once that worktree has moved warns and ignores it. Each task moves in a run of the `migrate` workflow: a Ctrl-C before its records move undoes it, and the next `wisp migrate` finishes a run that was cut short, under the name it started with (a different `--name` for it is refused). The task you run it from moves last, in the background (`~/.local/state/wisp/logs/runs.log`).
- **Run `wisp tmux-init` again** (or restart tmux): `prefix + N` now runs `wisp jump` as you, which an agent may not run, and a running server keeps its old binding until then.
- **Put guards that must apply everywhere in `[task] settings`**, such as backend's hook that stops writes to the production database. The router runs a repo's hooks only for work in that repo's worktree in the task: a command run from the task folder that names only a repo's main checkout (`~/work/backend/…`) targets no repo, so none of its hooks run.

Add to `~/.tmux.conf`:

```tmux
run-shell "wisp tmux-init"
```

`wisp tmux-init` sets up what the status needs (focus events, a 5-second status bar, window icons, the queue on the right), binds `prefix + s` to the picker and `prefix + N` to the agent waiting longest. It's safe to run again.

For Tab completion of commands and task names (for `wisp` and `ws`), add to `~/.zshrc`:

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
                               --about "<outcome>" sets its one-line outcome; --brief <file> starts
                               its first agent on the file's text (copied to <task>/BRIEF.md)
wisp add <task> --repos <repo> add a repo to a task (from inside it, `wisp add --repos <repo>`)
wisp about [<task>] "<outcome>" set a task's one-line outcome (--clear removes it)
wisp done [<task>] "<reason>"   an agent marks its task ready to remove, with why; you remove it
                               (x in the picker, or wisp remove); --clear withdraws the mark
wisp title "<name>"             names the conversation of the agent in your pane (an agent names its own), from your next message
wisp agent claude -- <command…> run an agent's command with a token of its pane's agent (agent windows type it)
wisp migrate [--yes] [--name <old>=<new>]
                               move every lone worktree and task from the old layout into tasks_dir;
                               --name moves one under a new task name (ws/ws=wisp: ws is a repo's name)
wisp resume <name>             switch to it, rebuilding its session if it isn't running
wisp resume --all              after tmux restarts: bring back every session it lost
wisp archive <name>            stop its session and hide it; wisp resume brings it back
wisp remove <task>[/<repo>]    remove it for good: worktrees, folder, session (the branch stays);
                               <task>/<repo> removes one repo's worktree
wisp rename <old> <new>        rename a stopped task; --branch renames the branch too
wisp prune                     list tasks untouched for 30 days, to archive or remove
wisp setup [<task>[/<repo>]]   run setup again, for each repo or one
wisp list [--all] [--json]     a row per task, with its repos; --all includes archived ones
wisp info [<task>[/<repo>]]    a task, or one repo's worktree, in full: paths, branches, windows, agents, setup
wisp explain <name | %N>       a pane's recent status changes, for a status that looks wrong
wisp jump                      switch to the agent waiting on you longest (prefix + N)
wisp pick                      the picker (prefix + s runs it, always open, in session _wisp)
wisp workflow list [--all]     workflow runs that haven't ended (--all the ended ones too)
wisp workflow show <id>        one run: its state and each activity's
wisp workflow resume <id>      finish a parked or interrupted run
wisp workflow cancel <id>      cancel a run, undoing what it did; --abandon leaves one past its
                               point of no return, or parked in its undo, as it is
```

A task is named by its name, `ENG-1`; one repo's worktree in it by `ENG-1/backend`, or just `backend` when you're inside the task. With no name, a command takes the task you're in. The old order, `backend/ENG-1`, is refused with the new form. A record from before tasks (the old layout, under `worktree_dir`) still shows in `wisp list`, `wisp info` and the picker; every command that changes it says to run `wisp migrate` first.

### Tasks

A task is work under one name, in one repo or several. `wisp add ENG-1` makes one with the repo you're in; `wisp add ENG-1 --repos backend,frontend` makes:
- **A task folder**, `~/.wisp/tasks/ENG-1/`, with a worktree of each repo in it (`backend/`, `frontend/`). Each worktree (`ENG-1/backend`) has its own setup, but they share one number.
- **One session** named `ENG-1`. Each `[[windows]]` agent window opens once, at the task folder. Every other window opens once per repo, as `backend:server`, and each repo's setup runs in its own `backend:setup` window.
- **A Claude settings link:** with `[task] settings = "~/work/.claude/settings.json"`, the task folder's `.claude/settings.json` links to it, so an agent started there follows the repos' rules. The old key, `claude_settings`, is ignored with a warning.
- **Links to the repos' skills:** Claude Code finds skills only in the folder a session starts in and its parents, so for each skill in a worktree's `.claude/skills/` (a folder, or a link to one) the task folder's `.claude/skills/<name>` links to it, as `../../backend/.claude/skills/<name>`. When two repos have a skill of one name, the link already there stays, else the repo that joined the task first gets it, and wisp says on stderr which one isn't linked, when the task's repos change or one of its links does. It leaves alone anything in `.claude/skills` that isn't a link it made (a link named other than its skill, or into a folder that isn't one of the task's worktrees), and writes nothing there when `.claude` or `.claude/skills` is itself a link. `wisp add`, `wisp resume`, `wisp migrate` and `wisp remove ENG-1/frontend` bring the links in line with the task's repos, and `wisp install-hooks` does it for every task, saying `wisp: linked 3 skills in ENG-1` for each task whose links changed.

`wisp add ENG-1` from another repo, such as `tools`, adds that repo to the task, and to its session if it's running. `wisp archive`, `wisp resume` and `wisp rename` take the task's name and act on the whole task; `wisp setup` and `wisp info` take the task, or one repo's worktree, such as `ENG-1/backend`. In the picker, a task is one row: `a` and `x` act on the whole task, `s` reruns setup for its repos whose setup failed or is stale, and `c` makes a new task with its first repo. `wisp remove ENG-1` removes every repo and the folder; `wisp remove ENG-1/frontend` removes one repo and closes only its windows, and removing the last repo removes the task.

When an agent starts a task with `wisp add` from inside one, the new task is a **sub task** of the agent's task, and `wisp info` shows each as the other's `parent` and `sub task`. A sub task outlives its parent: removing the parent leaves its sub tasks as tasks of their own. A task you start yourself has no parent. A worktree records who added it, the user or an agent and the task it acted from (`worktree.added_by`).

`wisp rename ENG-1 ENG-2` moves the task folder, or a lone task's worktree, and renames the session and the records. With `--branch`, it also renames each branch still called `ENG-1`. It checks every collision (names, folder, branches, sessions) before changing anything. The session must be stopped (`wisp archive` first) because its agents and servers hold the old paths. Agents resume in their conversations afterwards: `wisp` links Claude's conversation folder for the new path to the old one. The `after-worktree-rename` hook gets `WISP_OLD_NAME`, to rename what's named after the worktree. It runs as a workflow (`rename`): until the records are renamed, a failure or a Ctrl-C moves the folder back and tells git, and the task keeps its name; after, the branches, the conversation links and the hook are best effort, and a failure is a warning. While another run holds the task, `wisp rename` is refused as busy or parked, naming it; one cut short is finished first.

### The picker

`prefix + s` shows every task grouped by status: *needs you*, *done*, *working*, *idle*. On the right are the selected task's agents, each with its title, what it waits on, and its recap or last exchange.

A sub task is nested, indented under its parent, while both are running and not archived. A parent and the sub tasks nested under it sit in the section of the most urgent of them. A sub task whose parent has no session, or is archived or gone, is a row of its own, and so is one whose parent `/` filters out.

A task its agent marked ready to remove (`wisp done`) shows `ready to remove: <reason>` under its name in place of its outcome, and first in the detail with how long ago. `x` on it says why in the confirmation. The mark changes nothing else: the task stays where it is until you remove it.

- `enter` switches, or starts a task with no session.
- `→` moves into the agents, and `enter` there goes straight to that agent's window.
- `n` jumps to the longest wait.
- `/` filters the side you're on.
- `.` shows tasks with no session, and archived ones. A task with an unfinished run shows without it.
- `s` reruns setup in the session's setup window (start a task with no session first: `enter` starts it, and reruns setup that failed), `c` creates a task in the same repo, `a` archives one, and `x` removes one. Remove refuses when there are uncommitted changes. A task whose worktree folder is gone can't start, so `x` is what's left.
- `?` lists every key, and `esc` goes back to where you were.

There is one picker, shared by every terminal attached to tmux. With two terminals showing it at once, `enter` and `esc` act for the one that pressed `prefix + s` last.

### Status

Every Claude pane is *working*, *needs you* (`!` approval, `?` question, `✗` failed turn or failed setup), *done* (finished while you weren't looking) or *idle*.
- **Where it shows:** an icon before each window's name, and the sessions waiting on you on the right of the status bar. A notification follows after 2 s, unless you're looking at that pane or look at it meanwhile.
- **Notifications** come from *wisp Notifier*, a small app with Wisp, the wisp mascot, as its icon. Wisp's face matches the event: alert for *needs you*, happy for *done*, worried for *failed*. Clicking a notification switches tmux to the agent's pane and brings the terminal forward. `notifier/install.sh` builds it into `~/Applications` (it needs the Xcode command line tools). Allow its notifications when macOS asks, or later in System Settings → Notifications → Wisp. Without it, `wisp` falls back to `terminal-notifier`, then to AppleScript, which can't jump.
- **Where it comes from:** Claude Code's hooks call `wisp hook claude <event>`, which hands the event to wispd and waits at most 30 ms for it. When wispd doesn't answer in time, the hook leaves the event in the spool and asks launchd to start wispd, which applies it when it starts; the hook never blocks Claude. Each event applies once, however many times it reaches wispd, and one that arrives late never overwrites a newer status. Every 5 s, wispd checks the statuses against `claude agents --json`, which catches an Esc interrupt or a Claude that exited; `wisp status-line` only reads what wispd has (`GET /v1/queue`), and prints nothing while wispd is down. wispd posts the notifications too: a status change that owes one is scheduled for 2 s later, and wispd posts it then, best effort, unless you looked at the pane meanwhile. It posts with the variables `wisp install-hooks` copied from your terminal into its launch agent (see Daemon), not with Claude's.
- **Other agents** can report too, with `wisp pane status <working|needs_you|done|idle|none> [--reason …]`.

### Putting tasks away

- **Archive** (`wisp archive`, `a` in the picker) saves the session's snapshot and stops it. The worktree, database and number stay. The task is hidden from `wisp list` (`--all` shows it), and `wisp resume` brings it back with its agents.

  It runs as a workflow (`archive`): until the session stops, a failure or a Ctrl-C leaves the task as it was, not archived, with its session running. Run from inside the session it stops, `wisp archive` switches the terminal to another session, then hands its run off to the background (`wisp: archiving <task> in the background; wisp resume <task> brings it back (log: …)`); `~/.local/state/wisp/logs/runs.log` gets its output. While another run holds the task, such as an agent's `wisp add` to it, `wisp archive` is refused as busy. `wisp resume` meets a run on the task first too: it finishes one cut short, such as an archive whose terminal closed, then resumes the task, and refuses while a run is parked or still going, naming it (`wisp resume --all` skips such a task and says why). An archive that finds the task resumed meanwhile ends in a conflict and leaves its session running.
- **Remove** (`wisp remove`) is for good. It:
  - runs teardown (the backend's drops its database);
  - stops its session (or, for one repo of a task, closes that repo's windows), the one tagged with the task's id; a session that only has the task's name, made before sessions were tagged, keeps running, and wisp says so. Its agents keep running in a worktree that is moved to the trash and then deleted, so what they write after that is lost: tag that session, or stop it, before you remove the task;
  - removes the worktree and its records;
  - once the task's last repo goes, stops the processes still listening in the task's port block that run in its folder (any other listener keeps running, and wisp says so), removes the task's folder, and frees the number.

  It runs as a workflow (`remove`): until the first worktree is in the trash, a failure or a Ctrl-C brings the session or the windows back and keeps every worktree, and teardown's undo says that teardown ran; after, it is finished. A remove that was stopped before the trash and goes on later (`wisp workflow resume`, or the next command on the task) checks first that the session, or the repo's windows, haven't been brought back meanwhile; if they have, it ends with a conflict, keeps every worktree, and you run `wisp remove` again.

  It refuses uncommitted changes, or commits that no remote has, unless you pass `--force`. The branch stays; `--delete-branch` deletes it if it's merged into the base branch (as the remote has it), its own upstream or the remote's default branch. A squash-merged branch doesn't count: its commits aren't in main. The worktree is moved into `<tasks_dir>/.trash` and deleted in the background, so `wisp remove` returns in a few seconds; `~/.local/state/wisp/logs/purge.log` logs it, and the next `wisp add` or tmux start finishes a deletion that was interrupted. Run from a window that the removal closes, `wisp remove` hands its run off to the background (`wisp: finishing in the background: wisp workflow show <display id> (log: …)`); `~/.local/state/wisp/logs/runs.log` gets its output, and tmux shows a message if it fails or parks. It also refuses if git can't tell what would be lost (`--force` overrides), and it never removes a repository's main checkout, even with `--force`.
- **Dormant** (☾) means no session and no activity for 30 days. Activity is a status change, a focus, or a commit.
- **Prune:** `wisp prune` lists dormant and long-untouched archived tasks, and records whose worktree is gone. It shows their unsaved work and disk use. `wisp prune --yes` asks about each: archive, remove or skip. It never forces a removal.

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

### Workflows

A command that changes several things at once runs as a **workflow run**: a saved plan of activities, done in order, each recorded as it finishes. A run that fails before its *pivot*, its point of no return, is undone in reverse; one that fails after it *parks*, keeping its task locked, until you resume or cancel it. A run whose process stopped (a closed terminal, a kill) is *interrupted*, and the next command on its task finishes it, or finishes its undo when it was being undone (see [Workflows run in-process](#workflows-run-in-process-until-the-daemon-runs-them)). `wisp migrate --yes` first finishes undoing any migrate run that was being undone, and skips a task whose undo it can't finish, naming the run.

Ctrl-C during a run, before its pivot, undoes it; at or after the pivot the run goes on. A second Ctrl-C stops it after the current activity and parks it.

- `wisp workflow list` has a row per run that hasn't ended: `RUN  WORKFLOW  TASK  STATE  AT  STARTED  BY`. STATE is `running`, `undoing`, `interrupted` or `parked`, AT the activity it is at, and BY `you` or `agent (<task>)`. `--all` adds the ended ones (`completed`, `cancelled`, `failed`), kept for 30 days.
- `wisp workflow show <id>` shows one run, by its display id or qid: its state, why it parked, the activity it is at, then each activity with its state, its tries and its error. While another process runs it, it redraws every 250 ms until the run ends or parks; Ctrl-C stops watching.
- `wisp workflow resume <id>` finishes a parked or interrupted run here, as whoever started it.
- `wisp workflow cancel <id>` undoes a parked or interrupted run here. A running one is asked to cancel, and its process undoes it after its current activity; `show` follows it until it ends. A run also parks going forward when wisp can't tell whether an activity happened, as after a crash; its reason says what it found, and `wisp workflow resume <id>` goes on, while `wisp workflow cancel <id>` undoes it before its pivot. Past its pivot a run can't be undone: `wisp workflow resume <id>` finishes it, or `wisp workflow cancel --abandon <id>` ends it as failed and leaves its work as it is. An undo parks when it can't tell whether an activity happened, as when a path holds something wisp didn't make; its reason says what it found. Clear that and `wisp workflow cancel <id>` finishes the undo, or `wisp workflow cancel --abandon <id>` ends the run as failed, deleting nothing and freeing its task.

A task with an unfinished run shows it everywhere tasks show. `wisp list`'s state cell adds `, <workflow> <state>`, as in `no session, remove parked`. `wisp info` has a `run` row: `<workflow> <state> at <activity>: <reason>; wisp workflow show <display id>`. In the picker, the task's row shows `⚠ <workflow> <state>` in place of its outcome, and its detail pane shows the `run` row as `<workflow> <state> at <activity> (wisp workflow show <display id>): <reason>`, the command first so a long reason can't cut it. Such a task shows before `.` is pressed, though it has no session or is archived. `wisp list --json` doesn't change.

An agent may resume or cancel only a run an agent of its own task started, and never abandon one.

## Configuration

`~/.config/wisp/config.toml`:

```toml
tasks_dir        = "~/.wisp/tasks"   # where every task's folder lives
# worktree_dir   = "~/worktrees"     # the old root, only to adopt or migrate worktrees from; no default
default_base_ref = "main"            # what wisp add branches from (else the current HEAD)
exec             = "mise exec --"    # in front of every setup, teardown and hook command

[[windows]]
name    = "claude"
command = "claude"

[[windows]]
name           = "server"
command        = "pnpm dev"
wait_for_setup = true                # start once setup has succeeded

[task]
settings = "~/work/.claude/settings.json"   # Claude settings every task gets, whatever repos it holds

[restore]
allow = ["claude", "omp"]            # agents that resume on restore (the default)

[repos."github.com/acme/backend"]
setup    = ["pnpm install", "pnpm run setup:cert"]
teardown = ["./scripts/drop-db.sh"]
```

`[task] settings` is a Claude settings file applied to every task. wisp writes each task folder's `.claude/settings.json` from it, plus a router entry (`wisp _hook PreToolUse` and `PostToolUse`, which you don't run yourself) that applies each repo's own hooks and permission rules only to work in that repo, whatever folder the agent started in. The old `[task] claude_settings` is ignored with a warning.

Setup runs in a `setup` window: one heading per command, logged to `~/.local/state/wisp/logs/`. The window closes when setup succeeds. When it fails, the window stays open with `r` to retry. `wisp resume` reruns a failed setup. Setup goes *stale* when `pnpm-lock.yaml` or `uv.lock` changes, and the picker then offers `s`, unless setup is running.

Teardown runs before `wisp remove` removes a worktree, blocking, in the worktree, or, when the worktree's folder is gone, in the folder you run `wisp remove` from, so give scripts an absolute or `~` path. A command that fails stops the remove and leaves the worktree. `setup` and `teardown` can be set at the top level and in each `[repos."…"]`; the top-level commands run first, then the repo's.

Each setup and teardown command gets:
- `WISP_NAME`, the task's name;
- `WISP_REPO`, the repo, as in `[repos."…"]`;
- `WISP_WORKTREE_PATH` and `WISP_SESSION_NAME`;
- `WISP_TASK_QID`, the task's qid (`qid::task:…`);
- `WISP_TASK_DISPLAY_ID`, its display id, which a rename doesn't change;
- `WISP_NUMBER`, once setup has run.

One hook is left: `after-worktree-rename`, in `[hooks]` or `[repos."…".hooks]`. It runs after `wisp rename`, blocking, in each worktree, and gets `WISP_OLD_NAME` too. It stays until database names switch from the task's name to `WISP_TASK_DISPLAY_ID`.

**Upgrading:** change these keys in `config.toml`, in `[hooks]` and each `[repos."…".hooks]`:

| Old | New |
| --- | --- |
| `before-worktree-remove`, `before-workspace-remove` | `teardown = [...]`, beside `setup` |
| `after-workspace-rename` | `after-worktree-rename` |
| `before-worktree-create`, `after-worktree-create`, `before-session-create`, `after-session-create`, `after-worktree-ready`, `before-session-remove`, `after-session-remove`, `after-worktree-remove`, `before-workspace-create`, `after-workspace-create`, `after-workspace-remove` | no longer run: move what they do to `setup` or `teardown` |

Until you do, each time the config loads, wisp warns on stderr:
- an old remove hook still runs, as teardown, after `teardown` itself: `wisp: config: before-worktree-remove is now teardown; move it to teardown = [...] in [repos."<url>"], beside setup, in <path>` (for a hook in `[hooks]`, `at the top level, beside setup` replaces `in [repos."<url>"], beside setup`);
- a `teardown` key inside `[hooks]` or `[repos."<url>".hooks]`, which is where renaming an old remove hook in place leaves it, still runs as teardown too: `wisp: config: teardown goes beside setup in [repos."<url>"], not in <section>; move it there in <path>` (for `[hooks]`, `at the top level` replaces `in [repos."<url>"]`);
- `after-workspace-rename` still runs as `after-worktree-rename`: `wisp: config: after-workspace-rename is now after-worktree-rename; rename it in <path>`. If both are set, `after-worktree-rename` wins;
- every other hook, including a name wisp doesn't know, doesn't run: `wisp: config: hook <name> in <section> of <path> no longer runs; wisp runs only setup, teardown and after-worktree-rename`.

### Numbers, ports and databases

Each worktree gets a **number** at its first setup: the lowest one free, kept until `wisp remove`. `wisp` passes it as `WISP_NUMBER` to setup, teardown, the rename hook and the tmux session, and `wisp info` shows it. Nothing else about ports or databases is built into `wisp`: per-repo setup scripts turn the number into them.

Keep the scripts outside the repo, such as in `~/.config/wisp/scripts/`, and have them write what they choose to the worktree's untracked `mise.local.toml`, where the dev server and the agents read it. A common scheme gives each worktree a block of 10 ports at `20000 + 10 × number`, and its own Postgres database, cloned from a template and named by `WISP_TASK_DISPLAY_ID` so a task rename never touches it:

```bash
#!/usr/bin/env bash
# backend.sh: a worktree's ports and its own database.
set -euo pipefail
base=$((20000 + 10 * WISP_NUMBER))
db="appdb_$WISP_TASK_DISPLAY_ID"
if [ "$(psql -d postgres -tAc "SELECT 1 FROM pg_database WHERE datname = '$db'")" != 1 ]; then
	psql -d postgres -c "CREATE DATABASE \"$db\" TEMPLATE appdb_template"
fi
printf '[env]\nPORT = "%s"\nDATABASE_NAME = "%s"\n' "$base" "$db" >"$WISP_WORKTREE_PATH/mise.local.toml"
```

A teardown script drops the database, with `DROP DATABASE IF EXISTS ... WITH (FORCE)`:

```toml
[repos."github.com/acme/backend"]
setup    = ["pnpm install", "~/.config/wisp/scripts/backend.sh"]
teardown = ["~/.config/wisp/scripts/backend-remove.sh"]
```

## Daemon

`wispd` is wisp's background daemon. It runs as `wisp _daemon`, the same binary, under a launch agent. It is required: it owns the database, runs its migrations, and answers `wisp list`, `wisp info`, `wisp workflow list` and `wisp workflow show`, and the picker's reloads. `wisp install-hooks` installs it, and a `wisp` command that needs it asks launchd to start it when it isn't running, then waits for it. Claude Code's hooks and `wisp pane` hand their events to it and never open the database, nor does the router (`wisp _hook`): it asks wispd which repos' hooks and rules apply to a tool call, waiting at most 150 ms, then runs the hooks itself. When wispd doesn't answer in time, or answers with no decision it can use, the router asks you before the call runs (PreToolUse) and runs no repo hook; a PostToolUse wispd didn't answer goes to the spool instead. The router's own failures before it read any repo's rules (input it can't read, a call with no folder, a crash) ask you too on PreToolUse, and let a PostToolUse through; each goes to `logs/hook.log` and the event log with what went wrong and the call's length, never its text. The status line and `wisp jump` read its queue. It runs the status check every 5 s and posts the notifications. Each status change, each turn and each notification asked for is an event in the event log. wispd's consumers read them in order: `status/notify` schedules the note a status change owes, and `desktop` posts each notification asked for. Once an hour wispd deletes those events when they are more than a week old and every consumer it runs has read them, and forgets the hook events it applied more than a week ago; a task's own history stays for good. The other commands still open the database themselves until later stages, and none of them migrates it.

- `wisp daemon install` writes `~/Library/LaunchAgents/dev.wisp.daemon.plist` and loads it, so launchd starts the daemon at login and again if it fails. A daemon that can't start (a damaged database, a bad `config.toml`) logs why, then waits 30 s before it exits, so launchd doesn't retry it every second. The plist gives the daemon your `PATH`, and `XDG_STATE_HOME`, `WISP_TMUX_SOCKET` and `TMUX_TMPDIR` when they're set, so it finds the same state folder and tmux server you do. It also carries what wispd's notifications and status check read from your terminal, when set: `__CFBundleIdentifier` (the terminal a click on a notification brings forward), `WISP_NOTIFIER`, `WISP_NOTIFIER_APP` and `CLAUDE_CONFIG_DIR`. `--dry-run` prints the plist and the `launchctl` commands, and runs nothing. Run it again after moving `wisp`, or after changing one of those variables; `wisp install-hooks`, run from your terminal, rewrites it too.
- `wisp daemon status` shows the launch agent, the daemon's build, pid and uptime, and the spool; when the daemon is down, the log's last 10 lines. It exits 1 when the daemon doesn't answer.
- `wisp doctor` reports what wispd knows: its build and uptime against this `wisp`'s (and how to end a mismatch), launchd's state, the spool's counts, each parked or interrupted workflow run with the `wisp workflow show` command for it, and each failing event consumer (`consumer <name> failing since <time>: <error>`). It prints `all good` when there is nothing to report. It exits 1 when wispd doesn't answer (it never starts wispd), with the log's last 10 lines, and when a consumer is failing. Agents may run it: it only reads.
- `wisp daemon logs` prints the log's last 50 lines (`-n N` for another number); `-f` follows it.
- `wisp daemon uninstall` unloads the launch agent and removes the plist. It keeps the log and the spool, and doesn't touch `wisp.db`.

Agents can't install or uninstall it. When you build a new `wisp` over the old one, the daemon sees it and restarts on the new build within about 11 seconds (it checks every 10 s, and launchd waits 1 s before it starts it again).

It keeps its files in the state folder (`~/.local/state/wisp/`, or `$XDG_STATE_HOME/wisp/`), which it keeps at mode 0700:

| File | Is |
| --- | --- |
| `wispd.sock` | the socket (mode 0600); the daemon answers only your user |
| `wispd.lock` | held by the running daemon, so only one runs |
| `logs/wispd.log` | the daemon's output, written by launchd |
| `wisp.db`, `-wal`, `-shm` | the database; the daemon migrates it, and until later stages the commands also write it |
| `backups/` | `wisp-before-<N>.db`, the copy taken before migrating to N, kept for good; `wisp-<date>.db`, the daily backup, the newest 7 kept |
| `spool/` | in `new/`, hook and `wisp pane` events the daemon didn't take within 30 ms, the router's blocks and errors, and the tool calls whose PostToolUse it didn't answer within 150 ms (their names only). The daemon applies them when it starts and every 2 s, each once, and deletes each as it applies; one more than a week old is dropped, and one from a newer build waits for it. An entry that isn't an envelope goes to `bad/`, kept for you to look at. `tmp/` holds entries being written; one left there an hour is deleted. They hold no tokens, no prompt you send Claude and no tool's input or output, but a `SessionStart` keeps Claude's command line, which wisp records to resume it: when you start Claude with a prompt (`claude "fix the build"`), that prompt is in it |
| `spool/kicked` | its time spaces the requests that launchd start the daemon from hooks, the status line, Tab completion and the picker, 2 s apart |

To ask it by hand:

```bash
curl --unix-socket ~/.local/state/wisp/wispd.sock http://wispd/v1/version
curl --unix-socket ~/.local/state/wisp/wispd.sock http://wispd/v1/doctor
```

### Workflows run in-process until the daemon runs them

Until stage 7b-4, the daemon runs no workflow. A command that starts a workflow run executes it itself, in the foreground:

- The first Ctrl-C before the run's pivot lets wisp finish the current activity, then undo the done ones (`wisp: cancelled: <workflow> of <task> undone`). A command the activity runs in the foreground, such as `remove`'s teardown, gets the Ctrl-C too, since it shares your terminal: it may stop part-way, and wisp says `wisp: <activity> failed: <error>` before it undoes the run, which still ends cancelled. At or after the pivot it says `wisp: past the point of no return; finishing`, and the run goes on.
- A second Ctrl-C stops the run after the current activity and parks it. A third is Go's default: the process ends, and the run is interrupted.
- A hang-up or a shutdown (SIGHUP, SIGTERM) stops the run after the current activity, with no owner.
- A run that would stop the session the command runs in is handed off to `wisp _run <run id>`, detached, with its output in `~/.local/state/wisp/logs/runs.log`. When that run fails or parks, tmux shows `wisp: couldn't finish <workflow> of <task>: <err>; wisp workflow show <display id>` until you press a key.

A run is *interrupted* when it is running or undoing and its owner process has stopped. The next command that needs that task finishes it first, in a `wisp _run` child, under the run's own caller and environment, and says `wisp: finishing the <workflow> of <task> that was cut short (run <display id>)`. A run cut short while it was being undone finishes its undo instead, after `wisp: finishing the undo of the <workflow> of <task> first (run <display id>)`; then `wisp: the <workflow> of <task> is undone; going on`, and the command goes on. It does so only for you or for the run's own caller; an agent meeting your run gets `<task> has an unfinished <workflow> started by the user; ask the user`.

A run that has just started is its command's from the start, so it never reads as interrupted while that command runs. A run handed off has no owner for the few milliseconds before `wisp _run` claims it, so for that moment it reads as interrupted.

`wisp _run` refuses agents, as its environment alone says (a `WISP_AGENT` token or `AI_AGENT`): when an agent's command hands it a run, it runs under that agent's processes. Wisp starts it without an agent's variables (`CLAUDECODE`, `AI_AGENT`, `WISP_AGENT`), with the run's qid, and it runs the run as the caller stored with it, never as whoever runs it. A run never stores `WISP_AGENT`.

## State

Everything `wisp` knows is in `~/.local/state/wisp/wisp.db` (SQLite):
- worktrees, and which task each is in;
- tasks;
- ids: a task, worktree, pane or agent is identified by a qid (`qid::task:<uuidv7>`), and keeps the 8-character display id it had before. `wisp explain` prints and accepts a pane's display id; a task's display id reaches scripts as `WISP_TASK_DISPLAY_ID`; tmux tags set before migration 16 hold display ids. Tasks are still named by name;
- each task's tmux session and its snapshot, and each task's port block (its `WISP_NUMBER`);
- the event log: who did what to each task, and every hook block, kept for good; and each agent's activity (`status.changed`, `turn.started`, `turn.ended`, `notification.requested`), kept a week once wispd's consumers have read it;
- the ids of the hook events wispd applied (`hook_inbox`), kept a week, so a spooled copy of one applies nothing;
- each agent's conversations, status, status history (90 days kept) and resume command;
- setup runs (the last 20 per worktree), and each setup window's status;
- pending notifications: each needs you or done that notifies waits 2 s in `pending_notification`, and is dropped if you look at the pane first. wispd's `status/notify` consumer schedules it from `status.changed`; every 250 ms wispd asks for the due ones (`notification.requested`), and its `desktop` consumer posts them.
- workflow runs (`workflow_run`, `workflow_activity`, `workflow_lock`): each run's plan, how far each activity got, its caller, its environment without secret-named variables (TOKEN, KEY, SECRET, PASSWORD, PASSPHRASE, CREDENTIAL or AUTH in the name), and the task an unfinished run holds. An ended run is kept 30 days, without its environment.

The `logs/` folder beside it holds `runs.log`, the output of workflow runs handed off to the background (`wisp _run`), and `purge.log`, the trash's purges.

`wisp` writes a backup each day to `backups/` beside it and keeps 7. Before wispd migrates the database, it also keeps a copy as it was, `wisp-before-<N>.db`, for good; no other wisp process migrates it. `wisp db restore` puts the newest daily backup back; when a newer wisp has migrated the database past this build, it puts back the newest pre-migration copy this build can open. It refuses while wispd runs or launchd has it loaded: run `wisp daemon uninstall`, then `wisp db restore`, then `wisp install-hooks`. When `wisp.db` is missing and `backups/` holds copies, wispd doesn't start: it logs that `wisp db restore` puts one back, rather than make an empty database. To start afresh instead, move `backups/` aside.

`XDG_STATE_HOME` moves the state folder. `WISP_TMUX_SOCKET` points `wisp` at another tmux server (`tmux -L`), which is how the tests stay off your real sessions. `WISP_NOTIFIER=off` turns notifications off. wispd runs under launchd, so `wisp install-hooks` copies these into its launch agent when they're set, with `TMUX_TMPDIR`, `CLAUDE_CONFIG_DIR`, `WISP_NOTIFIER_APP` and your terminal's `__CFBundleIdentifier` (the terminal a click on a notification brings forward): run it again from your terminal after changing one.

## For agents

`wisp install-hooks` also installs a skill for agents, `~/.claude/skills/wisp/SKILL.md` (and updates it; it leaves a file that isn't wisp's alone). It tells an agent working in a task how to set the task's outcome line (`wisp about`), name its own conversation (`wisp title`, which wisp's UserPromptSubmit hook applies on your next message, replacing a `/rename`; the hook also reminds the agent to rename with your first message and after the task's goal changes), add a repo (`wisp add --repos`), start a separate task, mark its task ready to remove when its work is merged or abandoned (`wisp done`), and read wisp's setup, ports and database. `wisp install-hooks --remove` takes it out with the hooks.

An agent acts on its own task and its sub tasks, all the way down, and on nothing else. A command is an agent's when it sends a token (`WISP_AGENT`), when `AI_AGENT` is set, or when Claude Code runs between it and its tmux pane's first process; `CLAUDECODE` alone is you (`caller.Decide`). A token that matches its open agent names that agent (an ended agent's names no task); otherwise its task is the one its own process's tmux pane belongs to; an agent outside any wisp pane has none, so it may only start a new task. tmux's windows, the picker, prefix + N and resumed runs never get an agent's variables. Every command that changes a task follows this table, wisp's internal ones included (`setup --run`, and the `_run` that finishes a run under its caller); wisp refuses the rest, and says to ask you:

| | Its own task | Its sub tasks | Anything else |
| --- | --- | --- | --- |
| add a repo, rerun setup, set the outcome line, name its conversation, mark it ready to remove | yes | yes | no |
| remove a worktree | only ones its task's agents added | yes | no |
| archive, rename, resume, remove the whole task | no | yes | no |
| lose work (`--force`, `--allow-unpushed`) | no | no | no |

These are yours alone, and refuse every agent: the picker, `wisp jump`, `wisp migrate`, `wisp db restore`, `wisp import`, `wisp install-hooks` (with or without `--remove`), `wisp workflow cancel --abandon`, and `wisp daemon install` and `uninstall`. An agent may resume or cancel a workflow run only when an agent of its own task started it. `prefix + s` and `prefix + N` run the picker and `wisp jump` as you, even on a tmux server started from Claude Code.

Every agent window's command runs through `wisp agent claude -- <command>`, which wisp types for it when the command runs Claude by a program on `PATH` (on `wisp add`, restore and resume). A line the shell must run itself, one that starts with a builtin such as `exec`, a variable, or a `claude` that is an alias or function, is typed as it is, and its agent starts without a token. It asks wispd to start the pane's agent (`POST /v1/agents`) and runs the command in its own place with that agent's token in `WISP_AGENT`, so wisp knows the agent by its token, not only by its processes. The token reaches only that process and what it runs: not the pane's shell, tmux's environment, a stored workflow run or wispd's log, and wispd keeps only its hash. When there's no token to give (outside tmux, wispd not answering, a pane outside every wisp task, or an agent asking), it says why on stderr and runs the command without one; a program it can't find or run goes to your shell (`$SHELL -c`, or `sh`), so the agent always starts. An agent that ends and comes back (a resume of its conversation, restore) holds no token until wisp gives it a new one. An agent may run `wisp agent`, but wispd never gives it a token.

A Claude you start yourself in a wisp task's pane (you type `claude`) gets its token from its `SessionStart` hook. When Claude holds no token yet, the hook asks wispd once for the pane's agent's (`POST /v1/agents/own`, which finds the pane from the hook's own processes) and appends `export WISP_AGENT=<token>` to Claude's env file (`$CLAUDE_ENV_FILE`). Claude Code sources that file for its Bash tool, never for the pane's shell. A `/clear` or compaction asks for none while the file's token still names the pane's open agent, and a subagent or a `claude -p` run never asks. A file whose token no longer works (the agent ended, or a `/resume` brought it back, which leaves it no token) loses that line, and gets a new token in its place. When wispd gives none (the pane's agent holds a token already, or wispd isn't answering), the file is left exporting no token, so the parent check decides: a dead token would make Claude an agent with no task. A Claude that `wisp agent` started holds its token already and asks for none, but its file loses any line whose token no longer works too, since Claude's Bash would source that token over the one Claude holds. The file is made 0600 before the token goes in, and a symlinked env file is left alone. When wispd doesn't take the `SessionStart` within 30 ms, the hook spools it and removes every token line from the file, since it can't tell a dead one from a live one; when wispd doesn't give a token within 300 ms, Claude starts without one. Either way the hook says why in `hook.log`, and the parent check still finds Claude. The token never goes to `hook.log`, the spool or wispd's log: the hook sends only each line's agent id and its token's hash. Whether Claude Code keeps the same env file when you `--resume` a conversation is not yet checked against a real Claude; wisp doesn't rely on it, since the hook removes a line whose token no longer works either way.

wispd decides who is calling for every request that authorizes something, from the same evidence as the CLI, and only when it needs to: reads such as `wisp list` never pay for it. `POST /v1/agents/own` answers 404 when the caller's pane has no open agent, 403 when the caller sent a token, and 409 when the agent already holds a token or ended while the request ran. `POST /v1/restart` stays open to agents, so an agent's command can pick up a new build. `wisp daemon install` and `uninstall` are a rule in `policy.yaml`, like the rest.

Reads such as `wisp list` and `wisp info` stay open, and so does `wisp prune`, whose answers run `wisp archive` and `wisp remove`. So do `wisp tmux-init`, which sets only wisp's own hooks and keys, and the plumbing Claude Code's and tmux's hooks run as the agent: a pane's status, that you've seen it, and its resume command (`wisp pane`, `wisp hook`, `wisp snapshot`, `wisp status-line`). wisp doesn't check that plumbing against the table until stage 7, which checks who is calling.

`wisp install-hooks` also tells Claude Code to trust your tasks folder (`tasks_dir`) by setting `hasTrustDialogAccepted` for it in `~/.claude.json`, or in `$CLAUDE_CONFIG_DIR/.claude.json`. Claude Code treats a trusted folder's subfolders as trusted too, so a new task's agent starts on its brief without stopping at the "do you trust this folder?" prompt. `--remove` leaves that trust in place, since you may have given it yourself.

`wisp install-hooks` also installs or updates wispd's launch agent, as `wisp daemon install` does, after it writes the hooks and before it touches the database; it fails when wispd doesn't answer, with the hooks left written. `--remove` leaves wispd installed. It links each existing task's repos' skills into its folder (see Tasks), so a task made before wisp did this gets them, and says `wisp: linked <n> skills in <task>` for each task whose links changed. It links the skills after wispd answers, since reading the tasks goes through wispd, which makes the database when there is none.

## For contributors

The words in this README and in wisp's output map onto the code's types:

| Word | Code | Is |
| --- | --- | --- |
| task | `task.Task` | the container: a folder `~/.wisp/tasks/<name>`, one tmux session; the `task` table holds its name and folder, the `session`, `snapshot` and `port_block` tables the rest |
| worktree | `task.Worktree` | one repo's part of a task (`<task>/<repo>`), the `worktree` table; a lone task has one |
| repo | `Worktree.Repo`, `RepoName` | the repository the worktree is a checkout of |

"Workspace" is a retired word: don't use it in code, comments or messages. It survives only in the old migrations' SQL and in the old JSON folder that `wisp import` reads.

### Workflows

A command that changes several domains at once runs as a workflow run (see [Workflows](#workflows)). The engine is `lib/domain-platform-workflow`: runs, their activities, the pivot and undo, probes, parks, and one run per task. The workflows are in `lib/domain-orchestration` (`add`, `remove`, `migrate`, `archive`, `rename`), each a `Plan`, a `Workflow` with its activities, and the `Steps` its command fills (`command/<workflow>_steps.go`). Each activity calls domain services (`service.go` in each domain), which check the policy as the run's caller, carried in the context. `command/workflow_run.go` registers the workflows, starts runs (`startRun`), runs them in the foreground or hands them off to `wisp _run`, and finishes interrupted ones. `lib/domain-platform-workflow/README.md`, "Adding a workflow", has the steps, and `lib/domain-orchestration/README.md` each workflow's table.

A test build (`go test -tags wisptest`, or `go build -tags wisptest`) adds the failpoint `WISP_FAIL_ACTIVITY=<workflow>/<activity>=<fail|conflict|pause|die>`, which the end-to-end tests use to stop a run where they choose.

### Errors and exit codes

Code below the apps returns `errs` errors (`lib/common/errs`), each with a code (`usage`, `not_found`, `refused_for_agent`, `conflict`, `parked` or `internal`; an error with none is `internal`), and never exits. Nothing outside `main.go`'s `main` calls `os.Exit`, `syscall.Exit` or the standard library's `log.Fatal*`; `TestOnlyMainExits` in `main_test.go` fails on a call that does.

`main.go`'s `run` returns each command's error to `cli.Finish` in `apps/cli`, which prints the text on stderr and gives the exit code. Commands don't print their final error themselves. A `Plain` error (a usage text) prints as is, a `Quiet` one prints nothing because the command already said what failed, and any other prints as `wisp: <message>`. Plain and Quiet count only on the outermost error: an error that wraps one prints as `wisp: <message>`.

Every failure exits 1, whatever its code:

- 1 is what every failure exited with before codes existed, so nothing a script or the picker reads has changed.
- Nothing reads more than zero or non-zero: the picker runs `wisp remove|archive|setup|resume|add` and reads only the failure and the last line of output, and tmux's `run-shell` shows "returned N" for any non-zero N.
- 2 is Claude Code's "block". Go's `flag` package and shells exit 2 for bad usage, so a usage code of 2 would let a misconfigured `wisp hook` block an agent.
- The code is still carried in every error, so telling callers apart later means changing one row of `apps/cli`'s table.

The exits that aren't a command's error stay in `main.go`:

- `wisp`, `wisp help`, `--help` and `-h` print the usage block on stdout and exit 0.
- An unknown command prints `unknown command: <x>` and a blank line on stderr, then the usage block on stdout, and exits 1.
- `_daemon` exits with `wispd.ExitCode` (0, 75 or 1), which launchd reads. 75 means "start me again".
- `_hook` exits with the router's answer to Claude Code: 0 for the router's own failures, which on PreToolUse print the answer that asks you, or a repo hook's own code, so a repo hook's 2 still blocks, as that repo meant.
- A command in `main.go`'s `background` set, or Tab completion, whose move of ws's old state fails exits 0 and prints nothing. The set is the commands you don't type: Claude Code's and tmux's hooks, the status line and what wisp starts detached or in a child (`hook`, `pane`, `status-line`, `snapshot`, `_watch-agent`, `_purge`, `_hook`, `_run`, a test build's `_test-run`, and `_daemon`). `_daemon` moves ws's state itself, before wispd opens the database: a failed move stops it starting, exit 1, with the reason in `logs/wispd.log`. A command that finishes an interrupted run reads the run's state after its `_run` child exits, so a child that stops quietly this way doesn't pass for one that finished.

Hooks never exit 2 except to pass on a repo hook's own answer. A panic in `wisp hook` exits 0 with the panic on stderr, so a bug in wisp can't block Claude Code; other commands keep Go's default for a panic.

### Reading: the composer

Every UI reads tasks the same way. `wisp list`, `wisp info` and the picker read them through wispd, which calls `view.Composer.Gather` (`lib/domain-orchestration/view`); it makes every database read in one read-only transaction, then asks `ps` once per owner of an unfinished workflow run, then asks tmux once, then reads git and the files. `view.Assemble` turns what it read into one `view.Item` per task, with no I/O, and the UI renders those Items. A database error fails the whole read: `list` and `info` exit 1 with it, and the picker keeps its rows and shows `reload: <error>`. When wispd is down the picker shows `reload: wispd isn't answering`, keeps its rows and has launchd start it; it restarts itself when wispd runs another build. tmux, git and file failures read as nothing running, no commit, or no branch, as before.

Each rule an Item shows stays in the domain that owns it (`task.Dormant`, `task.Archived`, `status.Before`, `runs.WantsRerun`, `ports.Block`, …), and `Assemble` is its only caller for display, so the three UIs can't disagree. wispd keeps one `Composer` for its life, whose caches keep the picker's reload each second from running git or hashing lockfiles every time; `list` and `info` share them. To show something new, add a read to `Gather`, a field to `Facts` and the `Item` field `Assemble` sets: `lib/domain-orchestration/README.md`, "Adding a fact", has the steps.

`wisp explain` and restore still read through their own joins in `domain-status` and `domain-agent`. The daemon already serves `Gather` to `list`, `info` and the picker; these move to it in later stages, when `Item` moves into `wire`. So does `wisp prune`, which isn't a UI: it reads `task.List` and tmux's sessions itself, and calls `task.Dormant` with the age you give it, to decide what to offer to archive or remove.

### SQL and sqlc

Every domain's SQL is in a `queries.sql` next to its code, and sqlc turns it into `internal/db`, which nobody edits. After a migration, regenerate in this order: write the migration, run `go test ./lib/gateway/sqlite -run TestSchemaFileIsCurrent -update` to rewrite `schema.sql`, then `mise exec sqlc@1.31.1 -- sqlc generate`. Commit what both write. `sqlc diff` must then exit 0.

In a query, write every `sqlc.arg` before any `sqlc.slice`. For an optional filter, write `col = sqlc.narg(x) OR sqlc.narg(x) IS NULL`, in that order; the reverse makes sqlc type the argument `interface{}`. For an optional `IS NOT NULL` filter, use a boolean toggle, as `lib/domain-status/status/queries.sql` does: `(col IS NOT NULL OR NOT CAST(sqlc.arg(x) AS BOOLEAN))`.

The latest-agent subquery is copied into each query that needs it, and `lib/domain-agent/agent/latest_test.go` fails if a copy drifts. A package may keep SQL that sqlc cannot express in a `raw.go`, listed in its README; no package has one today.
