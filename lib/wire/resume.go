package wire

// PathResumeTask is wisp resume <task>, and each task wisp resume --all
// restores: POST ResumeTask, answered with Started. A run that holds the
// task, cut short, is finished first: wispd resumes it and answers it
// Following and Again, and the client follows it, then posts again.
const PathResumeTask = "/v1/tasks/resume"

// ResumeTask is POST PathResumeTask's body: the task to resume. Restore
// is a task wisp resume --all restores, after its plan (PathRestore): one
// archived since, or whose session runs by now, has nothing to run, and
// the config's warnings, which the plan said, aren't said again.
type ResumeTask struct {
	RunCommand
	TaskRef
	Restore bool `json:"restore,omitempty"`
}

// PathRestore is wisp resume --all's plan: GET, answered with
// RestorePlan. An agent's is refused (task/resume).
const PathRestore = "/v1/restore"

// RestorePlan is what wisp resume --all restores: the sessions running
// when tmux died that don't run now, most recently active first (Tasks),
// and why each other one is skipped (Skipped): its worktree is gone, a
// run that is parked or under way holds it, or it is in the old layout.
// Lines are the config's warnings.
type RestorePlan struct {
	Tasks   []RestoreTask `json:"tasks"`
	Skipped []string      `json:"skipped,omitempty"`
	Lines   []Line        `json:"lines,omitempty"`
}

// RestoreTask is a task wisp resume --all restores: its id, and its name,
// which its ResumeTask names.
type RestoreTask struct {
	TaskID string `json:"task_id"`
	Task   string `json:"task"`
}

// Resumed is a resume run's result (Run.Result): the session it resumed;
// whether it built that session, which wasn't running (Built), and
// whether it runs now (Running); why building it failed, with that
// error's code ("" when it didn't); how many agents it resumed in their
// conversations; why each other one started fresh; and what failed as
// they started.
type Resumed struct {
	Session  string   `json:"session"`
	Built    bool     `json:"built,omitempty"`
	Running  bool     `json:"running,omitempty"`
	Error    string   `json:"error,omitempty"`
	Code     string   `json:"code,omitempty"`
	Resumed  int      `json:"resumed,omitempty"`
	Fresh    []string `json:"fresh,omitempty"`
	Problems []string `json:"problems,omitempty"`
}
