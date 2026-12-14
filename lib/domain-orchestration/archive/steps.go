package archive

import (
	"context"
	"encoding/json"
	"fmt"
	"io"

	"wisp/lib/domain-platform-policy/check"
	"wisp/lib/domain-platform-workflow/run"
	snapshots "wisp/lib/domain-session/snapshot"
	taskconfig "wisp/lib/domain-task/config"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/sqlite"
)

// Config is what archive reads of config.toml: where tasks' folders are.
// wispd reads it for each request, and converts it from its own.
type Config struct {
	Task taskconfig.Section
}

// Deps are what the archive's activities work with: the store, and
// Capturer, which saves the running sessions' snapshots
// (snapshots.Capturer).
type Deps struct {
	Store    *sqlite.Store
	Capturer snapshots.Capturer
}

// Workflow is archive, its activities working with d. Once a run
// completes, its Completed says how to bring the task back.
func Workflow(d Deps) run.Workflow {
	w := workflow(d.steps())
	w.Completed = completed
	return w
}

// completed is what follows an archive that completed, wherever it ran:
// it says on stdout how to bring the task back, as wisp archive did once
// its run ended.
func completed(_ context.Context, _ *sqlite.Store, r run.Run, out, stdout io.Writer) {
	var in Input
	if err := json.Unmarshal(r.Input, &in); err != nil {
		fmt.Fprintf(out, "wisp: warning: reading the archive's input: %v\n", err)
		return
	}
	fmt.Fprintf(stdout, "wisp: archived %s; wisp resume %s brings it back\n", in.Task, in.Task)
}

// steps are the archive's steps, done for real.
func (d Deps) steps() steps {
	st := d.Store
	return steps{
		// CaptureSnapshot saves the running sessions, the task's among
		// them, so wisp resume can rebuild it as it was. It checks
		// session/stop on the task, which the run checks.
		CaptureSnapshot: func(ctx context.Context, taskID task.ID) error {
			if err := check.Check(ctx, "session", "stop", check.Facts{Task: string(taskID)}); err != nil {
				return err
			}
			d.Capturer.CaptureNow(st)
			return nil
		},
		// Archived reads whether every worktree of the task is archived
		// now: wisp resume may have brought it back since the run began.
		// It checks task/archive, which the run checks.
		Archived: func(ctx context.Context, taskID task.ID) (bool, error) {
			if err := check.Check(ctx, "task", "archive", check.Facts{Task: string(taskID)}); err != nil {
				return false, err
			}
			return archivedIn(st.DB, taskID)
		},
	}
}
