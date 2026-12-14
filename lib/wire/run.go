package wire

import (
	"encoding/json"
	"net/url"
	"time"
)

// StartWithin is how long wispd takes, at most, to answer a command that
// starts a run (AddTask, RemoveTask) from when it reads the request: a
// command whose checks take longer starts nothing, and says so. The
// client waits longer than this (client.StartBudget), so it always has
// wispd's answer: a run it started, which it watches, or none.
const StartWithin = 90 * time.Second

// Caller is who started a run. AgentID is the agent's qid, when wisp knew
// which agent it was.
type Caller struct {
	Kind    string `json:"kind"`
	Task    string `json:"task,omitempty"`
	TaskID  string `json:"task_id,omitempty"`
	Pane    string `json:"pane,omitempty"`
	AgentID string `json:"agent_id,omitempty"`
}

// Activity is one step of a run.
type Activity struct {
	Seq      int    `json:"seq"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	State    string `json:"state"`
	Attempts int    `json:"attempts"`
	Error    string `json:"error,omitempty"`
}

// Run is what `wisp workflow list|show` print. It never carries a run's
// input or environment. State is running, undoing, parked, completed,
// cancelled, failed, or interrupted, which wispd decides. At is the activity
// an unfinished run is at.
type Run struct {
	ID        string `json:"id"`
	DisplayID string `json:"display_id"`
	Workflow  string `json:"workflow"`
	Version   int    `json:"version"`
	TaskID    string `json:"task_id"`
	Task      string `json:"task"`
	State     string `json:"state"`
	Reason    string `json:"reason,omitempty"`
	Error     string `json:"error,omitempty"`
	At        string `json:"at,omitempty"`
	OwnerPID  int    `json:"owner_pid,omitempty"`
	// Undoing is set on an interrupted run that was being undone when its
	// owner stopped, which its state, interrupted, doesn't say.
	Undoing    bool       `json:"undoing,omitempty"`
	Caller     Caller     `json:"caller"`
	StartedAt  time.Time  `json:"started_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
	EndedAt    time.Time  `json:"ended_at,omitzero"`
	Activities []Activity `json:"activities"`
	// Result is what a completed run of a workflow that gives one did, as
	// its workflow reads it from its activities' outputs: a resume's is
	// Resumed. Absent for any other run.
	Result json.RawMessage `json:"result,omitempty"`
}

// Runs is the reply to PathRuns.
type Runs struct {
	Runs []Run `json:"runs"`
}

// The streams a run's line was written to: a command's stdout (what it
// prints as its result) or its stderr (the engine's lines, retries,
// warnings).
const (
	StreamOut = "out"
	StreamErr = "err"
)

// RunUpdate is one line of GET /v1/runs/{id}?watch, newline-delimited
// JSON: one line the run wrote, with its stream (StreamErr when empty);
// the run's state at a checkpoint; or, last, its end. A stream that stops
// without an end was cut short (wispd stopping): the client reads it
// again.
type RunUpdate struct {
	Line   string `json:"line,omitempty"`
	Stream string `json:"stream,omitempty"`
	// Redraw is set on a line that ended at a \r alone, as a progress
	// line a program redraws does: the next line is drawn over it. A line
	// ends at a \n otherwise.
	Redraw bool `json:"redraw,omitempty"`
	State  *Run `json:"state,omitempty"`
	End    *End `json:"end,omitempty"`
}

// End is a watched run's last update. Error is nil when the run
// completed; else what the command that ran it fails with: its code
// (parked for a parked run) and its message.
type End struct {
	Error *Error `json:"error,omitempty"`
}

// RunCommand is what every command endpoint takes, beside its own input:
// the client's whole environment, which the run's activities use and
// whose secret-named variables wispd never stores, and its -v, a line per
// activity.
type RunCommand struct {
	Env     []string `json:"env"`
	Verbose bool     `json:"verbose,omitempty"`
}

// Started is a command endpoint's reply: the run it started, which the
// client then watches (GET PathRun+id+"?watch"). Lines are what the
// command says before its run, each on its stream. NoRun is a command
// with nothing to run: its Lines say what it did, and there is no run to
// watch. Attach is the tmux session the client attaches to once the run
// completes ("" for none), as wisp add does. InOwnSession is a run that
// closes the window the command runs in, as wisp remove from inside the
// task's session does: the client says the Lines and leaves the run to
// wispd, unwatched. After are lines the client says once the run
// completes. Queued is a run that waits its turn, as one wisp migrate
// does while another executes. Following is a run the command found
// under way, which it didn't start, as wisp migrate follows another's
// move of a task: the client follows it to its end, and a signal only
// stops it watching, never cancels it. Again is a run the command met
// holding its task, cut short, which wispd finishes first, as wisp resume
// meets one: once it has followed it, the client asks again.
type Started struct {
	ID           string `json:"id"`
	DisplayID    string `json:"display_id"`
	Lines        []Line `json:"lines,omitempty"`
	NoRun        bool   `json:"no_run,omitempty"`
	Attach       string `json:"attach,omitempty"`
	InOwnSession bool   `json:"in_own_session,omitempty"`
	After        []Line `json:"after,omitempty"`
	Queued       bool   `json:"queued,omitempty"`
	Following    bool   `json:"following,omitempty"`
	Again        bool   `json:"again,omitempty"`
}

// Line is a line a command says, on its stream (StreamOut or StreamErr).
type Line struct {
	Text   string `json:"text"`
	Stream string `json:"stream"`
}

// The actions on a run, POST RunAction(id, action):
//   - RunResume, with a RunCommand: Started. wispd executes a parked or
//     interrupted run again, its secret-named variables from the
//     resumer's environment.
//   - RunCancel, with a RunCommand: the Run as it was. A run wispd
//     executes is sent Cancel, and its engine says on the run's stream
//     what it does; one another process runs is asked to cancel; a parked
//     or interrupted one is undone by wispd, to watch.
//   - RunAbandon: the Run as it ends, failed, undoing nothing.
//   - RunMeet, with a RunCommand: Started, Following. wisp resume met the
//     run, cut short, holding the task it resumes: wispd resumes it as
//     its stored caller, with its stored environment, and the client
//     follows it. The run's secret-named variables come from the
//     command's environment only when its caller is the run's own, as
//     RunResume's do; another caller's are left out. Its -v is the
//     run's, as RunResume's is.
const (
	RunResume  = "resume"
	RunCancel  = "cancel"
	RunAbandon = "abandon"
	RunMeet    = "meet"
)

// RunAction is the path of an action on the run id names, by its qid or
// display id.
func RunAction(id, action string) string {
	return PathRun + url.PathEscape(id) + "/" + action
}
