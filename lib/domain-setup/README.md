# domain-setup

What a task needs before its code runs.

Owns the task's port block, and each worktree's setup and teardown runs, their state and staleness.
A run in a setup window records the window's pane (`setup_run.pane_id`), which `domain-status` reads to find a setup window's run (`runs.LatestInPane` is the same read: status's "highest seq" rule). Its having a pane is how wisp add's undo knows the run started, and tears the worktree down first (Decision 34). `runs.OpenWindow` opens a worktree's setup window, running `wisp _setup <qid> <task>/<repo>`, with the variables that point wisp at its state.
wispd is the only writer of a run. `runs.Started` records a run's script (`setup_run.script`, the commands joined by newlines) and its window's pane; `runs.Finished` records its end, and on success the hashes of the worktree's lockfiles. A run that exits non-zero raises `setup.failed` (`runs.SetupFailed`, a `runs.FailedPayload`, keyed by the run), which `domain-status` consumes: the window needs you. `runs.Finished` records nothing for a run that has finished already: the window may post its end and spool it too. `runs.Prune` keeps the last `runs.Keep` runs of a worktree. `gateway/scripts`'s `RunLogged` runs the commands, under their headings, writing the terminal and the run's log, with no store: the setup window's process, or `wisp setup` in a terminal, runs it with the script wispd gave it.
Removing a worktree deletes its runs through `runs.DeleteRunsFor`, before the worktree row goes.
It stores the task's id without interpreting it.
A run names its worktree by `worktree.ID` and its setup window's pane by `pane.ID`. A run's id is a qid, `runs.ID` (`qid::setup_run:…`), with a display id; `runs.ByDisplayID` finds a run by its display id. Its `seq` is the order runs began, one more than the highest, and "latest" means the highest seq: two runs begun in one millisecond have qids in no set order. Migration 23 gave each older run `qid.FromSeq` of its old integer id and its start time, and kept that id as its seq.
Both tables run their statements through sqlc. Each folder holds `queries.sql` (read by sqlc), `internal/db` (generated, never edited) and `codec.go` (rows to values and back).
The port block is the `port_block` table, taken by runs.Begin at a task's first setup and freed when the task goes. `ports.Take` says whether it took the block, so whoever took it can give it back.
The services wisp add's workflow calls are in `runs/service.go`. Each checks the policy first, as the caller the context carries, and refuses with no caller (`check.ErrNoCaller`). `runs.BeginIn` (`task/setup`) records a run in the caller's transaction, with its log in `Target.Logs`, and says whether it took the task's block; `runs.DeleteRun` (`worktree/remove`, as the worktree's record says who added it) deletes that run and its log, and gives the block back when the run took it.
The services wisp remove calls are there too, and in `ports/service.go`. `runs.Teardown` (`worktree/remove`, as `TeardownTarget.Worktree.AddedBy` says) runs a worktree's teardown commands in turn through `scripts.RunContext`, stopping at the first that fails: in a process group of their own, with no terminal input, as wispd runs every workflow. `runs.RunRenameHooks` (`task/rename`), which wisp rename calls, runs a renamed worktree's `after-worktree-rename` hooks the same way, with `WISP_OLD_NAME`, in a process group of their own with no terminal input; one that fails is a warning on the writer it is given, and the rename goes on. `runs.DeleteRunsFor` (`worktree/remove`) deletes a worktree's runs in the caller's transaction, and `runs.RemoveLogFiles` (`worktree/remove`) its setup logs and lock file, as `runs.LogFiles` named them while its runs were recorded. `ports.FreeIn` (`task/remove`) gives the task's block back in the caller's transaction, and `ports.StopListeners` (`task/remove`) stops the processes listening in a number's block that run in one of the folders it is given (the removed task's folder, each removed worktree's path, and its trash entry, where a server started in the worktree runs once the worktree is in the trash), and says which it left running; a task with no number has no block, and it looks for nothing.

`ports.StopListeners` says each process it stops on the run's stdout and each it leaves on the run's stderr, and teardown's scripts run with the run's environment and write to the run's writers (`common/stdio`).
`ports.Number` and `ports.Numbers` read it; `ports.Block` is the one place a number becomes its ports (20000 + 10 × number, and the 9 after it).
Where setup stands is `runs.StateFrom` (not run, succeeded, failed, running or died), and staleness is `runs.StaleFrom`; both are pure, over what was read (`runs.Probe`).
`runs.StateOf` reads one worktree and calls `runs.StateFrom`; `runs.LatestFor` and `runs.LatestSuccessFor` read many worktrees' runs at once.
`runs.Locked` reports whether a process holds a worktree's setup lock; `State.Failed` is failed or died. The lock is a file, `runs.LockFile`, which wispd names to `wisp setup` in a terminal; it holds it by its path (`gateway/scripts`'s `HoldLock`), as `runs.Lock` does. Another holder gets `scripts.ErrRunning`.
`runs.WantsRerun` is whether you'd rerun a worktree's setup: it failed, died or went stale, and isn't running. `runs.NeedsRerun`, for resume and restore, ignores staleness.
`runs.WindowName` names the setup window: `<repo>:setup` in a task, `setup` in the old layout.
What it offers the composer (`domain-orchestration/view`): `ports.Numbers`, `runs.LatestFor` and `runs.LatestSuccessFor`, read in the composer's transaction; `runs.Locked` and `runs.LockfileHashes`, read only where the rules read them (`runs.Probe`); and `ports.Block`, `runs.StateFrom`, `runs.StaleFrom`, `runs.WantsRerun` and `runs.WindowName`, which `view.Assemble` calls. Nothing else calls them for display.
It does not own the scripts themselves (repo does) and does not decide when to run them (orchestration does).

## Dependency diagram

```mermaid
%%dep
graph TD
  subgraph " "
  config
  ports
  runs --> ports
  end
```
