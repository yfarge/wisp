# domain-orchestration

Only coordination: the workflows behind each command, and the read composer.

Owns the workflows behind add, archive, remove, rename, restore, resume, migrate and prune, and `view`, the read composer. `add`, `remove`, `migrate`, `archive` and `rename` run on the workflow engine (`domain-platform-workflow`).
It is the only code that changes several domains at once. `prune` reuses archive and remove.
It owns no data of its own and no tables.

`restore`, `resume` and `prune` have no workflow until stage 7b (Decision 17); `resume.Rebuild` rebuilds a stopped task's session, from its snapshot or from `[[windows]]`, and gives the agents to start (`agent.Starts`), for wisp resume, restore and the workflows' steps that bring a session back. wisp resume and wisp resume --all only go forward, and running them again picks up where they stopped; they start agents, which 7b changes, and restore at login becomes the daemon's. wisp setup waits too: its runs report to the daemon in 7b. `prune` runs `wisp archive` and `wisp remove`, one per answer, so each answer is a run of its own already.

## `Steps`: what stays in wisp's command

`add` has no `Steps`: wispd runs it, and its steps live here (`add/steps.go`). Each other workflow's activities call domain services, each in its domain's `service.go`, for records, git, the trash, teardown, stopping a session or closing windows, and ports. The rest of their steps stay in wisp's command until their commands move to wispd (Decision 16), as they read the root `config`, which this domain can't import. What a session is made of is no longer among them: the layout is `session.Layout` and `session.Open`, rebuilding a stopped session is `resume.Rebuild` with `agent.Starts`, and the task's Claude settings are `claude.WriteTaskSettings`; the steps in `command` call those. What stays is each workflow's own wiring of them, linking Claude's folders for a moved task's conversations, the rename hooks, snapshots, and switching terminals away and back.

Each workflow declares a `Steps` struct of functions, and `command` fills it (`command/<workflow>_steps.go`). Every `Steps` function but `migrate`'s `ClientsOn`, a read, checks the policy first, with the caller from its context, as the domain services do, and refuses with no caller:

| `Steps` function | Key |
|---|---|
| `remove`'s `OpenRepoWindows` (an undo) | `task/add-repo` |
| `remove`'s `ResumeSession` | `task/resume` |
| `archive`'s and `remove`'s `CaptureSnapshot` | `session/stop` |
| `archive`'s `Archived` | `task/archive` |
| `remove`'s `Purge` | none of its own: the `purge` activity checks `worktree/remove` on each worktree first; `Purge` refuses only with no caller |
| every `migrate` step (`CaptureSnapshot`, `SwitchAway`, `SwitchBack`, `ResumeSession`, `LinkConversations`, `Settings`; `ClientsOn` only reads tmux) | `task/migrate` |
| `rename`'s `LinkConversations`, `RunRenameHooks` | `task/rename` |

In 7b these bodies move into the daemon's domains and `Steps` goes.

## `view`: the read composer

`view` is how every UI reads tasks: wispd calls `Composer.Gather`, then `Assemble`, and serves the `[]Item` it gets as `GET /v1/tasks` and `GET /v1/tasks/{ref}`; `wisp list`, `wisp info`, the picker and Tab completion read them from there and render them. `Facts` holds what the database, tmux, git and the files said, in each domain's own types and keyed by its ids; `Item` holds only derived values, in Go's built-in types and `time.Time`, with no methods. `wire.Task` is `Item` on the wire, with the same fields and JSON names.

**What `Gather` reads, in order** (Decision 3):

1. In one read-only transaction (`readDB`), so every read sees one moment: tasks (`task.All`), which worktrees are in which task (`members.All`), worktrees (`worktree.List`), sessions (`session.AllIn`), task numbers (`ports.Numbers`), each worktree's latest and latest successful setup run (`runs.LatestFor`, `runs.LatestSuccessFor`), the placed panes that have a status (`status.Reporting`), the newest conversation of each of their agents (`conversation.Latest`), and the unfinished workflow runs, running, undoing or parked, with their activities (`run.Unfinished`), by task.
2. `ps`, once per distinct owner of those runs, and not at all with none: whether it still runs (`process.Alive`), by run, in `Facts.RunOwners`. An owner `ps` can't check counts as running, as the engine counts it.
3. tmux, once: `session.Running`, each running session's windows by tmux name.
4. git and the files, for each worktree in a task: whether its folder is a worktree (`worktree.IsWorktree`), whether it is in the old layout (`task.InOldLayout`), its branch (`worktree.Branch`), the setup lock while its latest run is unfinished (`runs.Locked`), and its lockfiles' hashes once a run succeeded (`runs.LockfileHashes`). Then the last commit (`worktree.LastCommit`) of each worktree of a task whose session isn't running, with git at most 8 at a time.

