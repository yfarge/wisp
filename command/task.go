package command

import (
	"io"

	"wisp/config"
	"wisp/lib/common/actor"
	claudeh "wisp/lib/domain-agent/harness/claude"
	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/domain-session/pane"
	setupruns "wisp/lib/domain-setup/runs"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/process"
	"wisp/lib/gateway/sqlite"
)

// setupWindowName is the window a worktree's setup runs in, by
// runs.WindowName.
func setupWindowName(w *task.Worktree) string {
	return setupruns.WindowName(w.RepoName, w.InTask)
}

func isSetupWindow(name string) bool { return pane.IsSetupWindow(name) }

// meetTaskHolder meets the unfinished run that holds the task id, if any
// (meetHolder): its lock key is the task's id. It gives the run it met,
// nil for none; with a nil error, that run is finished.
func meetTaskHolder(st *sqlite.Store, by actor.Actor, id task.ID) (*run.Run, error) {
	unfinished, err := run.Unfinished(st.DB)
	if err != nil {
		return nil, err
	}
	h, ok := unfinished[id.Qid()]
	if !ok {
		return nil, nil
	}
	return &h, meetHolder(by, h)
}

// completed reports whether h, a run meetTaskHolder met and finished,
// went forward and completed. One that was being undone ends cancelled
// or failed: it did nothing, and the command still has its own to do.
func completed(st *sqlite.Store, h *run.Run) (bool, error) {
	got, err := run.Get(st.DB, h.ID)
	if err != nil {
		return false, err
	}
	return got.State == run.Completed, nil
}

// writeTaskSettings writes the task folder's .claude/settings.json
// (claude.WriteTaskSettings): the [task] settings and the hook router.
// Anything it can't do is a warning on w.
func writeTaskSettings(cfg *config.Config, folder string, w io.Writer) {
	claudeh.WriteTaskSettings(cfg.Task.Settings, folder, process.Self(), w)
}
