# domain-worktree

A git checkout of a repo.

Its id is a qid (`worktree.id`), with the 8-character display id beside it (`worktree.display_id`).
Owns the `worktree` table: a worktree's path, branch, archived and adopted flags, missing state, last activity and last commit, who added it, and the trash of removed worktrees waiting to be purged.
Who added a worktree is `added_by`, the actor's JSON: `{"kind":"user"}`, or `{"kind":"agent","task_id":…,"pane":…,"agent_id":…}` with the task the agent acted from, its pane and the agent's qid, each left out when not known. `Worktree.AddedBy` reads and writes it; NULL, the zero `AddedBy`, means not known: a worktree from before the event log, or imported.
`worktree.Branch` reads a worktree's current branch from its files, without git: `""` when it can't, the commit's first 8 characters on a detached HEAD. `worktree.LastCommit` is when its HEAD was committed, zero when unknown; it runs git each time, so callers that ask often cache it.
It knows nothing of tasks: which task a worktree is in is recorded in `task_member`, by `domain-task/members`.
What it offers the composer (`domain-orchestration/view`): `worktree.List`, read in the composer's transaction; and `worktree.IsWorktree` (a worktree is gone when its folder has no `.git`), `worktree.Branch` and `worktree.LastCommit`, read per worktree. The composer keeps last commit times for 5 minutes.

## Inside `worktree/`

- `record.go`: the `Worktree` type and its `ID`.
- `queries.sql`: the folder's SQL, read by sqlc.
- `internal/db/`: sqlc's generated functions and row structs. Never edit it; run `sqlc generate`.
- `codec.go`: a row to a `Worktree`, and a `Worktree` to a new row, `added_by` as JSON both ways.
- `worktree.go`: checks on a folder (`Exists`, `IsWorktree`, `IsLinked`, `Linked`, which gives the error of a `.git` it can't look at, for a probe, and `Lexists`, whether anything is at a path, a link included, with the error when it can't look), `Branch` and `LastCommit`, and creating and removing worktrees.
- `query.go`, `mutate.go`: reads, and writes in the caller's transaction. They run every statement through `internal/db`. `Insert` keeps a worktree's id when it has one, as a workflow's plan gives it, and makes one otherwise.
- `service.go`: the services wisp's workflows call. Each checks the policy first, as the caller the context carries, and refuses with no caller (`check.ErrNoCaller`). `Record` records a worktree (`task/add-repo`). `Checkout` makes a worktree on its branch (`task/add-repo`) and says what it made (`Made`: its HEAD, and whether the branch is new). A try whose `git worktree add` fails with the worktree made (a failing post-checkout hook) gives what it made, and prints git's failure as a warning on the `out` it is given (the step's `Call.Out`). Tried again after a try that made the worktree, it gives the worktree it finds on the branch, with the branch counted as not new, so an undo keeps it. `CheckedOut` is its probe: a worktree on the branch happened, nothing at the path didn't, anything else is unknown. `Uncheckout` undoes it (`worktree/remove`): a conflict when the worktree has changes, or isn't at the HEAD it was made at. It moves the worktree out of the way with the `discard` its caller gives (add's undo moves it into the trash, `trash.Trash`, so files `.gitignore` lists inside it aren't deleted with it), then git forgets it; with no `discard`, as for a run from before the trash, it removes the worktree with `git worktree remove --force`, ignored files and all. It deletes the branch only when `Checkout` made it and it hasn't moved. The caller passes who added the worktree (`AddedByTask`), as its record says.
  The services wisp remove calls, each checking `worktree/remove` on a worktree of the task the caller names, as the worktree's `AddedBy` says: `Forget` makes git forget a worktree whose folder is gone, so its branch is free; `DeleteBranch` deletes its branch only when merged (`DeleteMergedBranch`); `DeleteRecord` deletes its row in the caller's transaction, reading who added it from the row, after its member row and setup runs are gone. `Gone` is the probe that a worktree's folder went: nothing at the path happened, something there didn't. `Forgotten` is `Forget`'s probe: git no longer records a worktree at the path whose folder is gone.
  `Repair` (wisp migrate and wisp rename: `task/migrate` or `task/rename`, by the `why` it takes) tells git a worktree's folder moved (`git worktree repair`), finding the repo through git's record of the worktree, named relative to where it was when `worktree.useRelativePaths` wrote it; a folder that holds no linked worktree is left. `LinkedAt` is its probe: git has the worktree at the path where it is. `SameWorktree` reports whether the checkout at a new place is the worktree git registered at the old one, repaired or not, and `MovedHere` is the probe migrate's and rename's `move` share, over each worktree's `Move` (`link.go`): happened when every worktree found at its new place is the one from its old place and at least one is found, not happened when one found isn't, unknown when none is there, and an error when it can't look. `RenameBranch` (wisp rename --branch: `task/rename`) renames a branch in the repo (`git branch -m`), and finds one renamed already done, so it is safe to run again; its error is git's first line.
- `unsaved.go`: remove's guard over a worktree's unsaved work (uncommitted changes and commits no remote has, which `gateway/git`'s `UnsavedIn` counts), `RefuseUnsaved`: a conflict when the worktree holds work that would be lost, or git can't tell, unless the caller forces it. Unpushed commits go through when the caller allows them and a branch keeps them.
- `trash/`: removed worktrees waiting to be purged. `Trash` moves a folder into the trash and makes git forget it; `Purge` empties the trash. `service.go` holds the service wisp remove calls, `trash.Worktree`: it checks `worktree/remove`, and `worktree/force-remove` when forced; unless forced it checks the worktree's unsaved work again (`worktree.RefuseUnsaved`); then it trashes the worktree, or removes it with git where the trash refuses, and gives the trash entry. It deletes only inside the folder that holds the trash. `StartPurge` starts a purge, through the function it's given, when a trash holds anything; it checks nothing, as it deletes only what a checked remove trashed. `PurgeCommand` is the purge's command line, `wisp _purge` at background priority (`taskpolicy -b`, where there is one), which wispd's purge chore runs as its child, waiting for it, one at a time. `Dirs` are the trash folders under the tasks folder and the old root, which a purge empties; `DirFor` is the trash for a worktree at a path, the one under the root that holds it.
- Where it prints and what git sees: git runs with the run's environment, and what these services print (git's output and warnings, a fetch that failed, what the trash left) goes to the run's stdout and stderr, all three from the context (`common/stdio`). A command run outside a workflow has its own process's; in wispd each run has its own, which reach the run's watchers.

## Dependency diagram

```mermaid
%%dep
graph TD
  subgraph " "
  config
  trash --> worktree
  worktree
  end
```
