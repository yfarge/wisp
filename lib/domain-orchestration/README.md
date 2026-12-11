# domain-orchestration

Only coordination: the workflows behind each command, and the read composer.

Owns the workflows behind add, archive, remove, rename, restore, resume, migrate and prune, each with a pivot, and `view`, the read composer.
It is the only code that changes several domains at once. `prune` reuses archive and remove.
It owns no data of its own and no tables.

## `view`: the read composer

`view` is how every UI reads tasks: `wisp list`, `wisp info` and the picker each call `Composer.Gather`, then `Assemble`, and render the `[]Item` they get. `Facts` holds what the database, tmux, git and the files said, in each domain's own types and keyed by its ids; `Item` holds only derived values, in Go's built-in types and `time.Time`, with no methods. Stage 7 moves `Item` into `wire` unchanged and serves `Gather` from the daemon.

**What `Gather` reads, in order** (Decision 3):

1. In one read-only transaction (`readDB`), so every read sees one moment: tasks (`task.All`), which worktrees are in which task (`members.All`), worktrees (`worktree.List`), sessions (`session.AllIn`), task numbers (`ports.Numbers`), each worktree's latest and latest successful setup run (`runs.LatestFor`, `runs.LatestSuccessFor`), the placed panes that have a status (`status.Reporting`), and the newest conversation of each of their agents (`conversation.Latest`).
2. tmux, once: `session.Running`, each running session's windows by tmux name.
3. git and the files, for each worktree in a task: whether its folder is a worktree (`worktree.IsWorktree`), whether it is in the old layout (`task.InOldLayout`), its branch (`worktree.Branch`), the setup lock while its latest run is unfinished (`runs.Locked`), and its lockfiles' hashes once a run succeeded (`runs.LockfileHashes`). Then the last commit (`worktree.LastCommit`) of each worktree of a task whose session isn't running, with git at most 8 at a time.

**What fails it** (Decision 4). Any database error fails `Gather` with no partial `Facts`, and the error names the read, as in `reading panes: …`. `wisp list` and `wisp info` exit 1 with it; the picker keeps its rows and shows `reload: <error>`. Nothing else fails it: tmux failing reads as nothing running, no server included. Any other tmux error, or tmux output where no window parses, goes to `Composer.Report`: `wisp list` and `wisp info` log it under `-v`, and the picker sets no `Report`, since stderr is its screen. git failing reads as no last commit; a branch that can't be read as `""`; a setup lock that can't be opened as not held. A done `ctx` between the stages returns its error.

**The caches** (Decision 5) live in the `Composer`:

- last commit times, by path, for 5 minutes;
- the setup lock, by worktree, for 3 seconds, read again at once when a newer run starts;
- the lockfiles' hashes, by worktree: after 3 seconds it stats the lockfiles again, and hashes them only when one's size or modified time changed.

The runs themselves are read fresh every time. The picker keeps one `Composer` for its life, so its reload each second runs no git and hashes nothing it hashed before. `list` and `info` make one per run, so they read fresh.

**Rules stay with their owners.** `Assemble` does no I/O, and it is the only caller, for display, of `task.Dormant`, `task.Archived`, `status.Before`, `status.MostUrgent`, `runs.StateFrom`, `runs.StaleFrom`, `runs.WantsRerun` and `ports.Block`. A UI reads the fields `Assemble` set (`Dormant`, `Archived`, `Attention`, `Since`, `PortFirst`, `Repos[].Setup`, the order of `Agents`) and computes no rule of its own. `prune` isn't a UI and doesn't read through `view` until stage 7: it decides what to offer to archive or remove from its own rows (`task.List`, tmux's sessions, `task.Dormant` with your age).

**Adding a fact.** A new fact takes three things, each with an `Assemble` table test (`assemble_test.go`), and each new batched read also gets a `Gather` test against SQLite in `t.TempDir()` (`gather_test.go`):

1. a read in `readDB`, in the transaction, or a tmux, git or file read in `Gather`;
2. a field in `Facts`;
3. the `Item` field it sets, in `assembleTask`.

A rule that derives the field lives in the domain that owns it, and `assembleTask` calls it.

Stage 6 adds workflow runs this way (Decision 8): a read of unfinished and parked runs in `readDB`, `Facts.Runs map[task.ID]run.Run`, and `Item.Run *RunRow`, set in `assembleTask`.

## Dependency diagram

```mermaid
%%dep
graph TD
  subgraph " "
  add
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
