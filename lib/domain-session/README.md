# domain-session

tmux sessions, windows and panes, keyed by an id the caller gives.

Owns a tmux session per key (tmux tag, tmux name, stopped, last window; a session's id is its task's qid; sessions get no qid of their own), wisp's pane ids with the tmux pane id while live (`pane`: register, place, forget, and find a process's pane), and each session's windows and layout for restore.
It knows nothing of tasks: the key is a task id it never interprets.
`session` owns the `session` table and `snapshot` the `snapshot` table; deleting a session deletes its snapshot.
When a session's folder moves (rename, migrate), `snapshot.MoveDirs` moves its snapshot's pane folders, and on migrate renames its windows, in the caller's transaction.
`session.All` and `session.AllIn` (in the caller's transaction) read every session. `session.Running` reads what tmux has running, in one call: each session's windows (`session.Window`: id, index, name) in index order, by session name. With no tmux server running it is empty, not an error; tmux output where no window parses is an error.
What it offers the composer (`domain-orchestration/view`): `session.AllIn`, read in the composer's transaction, gives each task's session and its tmux name; `session.Running`, asked once per gather, says which sessions are live and names their windows. A session is live when its tmux name is running.
`session`, `pane` and `snapshot` each keep their statements in `queries.sql`, which sqlc turns into `internal/db`; `codec.go` maps rows and values both ways.
`pane` holds only a pane's own columns: id (a qid, with its display id beside it), session id, creation time, tmux pane and window.

## Dependency diagram

```mermaid
%%dep
graph TD
  subgraph " "
  config
  pane --> session
  session
  snapshot --> pane
  snapshot --> session
  end
```
