package command

import (
	"context"

	"wisp/lib/domain-orchestration/archive"
	policycheck "wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/sqlite"
)

// archiveSteps fills the archive workflow's Steps: what stays in wisp's
// command until the daemon (Decision 16), because it shares code with
// wisp remove, wisp resume and wisp restore.
func archiveSteps(st *sqlite.Store) archive.Steps {
	return archive.Steps{
		CaptureSnapshot: captureSnapshot(st),
		// Archived reads whether every worktree of the task is archived
		// now: wisp resume may have brought it back since the run began.
		// It checks task/archive, which the run checks.
		Archived: func(ctx context.Context, taskID task.ID) (bool, error) {
			if err := policycheck.Check(ctx, "task", "archive", policycheck.Facts{Task: string(taskID)}); err != nil {
				return false, err
			}
			members, err := task.Members(st, taskID)
			if err != nil {
				return false, err
			}
			return task.Archived(worktreeRows(members)), nil
		},
	}
}

// captureSnapshot is the CaptureSnapshot step archive and remove share:
// it checks session/stop on the task, as the run's caller ctx carries,
// then saves the running sessions (captureSnapshots), so the task's can
// be rebuilt as it was.
func captureSnapshot(st *sqlite.Store) func(ctx context.Context, taskID task.ID) error {
	return func(ctx context.Context, taskID task.ID) error {
		if err := policycheck.Check(ctx, "session", "stop", policycheck.Facts{Task: string(taskID)}); err != nil {
			return err
		}
		captureSnapshots(st, processes())
		return nil
	}
}