**What fails it** (Decision 4). Any database error fails `Gather` with no partial `Facts`, and the error names the read, as in `reading panes: …`. `wisp list` and `wisp info` exit 1 with it, as wispd answers it; the picker keeps its rows and shows `reload: <error>`, and `reload: wispd isn't answering` when wispd is down. Nothing else fails it: tmux failing reads as nothing running, no server included. Any other tmux error, or tmux output where no window parses, goes to `Composer.Report`: wispd logs it, once for each change of its text. git failing reads as no last commit; a branch that can't be read as `""`; a setup lock that can't be opened as not held; a run's owner that `ps` can't check as still running. A done `ctx` between the stages returns its error.

**The caches** (Decision 5) live in the `Composer`:

- last commit times, by path, for 5 minutes;
- the setup lock, by worktree, for 3 seconds, read again at once when a newer run starts;
- the lockfiles' hashes, by worktree: after 3 seconds it stats the lockfiles again, and hashes them only when one's size or modified time changed.

Setup runs and workflow runs, and whether a workflow run's owner still runs, are read fresh every time. wispd keeps one `Composer` for its life, and every reader shares it: the picker's reload each second runs no git and hashes nothing it hashed before, and `list` and `info` read the same caches.

**Rules stay with their owners.** `Assemble` does no I/O, and it is the only caller, for display, of `task.Dormant`, `task.Archived`, `status.Before`, `status.MostUrgent`, `runs.StateFrom`, `runs.StaleFrom`, `runs.WantsRerun`, `ports.Block`, `run.Interrupted` and `run.Run.At`. A UI reads the fields `Assemble` set (`Dormant`, `Archived`, `Attention`, `Since`, `PortFirst`, `Repos[].Setup`, the order of `Agents`, `Run`) and computes no rule of its own. `prune` isn't a UI and doesn't read through `view` until stage 7: it decides what to offer to archive or remove from its own rows (`task.List`, tmux's sessions, `task.Dormant` with your age).

**Adding a fact.** A new fact takes three things, each with an `Assemble` table test (`assemble_test.go`), and each new batched read also gets a `Gather` test against SQLite in `t.TempDir()` (`gather_test.go`):

1. a read in `readDB`, in the transaction, or a tmux, git or file read in `Gather`;
2. a field in `Facts`;
3. the `Item` field it sets, in `assembleTask`.

A rule that derives the field lives in the domain that owns it, and `assembleTask` calls it.

Workflow runs came this way (Decision 8): `run.Unfinished` in `readDB`, `Facts.Runs map[task.ID]run.Run` and `Facts.RunOwners map[run.ID]bool`, and `Item.Run`, a `RunRow` set in `assembleTask`. A task with no unfinished run has the zero `RunRow`, whose `State` is `""`. Its `State` is `running`, `undoing` or `parked`, or `interrupted` for a running or undoing run whose owner has stopped or that has no owner. A run that has just started is owned by the command that started it, so it reads `running`; one released by a hang-up, or handed off and not yet claimed by `wisp _run`, has no owner. `wisp list` adds `, <workflow> <state>` to its state cell, `wisp info` a `run` row, and the picker a `⚠ <workflow> <state>` line in place of the outcome and the `run` row in its detail pane (Decision 28).

## `add`: the workflow behind wisp add

`add` is a workflow wispd runs (`domain-platform-workflow`), Decision 18. `add.Prepare` is wisp add's checks and plan, in wispd, as the request's caller, in the caller's folder, with the config loaded for the request (`add.Config`, each domain's section): the name (the task the folder is in, with `--repos` and no name), the repo names a task may not take (`task.RefuseRepoName`), the agent's scope on an existing task, `--brief is only for a new task`, the old layout, each repo found (`repo.Find`) and checked, and the outcome line from the brief. It gives the `run.Begin` to start, the lines to say first (`already in`, on stdout), and the session to attach to once the run completes, none for an agent or `--no-attach`. With nothing to add to a running task it sets at most the outcome line, and there is no run. An unfinished add that makes a task of the same name is the error: parked, the parked error; else the task is busy, and wispd resumes one interrupted (`runner.Meet`); a run that holds an existing task is met when the run starts. `add.Plan` lays out a run's steps from the `Input` wisp add checked and planned (the task's id, planned when new; its name, folder and base ref; the task the scope table allowed; each repo with the worktree id the plan gives it and whether it has a setup; the task's worktrees before the add; whether its session ran; whether an agent asks; the outcome line and the brief's text; the setup logs' folder; the trash a checkout's undo moves the new worktree into). `add.Workflow` registers its activities, working with `add.Deps` (the store, the config, wisp's path and a log); its `Completed` links the task's skills again and says on stdout what the add tells an agent. It has no pivot: until it completes, a failure or a cancel undoes it, in reverse.

