// Package session owns wisp's record of each tmux session: its id (the @ws_session tag), the key its owner gave it, its tmux name, and whether it was stopped on purpose.
//
// The key is a task's id, which session stores without interpreting it. A session's id is its key, its task's qid: sessions get no qid of their own. Writes take the caller's transaction, so a command can create, rename or delete a session with its task. Deleting a session deletes its snapshot.
//
// The services in service.go check the policy first, as the caller ctx carries: CreateRecord and DeleteRecord write a task's session row, Stop ends its tmux session, the one tagged with its id (Tagged), CloseRepoWindows closes a repo's repo:<window> windows (IsRepoWindow), SwitchAway and SwitchBack move terminals off a session that stops and back onto it (Moved: SwitchBack leaves a terminal moved since), and RenameIn, for migrate and rename, records the session's new name, checking task/migrate or task/rename by the why it takes. SwitchAwayAndStop switches every terminal on a session away, then stops it, switching them back when it won't stop. IsRunning is a probe of whether a task's session runs: one tagged with its id has; one that only has its name is unknown. ClientsOn lists the terminals showing a session. CallerOf reads where a command's caller runs in tmux, from the caller's environment, when its TMUX names wisp's tmux server.
//
// ResolveTag reads a session's @ws_session tag as its id without changing tmux: a qid is itself, a display id (a tag set before migration 16) is the session whose id has it, and one no session has is none. TagOf reads a session's tag as tmux has it, and TagNames says whether a tag names a task. RunningOf is a task's running session, tagged with its id or of its name; TagIfUntagged tags one found by its name, so Stop stops it. AnotherRuns says whether another session runs for a terminal to switch to.
//
// Layout and RepoLayout lay out a task's session as Windows; Open opens
// them in a session, starting it with the run's environment (stdio.Env)
// and its Tags; Unopened is what a session hasn't got yet.
//
// All reads every session, and AllIn does in the caller's transaction. Running reads every running tmux session's windows (RunningWindow: id, index, name) in one tmux call, in index order, by session name; with no server running it gives an empty map and no error, and tmux output where no window parses is an error.
package session
