# Rank the features and assemble the spec

Type: grilling
Status: resolved
Blocked by: 07, 08, 09, 10, 11, 12, 15, 17

## Question

Rank every decided feature into an order to build, and assemble the spec for the next version of `ws` as an ERD.

- Pull in the smaller features too:
  - jump keys for the last agent and the next one that needs you
  - an "explain" command for a wrong status
  - killing a workspace's dev servers when it's removed
  - refreshing the README, which still describes `wt`
  - an optional sidebar pane that shows the `ws pick` view all the time
  - a Linux notifier backend
  - generating a task folder's `.claude/settings.json` from each repo's hooks and permission rules, with each hook scoped to its own repo (see [Names, tasks and task folders](17-names-and-tasks.md))
- Place the cleanup features from [When a workspace is stale](10-workspace-cleanup.md): `ws archive`, `ws prune` with its safety checks, `ws remove` deleting the folder, and the import adopting unrecorded worktrees as archived.
- From [How the workspace list looks and behaves](11-workspace-list.md): rebinding `prefix + s` to `ws pick`, `ws info <name>` for the facts left out of the list, whether the table layout becomes `ws list`'s output, and whether `ws rename` exists (the picker leaves renaming out).
- From [How restore after a restart works](12-restore-after-restart.md): the tmux hooks to install (`after-new-window` and `after-split-window` setting `@ws_pane`, and saves on create, kill and rename), `ws hook claude` for `SessionStart` and `CwdChanged` in `~/.claude/settings.json`, `ws pane set-resume`, `ws resume --all`, `restore.allow` in `config.toml`, and setting `cleanupPeriodDays` to 180.
- From [How the state database is designed](15-state-store.md): `ws.db` with its schema and migrations, the import of the JSON records with `ws import --dry-run`, daily backups and `ws db restore`, and the picker restarting itself on a newer schema.
- List the app prerequisites from [How ports and databases are kept apart](09-ports-and-databases.md) (backend listen port, frontend dev API URLs, test env sourcing). No tickets are filed for them.
- Mark what ships first and what can wait.

## Answer

**The spec is the ERD [ws next: status, setup in a window, a live picker and restore](../../../erds/ws-next.md). It builds eight milestones in order, each usable on its own, and milestones 1–4 are the first version to switch to day to day.**

**Build order:**
1. **Foundation:** `ws.db`, migrations, the import of the 30 JSON records, ids, `repo/name` names, session rows, backups and `ws db restore`. Everything else stores into it.
2. **Setup in a window:** the `setup` key, `exec = "mise exec --"`, the setup window with logs, rerun, *stale*, and frontend's pre-commit hooks. It ends the 20–44 s wait on every `ws add`, the biggest daily cost for the least work.
3. **Session status:** `@ws_pane`, `ws install-hooks`, `ws hook claude`, window icons, the "needs you" queue with `prefix + N`, the 5-second check, notifications, and `ws explain`.
4. **The picker:** `ws pick` always running on `prefix + s` in layout H, plus `ws info`, the `ws list` table and the README rewrite.
5. **Restore:** snapshots, `ws pane set-resume`, `SessionStart` records, `ws resume --all` and `ws resume <name>` from a snapshot. After the daily features, because the machine had run 27 days without a restart.
6. **Numbers, ports and databases:** numbers at first setup, the per-repo scripts and `appdb_<name>`. Several backends wait on the app prerequisites.
7. **Cleanup:** `ws archive`, the stricter `ws remove` (which also stops dev servers in the port block), dormancy, `ws prune`, and adopting the 83 unrecorded worktrees.
8. **Tasks:** task folders, one session per task, the parent Claude config, qualified names and `ws rename`. Last, since only 1 of 124 workspace names (`search-cleanup`) exists in two repos.

**What ships first:** milestones 1–4. Then 5–8, one at a time.

**The smaller features:** `ws explain` with status (it reads `status_events`); `ws info` and the `ws list` table (layout B as plain text) with the picker; stopping dev servers on remove with cleanup; the README rewrite at the end of the first version. The jump keys are covered by `prefix + N` and the picker's `n`. Waiting with no milestone: the sidebar pane, the Linux notifier, and generating task-folder Claude settings from each repo.

**`ws rename`** was already decided by [Names, tasks and task folders](17-names-and-tasks.md): it exists, workmux-style, and lands with tasks. Only the picker leaves it out.

**How it's built:** the current code (about 1,000 lines, last changed 2026-03-12) is changed in place on the `ws` branch, keeping every command working after each step. The picker is written fresh as a `pick` package, with `prototype/ws-pick` as a reference only.

**The ERD** follows the usual ERD template: problem statement, the three options from [Build or adopt](06-build-or-adopt.md), then the milestones with build slices, the SQL schema, Mermaid sequences (a status hook, `ws add` with setup, opening the picker, `ws resume --all`), the command list, the `config.toml` reference, and the app prerequisites as an appendix. Each milestone ends with a checklist of build slices sized for one session. They become Linear issues only after Yousef approves the ERD; nothing is filed now.

**Chosen while writing the ERD**, small enough not to need their own decision: Claude hooks all go through `ws hook claude <event>`, which calls the agent-agnostic `ws pane status` and `ws pane set-resume`; the tmux side is installed by one `run-shell "ws tmux-init"` line in `tmux.conf`; the 5-second check is `ws status-line`, run by the status bar; the parent Claude config for task folders is `[task] claude_settings` in `config.toml`.
