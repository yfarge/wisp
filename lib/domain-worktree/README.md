# domain-worktree

A git checkout of a repo.

Its id is a qid (`worktree.id`), with the 8-character display id beside it (`worktree.display_id`).
Owns the `worktree` table: a worktree's path, branch, archived and adopted flags, missing state, last activity and last commit, who added it, and the trash of removed worktrees waiting to be purged.
Who added a worktree is `added_by`, the actor's JSON: `{"kind":"user"}`, or `{"kind":"agent","task_id":…,"pane":…}` with the task the agent acted from and its pane, each left out when not known. `Worktree.AddedBy` reads and writes it; NULL, the zero `AddedBy`, means not known: a worktree from before the event log, or imported.
`worktree.Branch` reads a worktree's current branch from its files, without git: `""` when it can't, the commit's first 8 characters on a detached HEAD. `worktree.LastCommit` is when its HEAD was committed, zero when unknown; it runs git each time, so callers that ask often cache it.
It knows nothing of tasks: which task a worktree is in is recorded in `task_member`, by `domain-task/members`.

## Inside `worktree/`

- `record.go`: the `Worktree` type and its `ID`.
- `queries.sql`: the folder's SQL, read by sqlc.
- `internal/db/`: sqlc's generated functions and row structs. Never edit it; run `sqlc generate`.
- `codec.go`: a row to a `Worktree`, and a `Worktree` to a new row, `added_by` as JSON both ways.
- `worktree.go`: checks on a folder (`Exists`, `IsWorktree`, `IsLinked`), `Branch` and `LastCommit`, and creating and removing worktrees.
- `query.go`, `mutate.go`: reads, and writes in the caller's transaction. They run every statement through `internal/db`.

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
