# domain-session

tmux sessions, windows and panes, keyed by an id the caller gives.

Owns a tmux session per key (tmux tag, tmux name, stopped, last window), wisp's pane ids with the tmux pane id while live (`pane`: register, place, forget, and find a process's pane), and each session's windows and layout for restore.
It knows nothing of tasks: the key is a task id it never interprets.
When a session's folder moves (rename, migrate), `session.MoveSnapshotDirs` moves its snapshot's pane folders, and on migrate renames its windows, in the caller's transaction.
`pane` holds only a pane's own columns: id, task id, tmux pane and window. Until the schema split's next steps, session and snapshot rows are columns of `task`.

## Dependency diagram

```mermaid
%%dep
graph TD
  subgraph " "
  config
  pane --> session
  session --> snapshot
  snapshot
  end
```
