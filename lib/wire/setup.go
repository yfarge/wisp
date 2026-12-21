package wire

import "net/url"

// PathSetupTask is wisp setup [<task>[/<repo>]]: POST SetupTask, answered
// with SetupSteps, or with SetupRun when Here is set. An agent's is
// refused outside its task and its sub tasks (task/setup).
const PathSetupTask = "/v1/tasks/setup"

// PathSetupState is wisp setup --wait's read: GET PathSetupState?ref=<ref>,
// answered with SetupState, the one worktree ref names (a task's only
// one). It reads only that worktree's setup, once a second while a
// window waits.
const PathSetupState = "/v1/setup"

// SetupState is where a worktree's setup stands: its latest run's state
// (the picker's: not run, succeeded, failed, running or died), the
// worktree's address and that run's log. A task with no worktrees is not
// run, with neither.
type SetupState struct {
	State   string `json:"state"`
	Address string `json:"address,omitempty"`
	Log     string `json:"log,omitempty"`
}

// SetupTask is POST PathSetupTask's body: the task, or one worktree of
// it, whose setup to rerun. Here is a worktree with no session, whose
// setup wisp setup runs in your terminal: the client holds its lock
// (SetupHere.Lock) and asks for the run it runs.
type SetupTask struct {
	TaskRef
	Here bool `json:"here,omitempty"`
}

// SetupSteps is wisp setup's answer: a step for each of the task's
// worktrees, in order. wispd has done each step but those with Here: it
// said the lines, and Failed is a worktree whose setup couldn't start,
// whose lines say why. Here is one the client runs in your terminal.
type SetupSteps struct {
	Steps []SetupStep `json:"steps"`
}

// SetupStep is one worktree's part of SetupSteps.
type SetupStep struct {
	Lines  []Line     `json:"lines,omitempty"`
	Failed bool       `json:"failed,omitempty"`
	Here   *SetupHere `json:"here,omitempty"`
}

// SetupHere is a worktree whose setup runs in your terminal: its address,
// which SetupTask names it by, and the file its setup lock is held in.
type SetupHere struct {
	Address string `json:"address"`
	Lock    string `json:"lock"`
}

// PathSetup is a setup run's moments, which the process running its
// commands posts: POST /v1/setup/{id}/{action} (SetupAction), id the run's
// qid or display id.
const PathSetup = "/v1/setup/"

// The actions of PathSetup.
const (
	// SetupStartedAction is the setup window starting run id: POST
	// SetupStarted, answered with SetupRun: the run by its qid, and its
	// SetupScript. wispd records the window's pane and the script, and
	// sets the window working.
	SetupStartedAction = "started"
	// SetupFinishedAction is run id's end: POST SetupFinished, answered
	// with Said. wispd records the end, the lockfiles' hashes and
	// setup_finished, and raises setup.failed for a non-zero exit.
	SetupFinishedAction = "finished"
	// SetupRetryAction is r in the window after a failure: wispd begins
	// the worktree's next run, answered with SetupRun.
	SetupRetryAction = "retry"
	// SetupClosedAction is q in the window after a failure: wispd clears
	// the window's status, answered with Said.
	SetupClosedAction = "closed"
)

// SetupAction is the path of action on the setup run id names.
func SetupAction(id, action string) string {
	return PathSetup + url.PathEscape(id) + "/" + action
}

// SetupStarted is POST SetupStartedAction's body: the worktree the window
// was opened for, which must be the run's, and the window's pane
// ($TMUX_PANE), "" for a run in a terminal.
type SetupStarted struct {
	TaskRef
	Pane string `json:"pane,omitempty"`
}

// SetupScript is what a setup run runs: its commands, the variables they
// run with (scripts.Env's), the config's exec prefix, and the log it
// writes.
type SetupScript struct {
	Script []string          `json:"script"`
	Env    map[string]string `json:"env,omitempty"`
	Exec   string            `json:"exec,omitempty"`
	Log    string            `json:"log"`
}

// SetupFinished is POST SetupFinishedAction's body: the run's exit code,
// 0 when every command succeeded.
type SetupFinished struct {
	Exit int `json:"exit"`
}

// SetupRun is a setup run wispd began, and what it runs.
type SetupRun struct {
	ID        string `json:"id"`
	DisplayID string `json:"display_id"`
	SetupScript
}

// EventSetupFinished is a setup run's end the process that ran it
// couldn't post: it spools it as a HarnessWisp envelope, with
// SetupFinishedEvent as its payload, which wispd records as it drains the
// spool: as it starts, and every 2 s while it runs.
const EventSetupFinished = "setup-finished"

// SetupFinishedEvent is EventSetupFinished's payload: the run, by its qid,
// and its end.
type SetupFinishedEvent struct {
	Run string `json:"run"`
	SetupFinished
}