| Step | Kind | Does | Probe | Undo |
|---|---|---|---|---|
| `records` | local | `task.CreateRecords` (the task when new, the worktrees, their members), and `session.CreateRecord` for a new task; output whether it made the task and who each worktree's record says added it | — | `task.DeleteRecords`, `session.DeleteRecord` for a task it made, and `worktree_removed` per repo and `task_removed` for a task it made, in the same transaction |
| `folder` | checked | `task.MakeFolder` | the folder is a directory | a new task's folder, when empty (`task.RemoveFolderIfEmpty`) |
| `checkout:<repo>` | checked | `worktree.Checkout`; output what it made; git's error as `creating the <repo> worktree: …` | `worktree.CheckedOut`; unknown says what holds the path | `worktree.Uncheckout`, which parks on changes or commits, then moves the worktree into the trash (`Input.TrashDir`, `trash.Trash`), so a file git ignores that you put in it isn't deleted, and git forgets it; the next purge deletes it. With no output, parks while a worktree is at the path. A run from before the trash, with no `TrashDir`, removes it with `git worktree remove --force` |
| `events` | local | `task_created` for a new task, `worktree_added` per repo | — | — (`records`' undo records the removal) |
| `brief` (a brief) | checked | writes `BRIEF.md` | it holds the brief | removes it when unchanged; parks when you changed it |
| `about` (an outcome line) | local | `task.SetAboutIn` and `about_set`; output the old line | — | sets the old line back while the line is still the add's (`task.RestoreAboutIn`); a line set since stays |
| `settings` | checked | `Settings` (`add/steps.go`): the settings (`claude.WriteTaskSettings`), and the repos' skill links; output the file's sha256 | `.claude/settings.json` is there | a new task's: removes it while it holds what the add wrote, else parks (changed, or no output to tell), then wisp's skill links (`skills.Unlink`), and `.claude` when empty; anything else there stays |
| `resume` (your add to a stopped task) | checked | `ResumeSession`: unarchives, records `task_resumed`, rebuilds the session (`resume.Rebuild`, then `agent.Starts`), unless a session of the task runs by then; output `{resumed, was_archived}` only when it started the session | the session tagged with the task runs (`session.IsRunning`); only an untagged one of its name is unknown | with its output: `session.Stop` of the tagged session, and the task archived again if it was; with none, the session is left running |
| `keep_stopped` (an agent's add to a stopped task) | local | archives the new worktrees when every worktree the task had is (`task.SetAddedArchivedIn`, under `task/add-repo`) | — | brings them back |
| `setup:<repo>` (a repo with setup) | local | `runs.BeginIn`; output the run and whether it took the port block | — | when the run had started (its window recorded its pane), `runs.Teardown` first, outside the transaction (`UndoFirst`), as wisp remove would (Decision 34): one that fails parks the run, `teardown failed: <first line>; wisp workflow show <id>`, keeping the run and the worktree. Then `runs.DeleteRun`, giving the block back when it took it |
| `windows` (not `keep_stopped`) | checked | `OpenSession` for a new task (`session.Layout`, then `session.Open`), else `OpenRepoWindows` per repo. A task joined whose session stopped while the add ran: an agent's add keeps it stopped, as `keep_stopped` does, and opens nothing; your add brings it back first (`ResumeSession`), and records `resumed` only when that call started the session. Its output says which, and whether the task or the new worktrees were archived | for a new task, the session tagged with it runs, with any of its windows; for a task joined, it runs with each new repo's windows, and some of them is unknown; only an untagged one of its name is unknown | `session.Stop` of the tagged session for a new task, else `session.CloseRepoWindows` per repo in it; a session that only has the task's name is left alone. A session it resumed is stopped again, and the task archived again if it was; worktrees it kept archived are brought back |
| `setup_window:<repo>` (not `keep_stopped`) | checked | `OpenSetupWindow` (`runs.OpenWindow`), unless `windows` kept the task stopped | the `<repo>:setup` window is there | — (the windows' undo) |

Every step's arguments are the whole `Input` and, for a per-repo step, the repo's name. Each `Do` and `Undo` checks the policy first as the run's caller: through the service it calls, or with the add's own key (`task/create` for a new task, else `task/add-repo`) when it writes a file or an event itself. An undo reads what it needs from its arguments and from local steps' outputs, which are always stored. A checked step's output is missing when a probe found it done after wisp stopped, or when its `Do` failed; only `checkout`'s undo needs its own, and without it, a worktree at the path parks the run (wisp can't tell it from one someone else made on the branch) until you remove it, and the branch is kept. Undos that check `worktree/remove` (`Uncheckout`, `CloseRepoWindows`) pass who added the worktree as `records` read it from the record. A probe that can't tell says what it found (a path holding something wisp didn't make, a session of the task's name with no tag, a tmux error), so a run that parks there names it.

The steps outside its records (`add/steps.go`) each check the policy first, as Decision 15's second table says (`task/add-repo`; `task/setup` to open a setup window; `task/resume` to bring a stopped task back), and name the tmux session they act on. `OpenSession` lays the session out with `session.Layout`, each agent window's command through `claude.StartCommand`, the first agent on the brief, and opens it with `session.Open`, with the run's environment; then it tags the panes. `ResumeSession` rebuilds the session with `resume.Rebuild` and starts its agents, and reports whether it started the session. `InTx` gives a checked activity a transaction, under `task/add-repo`. `OpenSession` and `OpenRepoWindows` open only the windows the session hasn't got yet, as `windows` may be tried again after it opened some. `add.ResultOf` reads a completed run's `Result`: its setup runs, and whether an agent's add kept its stopped task stopped (`keep_stopped`, or `windows` finding it stopped), with the new worktrees archived, for what wisp add tells an agent. `wisp add` posts the add to wispd (`POST /v1/tasks/add`), follows its run, Ctrl-C included, and attaches once it completes.

## `remove`: the workflow behind wisp remove

`remove` is a workflow the engine runs, Decision 19. `remove.Plan` lays out a run's steps from the `Input` wisp remove checked and read before anything changes: the task's id, name, folder (`""` for a folder outside the tasks folder and the old root, which wisp never deletes; wisp remove refuses a record of the old layout before it plans) and session name, whether its session ran, whether these are its last worktrees, its port block's number, each worktree (`Target`: its record, its address, its repo's main checkout, its branch, the folder teardown runs in, its teardown commands and variables, its setup files), the flags, the trash and the purge's log, the base ref, and every other task's worktree paths. Its pivot is the first `trash:<repo>`: until then a failure or a cancel undoes it; after it, a failure parks it. The records go last: every step checks the caller's scope, worked out again from the records before each, so once an agent's sub task's records are gone, a later step would be refused.

| Step | Kind | Does | Probe | Undo |
|---|---|---|---|---|
| `teardown:<repo>` | unchecked | checks every key the run needs, then `runs.Teardown` | — | says teardown ran, and that `wisp setup <task>` sets it up again |
| `stop` | checked | in the session tagged with the task's id: when the task goes, `Steps.CaptureSnapshot`, then `session.Stop`; else `session.CloseRepoWindows` per repo; output what it closed. A session that only has the task's name is left, and a line says so | the tagged session isn't running (the task goes), or has none of the repos' windows | `Steps.ResumeSession`, or `Steps.OpenRepoWindows` per repo it closed; with no output, when the session ran when planned |
| `trash:<repo>` (the first is the pivot) | checked | at the pivot, forced or not, a conflict when the tagged session (the task goes), or a repo's windows in it (it stays), runs again since `stop`, as when you resumed a parked remove's task by hand; then `trash.Worktree`: unsaved work again unless forced (at the pivot, every repo's, so new work in any undoes the run), then the trash, or git where the trash refuses; output `{entry}`; says the purge deletes its files | the path is gone | — |
| `forget:<repo>` | checked | `worktree.Forget` | `worktree.Forgotten` | — |
| `branch:<repo>` (`--delete-branch`) | checked, best effort | `worktree.DeleteBranch`, merged only; says what it deleted or kept | the branch is gone | — |
| `logs:<repo>` | checked, best effort | `runs.RemoveLogFiles` | none of its setup files is there | — |
| `listeners` (the task goes) | unchecked, best effort | `ports.StopListeners`, for the servers running in the task's folder, a worktree's path, or the trash entry each worktree moved to (`trash:<repo>`'s output, or `trash.EntriesOf` when a probe found the trash done): a server started in a worktree runs in its entry by now | — | — |
| `folder` (the task goes, its folder inside the roots) | checked | `task.RemoveFolder`, inside the folder that holds the trash | the folder is gone | — |
| `purge` | unchecked, best effort | `trash.StartPurge`, which calls `Steps.Purge` | — | — |
| `records:<repo>` | local | `runs.DeleteRunsFor`, `task.DeleteRecords`, and for the last, `session.DeleteRecord` and `ports.FreeIn`; `worktree_removed`, and `task_removed` for the last; says `removed <address>` | — | — |

Every step's arguments are the whole `Input` and, for a per-repo step, the repo's name. Each `Do` checks first, as the run's caller, every key the run needs (`worktree/remove` on each worktree, `worktree/force-remove` when forced or letting unpushed commits through, `task/remove` and `session/stop` when the task goes), so a remove its caller may not finish is refused at teardown, before anything changes; the services it calls check their own key again. Steps that print say what wisp remove always said, each in its own step, through the step's writers (`Call.Stdout` for the result lines, `Call.Out` for warnings), so they reach the run's watchers when wispd runs it: a two-repo remove prints the same lines in a new order: each repo's `deleting its files` line as it is trashed, then each `removed` line as its records go.

wisp's command fills `Steps` (`command/remove_steps.go`), each checking the policy first as the run's caller and finding the task's session by its id: `CaptureSnapshot` saves the running sessions, as wisp archive does (`session/stop`); `ResumeSession` rebuilds the stopped session from its snapshot, as wisp resume does (`task/resume`); `OpenRepoWindows` opens the repo's windows the tagged session hasn't got (`task/add-repo`); `Purge` starts `wisp _purge`, for any caller. wisp remove plans from the task as it is: before it plans, an unfinished run that holds the task is finished first, or is the error. It runs the run in the foreground, where teardown shares wisp's process group and the terminal's stdin (`scripts.InForeground`), or hands it off to a detached `wisp _run` when the remove closes the window it runs in. Once a remove that keeps the task completes, wherever it ran, the task's skills are linked again.

## `migrate`: the workflow behind wisp migrate

`migrate` is a workflow the engine runs, Decision 20. It moves one task of the old layout into the tasks folder: a lone worktree (its own task, named `<repo>/<name>`, whose folder is the worktree) to `<tasks>/<name>/<repo>`, or a task folder to `<tasks>/<name>`. Its `Input` is the task's id, the name it moves under, the terminals wisp migrate switched away before the run, and whether the task's session ran when the run started (`SessionRan`). `migrate.Plan` is the same seven steps for every task, with no args: each step reads the run's input (`activity.Call.Input`) and works out where the task goes from its records and the tasks folder (`Place`), which is right until the records move at `records`, the pivot. So a run that migration 20 makes from a migrate an older build cut short needs no saved paths. Until the pivot a failure or a cancel undoes it; after it, a failure parks it.

| Step | Kind | Does | Probe | Undo |
|---|---|---|---|---|
| `stop` | checked | when the task's tagged session runs: `Steps.CaptureSnapshot`, `Steps.SwitchAway` for each terminal on it (`Steps.ClientsOn`), `session.Stop`; output `{stopped, clients}`. A session of the task's name with no tag is a conflict: wisp won't stop it, nor move the folder from under it | the session isn't running; a caller the policy refuses, or an untagged session of its name, stopped nothing | `Steps.ResumeSession` when it stopped it, then `Steps.SwitchBack` for its terminals and the input's |
| `move` | checked | a conflict when the session runs again; `task.MoveFolder`, never over what is there, and never to another disk, a conflict saying to put tasks_dir on the old one's disk; a lone worktree's repo folder in the old root goes once empty; output `{moved}` | the folder at the new place is the task's (`worktree.MovedHere`, through `worktree.SameWorktree`) → happened, and unknown when it can't look at one of the worktrees' new places; the old one there and the new one not → not happened; else unknown, naming both | moves it back (`task.MoveFolder`), tells git (`worktree.Repair`, a warning when it can't), even when it finds the folder back already, and removes the task folder a lone worktree's move made, once empty; a conflict when the old place is taken again |
| `repair` | checked | `worktree.Repair` for each worktree | git has each at its new place (`worktree.LinkedAt`); a new place it can't look at (`worktree.Linked`) is unknown | — (`move`'s undo tells git) |
| `links` | unchecked, best effort | `Steps.LinkConversations` | — | — |
| `records` (pivot) | local | `task.MoveRecords`, `session.RenameIn`, `snapshot.MoveDirsIn`, `agent.MoveResumeDirsIn`, and the `migrated` event | — | — |
| `settings` | checked | `Steps.Settings` in the task's new folder | the settings file is there | — |
| `rebuild` | checked | when `stop` stopped it, `Steps.ResumeSession`; then `Steps.SwitchBack` | the session runs | — |

A `stop` whose output is missing (a probe found it done) was cut short: it is taken to have stopped the session only when the session ran when the run started (`Input.SessionRan`), so the session comes back, and a run never starts one that wasn't running. `Steps.SwitchAway` and `Steps.SwitchBack` fail only when the policy refuses or there is no caller; a terminal they can't switch, such as one closed since, is a warning on the run's output, and `SwitchBack` is called for one terminal at a time, so the others still switch. The workflow treats any other error from them the same way, so one closed terminal never fails nor parks a migrate. Each `Do` and `Undo` checks `task/migrate` first, as the run's caller, which refuses every agent: an agent's migrate is refused at `stop`, before anything changes. The services it calls check `task/migrate` again, through the `why` they take (`check.Migrate`). `Config` is what every run reads: the tasks folder, the old root, which windows run agents, and wisp's database.

## `archive`: the workflow behind wisp archive

`archive` is a workflow the engine runs. Its `Input` is the task's id, its name, and its session's name: the one tagged with its id, else the task's name. `archive.Plan` is the same three steps for every task, with no args: each step reads the run's input. Its pivot is `stop`, the last step: until then a failure or a cancel undoes it.

| Step | Kind | Does | Probe | Undo |
|---|---|---|---|---|
| `archive` | local | `task.SetArchivedIn` and `task_archived`; output whether the task was archived already | — | `task.SetArchivedIn` back to not archived, unless it was archived already |
| `snapshot` | unchecked, best effort | `Steps.CaptureSnapshot` while the session tagged with the task's id runs; a tmux error is its error | — | — (the snapshot describes a session that runs on) |
| `stop` (pivot) | checked | a conflict, `<task> was resumed while it was being archived`, when `Steps.Archived` finds the task no longer archived (wisp resume doesn't take the task's lock), so the run is undone and the session runs on; else `session.Stop` of the tagged session; a tmux error, or an error from the check, is its error | no tagged session runs (`session.IsRunning`); an untagged one of the task's name, or a tmux error, is unknown | — |

Each `Do` and `Undo` checks `task/archive` and `session/stop` first, as the run's caller: an agent's archive of its own task is refused at `archive`, before anything changes, and an agent may archive its sub tasks. wisp's command fills `Steps` (`command/archive_steps.go`): `CaptureSnapshot`, shared with remove, saves the running sessions under `session/stop`; `Archived` reads whether every worktree of the task is archived now, under `task/archive`. Before it plans, wisp archive finishes an unfinished run that holds the task, or gives it as the error; when the run it finished was an archive of the task that completed, nothing is left to do, and it starts no other; one whose undo it finished archived nothing, so it starts its own. It tags an untagged session of the task's name with its id, as wisp migrate does (`tagIfUntagged`), so the run stops it. From inside that session it switches the terminal away, then releases the run to a detached `wisp _run` and says so (Decision 27); else it runs the run in the foreground.

## `rename`: the workflow behind wisp rename

`rename` is a workflow the engine runs. wisp rename checks every collision first, as it always has, and the session must be stopped. Its `Input` is the task's id, its worktrees' name now and after, the name the task and its session take (`<repo>/<new>` for a lone worktree), its folder now and the new one beside it, and each worktree's `Move`: its record, its repo's name and main checkout (none for a folder that isn't a git worktree), where it is and where it goes, and whether `--branch` renames its branch. `rename.Plan` lays out `move`, `repair` and `records`, then a `branch:<repo>` per branch to rename, then `links` and `hooks`. Each step reads the run's input; a branch step's args name its repo. Its pivot is `records`: until then a failure or a cancel undoes it; the steps after it are best effort, so a failure is a warning and the run completes.

| Step | Kind | Does | Probe | Undo |
|---|---|---|---|---|
| `move` | checked | a conflict when the task's session runs (tagged with its id, or of its name), as wisp rename says; `task.MoveFolder`, never over what is there, and never to another disk, a conflict saying the new folder has to be on the task's folder's disk; a folder not there isn't moved; output `{moved}` | the old folder there and the new one not, or neither → not happened; the new one the task's (`worktree.MovedHere`, through `worktree.SameWorktree`) → happened; else unknown, naming the paths, and saying whether the new folder isn't the task's or, with none of its git worktrees to check, wisp can't tell | moves it back (`task.MoveFolder`), and tells git (`worktree.Repair`, a warning when it can't), even when it finds the folder back already; a conflict when the old place is taken again, or the new one is gone |
| `repair` | checked | `worktree.Repair` for each git worktree | git has each at its new place (`worktree.LinkedAt`); a new place it can't look at (`worktree.Linked`) is unknown | — (`move`'s undo tells git) |
| `records` (pivot) | local | `task.RenameRecords`, `session.RenameIn`, `snapshot.MoveDirsIn`, `agent.MoveResumeDirsIn`, and the `task_renamed` event; says `renamed <old> to <new>` | — | — |
| `branch:<repo>` (`--branch`) | unchecked, best effort | `worktree.RenameBranch`, which finds a branch renamed already done; says it renamed it, or kept it and why | — | — |
| `links` | unchecked, best effort | `Steps.LinkConversations` | — | — |
| `hooks` | unchecked, best effort | `Steps.RunRenameHooks` | — | — |

The `renamed` lines go to the step's `Call.Stdout`.

Each `Do` and `Undo` checks `task/rename` first, as the run's caller: an agent may rename a sub task of its own, and its rename of its own task is refused at `move`, before anything changes. The services it calls check `task/rename` again. wisp's command fills `Steps` (`command/rename_steps.go`): `LinkConversations` links Claude's folders for the task's conversations to the new folder; `RunRenameHooks` runs the `after-worktree-rename` hooks in each worktree, with `WISP_OLD_NAME`, through `scripts.RunContext`, so they run under the run's deadline and in a process group of their own with no terminal input (`scripts.InBackground`), even in a foreground `wisp _run` finishing a rename cut short: a Ctrl-C past the pivot doesn't stop them, and they never read the terminal. A hook that fails is a warning, worded as it always was. Before it plans, wisp rename finishes an unfinished run that holds the task, or gives it as the error; when the run it finished was a rename of the task to the same new name that completed, nothing is left to do, and it starts no other; one whose undo it finished renamed nothing, so it starts its own.

## Dependency diagram

```mermaid
%%dep
graph TD
  subgraph " "
  add --> resume
  archive
  migrate
  prune --> archive
  prune --> remove
  remove
  rename
  restore
  resume
  view
  end
```
