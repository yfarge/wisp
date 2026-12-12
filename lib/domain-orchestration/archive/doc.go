// Package archive is the workflow behind wisp archive: it archives the
// task's worktrees and records task_archived, saves the running session's
// snapshot, so wisp resume can rebuild it as it was, and stops the
// session, the one tagged with the task's id, with its agents.
//
// Its pivot is the stop, its last step. Until then a failure or a cancel
// undoes it: the task is no longer archived, unless it was before the
// run. The snapshot stays: it describes the session, which still runs.
// The stop first checks that the task is still archived: one wisp resume
// brought back meanwhile is a conflict, and the run is undone.
// Every run plans the same three steps (Plan), with no args: each reads
// the run's Input. Workflow is the registered workflow, with the Steps
// that stay in wisp's command until the daemon (Decision 16).
package archive
