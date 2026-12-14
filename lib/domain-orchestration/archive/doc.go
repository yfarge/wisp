// Package archive is the workflow behind wisp archive: it archives the
// task's worktrees and records task_archived, saves the running session's
// snapshot, so wisp resume can rebuild it as it was, and stops the
// session, the one tagged with the task's id, with its agents, switching
// every terminal on it to another session first.
//
// wispd runs it. Prepare is wisp archive's checks and plan, as the
// request's caller, in its folder and with its terminal's environment:
// what the ref names (a task is archived whole), task/archive, a run that
// holds the task, and whether the caller runs in the session it stops
// (InOwnSession), when it leaves the run to wispd. It tags an untagged
// session of the task's name with its id, so the run stops it.
//
// Its pivot is the stop, its last step. Until then a failure or a cancel
// undoes it: the task is no longer archived, unless it was before the
// run. The snapshot stays: it describes the session, which still runs.
// The stop first checks that the task is still archived: one wisp resume
// brought back meanwhile is a conflict, and the run is undone. Every run
// plans the same three steps (Plan), with no args: each reads the run's
// Input. Workflow is the registered workflow, working with Deps; its
// Completed says how to bring the task back.
package archive
