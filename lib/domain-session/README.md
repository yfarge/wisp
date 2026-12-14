# domain-session

tmux sessions, windows and panes, keyed by an id the caller gives.

Owns a tmux session per key (tmux tag, tmux name, stopped, last window; a session's id is its task's qid; sessions get no qid of their own), wisp's pane ids with the tmux pane id while live (`pane`: register, place, forget, and find a process's pane), and each session's windows and layout for restore.
It knows nothing of tasks: the key is a task id it never interprets.
`session` owns the `session` table and `snapshot` the `snapshot` table; deleting a session deletes its snapshot.
When a session's folder moves (rename, migrate), `snapshot.MoveDirs` moves its snapshot's pane folders, and on migrate renames its windows, in the caller's transaction. `snapshot.MoveDirsIn` (`snapshot/service.go`) is the service a workflow calls for it, checking `task/migrate` or `task/rename` on the task, by the `why` it takes.
`session.Layout` lays out a task's session (`session.Window`: name, folder, command, and whether it is an agent window): each agent window once, at the task folder, then each repo's windows, named `repo:window`, in its worktree, a window that waits for setup held by `wisp setup --wait`; `session.RepoLayout` is one repo's. It reads `[[windows]]` (`session: [config]`); which commands start an agent is the caller's (`isAgent`), as the allow list is `domain-agent`'s. `session.Open` opens windows in a session, starting it with the first, tagged with its task and carrying its environment (`session.Tags`), and types each window's command; it keeps an agent's variables out of them. A session it starts takes the environment of the context's run (`stdio.Env`), as one started from your shell would, and so does a tmux server it starts; the server's socket variables stay the process's. An agent window's command arrives wrapped by its harness (`claude.StartCommand`), and the caller tags the panes after (`report.Register`), as `domain-session` imports neither. `session.Unopened` is the windows a session hasn't got yet.
`pane.Register` records a pane in its session, and `pane.RegisterIn` does it in the caller's transaction, as wispd applies a hook.
`session.All` and `session.AllIn` (in the caller's transaction) read every session. `session.Running` reads what tmux has running, in one call: each session's windows (`session.RunningWindow`: id, index, name) in index order, by session name. With no tmux server running it is empty, not an error; tmux output where no window parses is an error.
What it offers the composer (`domain-orchestration/view`): `session.AllIn`, read in the composer's transaction, gives each task's session and its tmux name; `session.Running`, asked once per gather, says which sessions are live and names their windows. A session is live when its tmux name is running.
The services wisp's workflows call are in `session/service.go`. Each checks the policy first, as the caller the context carries, and refuses with no caller (`check.ErrNoCaller`): `CreateRecord` (`task/create`) and `DeleteRecord` (`task/remove`) write a task's session row in the caller's transaction; `Stop` (`session/stop`) ends the tmux session tagged with the task's id (`session.Tagged`), under whatever name it has, and is nil when none runs: a session that only has the task's name may not be wisp's, so it is left; `CloseRepoWindows` (`worktree/remove`, with who added the worktree as the caller read it from the worktree's record, which session doesn't own) closes a repo's `repo:<window>` windows in the session the caller names ("" for none), going on past one that won't close. `SwitchAway` (`session/stop`) switches a terminal to its last session, or the next, before its session stops, and gives where it went (`session.Moved`); `SwitchBack` (`session/stop`) switches those terminals back to a session an undo brought back, only each one still showing the session it went to, so a terminal you moved since stays, and gives every switch that failed; `ClientsOn`, a read, lists the terminals showing a session. `RenameIn` (`task/migrate` or `task/rename`, by the `why` it takes) records the session's new tmux name in the caller's transaction, as migrate and rename move its task. `IsRepoWindow` is the rule for those windows' names, which every caller uses. `IsRunning` is a probe of whether a task's session runs: happened when one tagged with its id does, unknown when only one with its name does.
`session`, `pane` and `snapshot` each keep their statements in `queries.sql`, which sqlc turns into `internal/db`; `codec.go` maps rows and values both ways.
`pane` holds only a pane's own columns: id (a qid, with its display id beside it), session id, creation time, tmux pane and window.
`pane.Tag` names the tmux pane option, `@ws_pane`, that holds a pane's id; the CLI's tagging and wispd's `POST /v1/agents` both set it. `pane.ResolveTag` and `session.ResolveTag` read a tmux `@ws_pane` or `@ws_session` tag as an id without changing tmux: a qid is itself, and a display id, which a tag set before migration 16 holds, is looked up; one that names no row is none. The CLI re-tags a pane whose tag names no row; wispd reads it as no pane. `snapshot.Procs` reads the process table from `ps` (`snapshot.ParseProcs` parses it), and `snapshot.Parents` maps each pid to its parent's.

## Dependency diagram

```mermaid
%%dep
graph TD
  subgraph " "
  config
  pane --> session
  session --> config
  snapshot --> pane
  snapshot --> session
  end
```
