package command

import (
	"io"

	claudeh "wisp/lib/domain-agent/harness/claude"
	"wisp/lib/domain-session/pane"
	setupruns "wisp/lib/domain-setup/runs"
	taskconfig "wisp/lib/domain-task/config"
	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/process"
)

// setupWindowName is the window a worktree's setup runs in, by
// runs.WindowName.
func setupWindowName(w *task.Worktree) string {
	return setupruns.WindowName(w.RepoName, w.InTask)
}

func isSetupWindow(name string) bool { return pane.IsSetupWindow(name) }

// writeTaskSettings writes the task folder's .claude/settings.json
// (claude.WriteTaskSettings): the [task] settings and the hook router.
// Anything it can't do is a warning on w.
func writeTaskSettings(cfg taskconfig.Section, folder string, w io.Writer) {
	claudeh.WriteTaskSettings(cfg.Task.Settings, folder, process.Self(), w)
}
