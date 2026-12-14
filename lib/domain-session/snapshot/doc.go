// Package snapshot owns each session's windows and layout as last seen while tmux ran, and plans a restore from them.
//
// Save writes a running session's snapshot when it changed and clears the session's stopped. MarkGone marks stopped the sessions the running tmux server lost. LastDeadServer finds the server that died last, whose sessions a restore brings back. When a session's folder moves (rename, migrate), MoveDirs moves its pane folders, and on migrate renames its windows, in the caller's transaction; MoveDirsIn (service.go) is the service a workflow calls for it, checking task/migrate or task/rename by the why it takes.
//
// Capturer.Capture saves every running wisp session's snapshot, and CaptureNow does with the process table read now.
//
// Procs reads the process table (pid, parent, state and arguments) from ps, as ParseProcs parses it; Parents maps each pid to its parent's. StartOf is when a process started, to the second, in UTC, from ps's lstart, as ParseStart reads it.
package snapshot
