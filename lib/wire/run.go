package wire

import "time"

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
	ID         string     `json:"id"`
	DisplayID  string     `json:"display_id"`
	Workflow   string     `json:"workflow"`
	Version    int        `json:"version"`
	TaskID     string     `json:"task_id"`
	Task       string     `json:"task"`
	State      string     `json:"state"`
	Reason     string     `json:"reason,omitempty"`
	Error      string     `json:"error,omitempty"`
	At         string     `json:"at,omitempty"`
	OwnerPID   int        `json:"owner_pid,omitempty"`
	Caller     Caller     `json:"caller"`
	StartedAt  time.Time  `json:"started_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
	EndedAt    time.Time  `json:"ended_at,omitzero"`
	Activities []Activity `json:"activities"`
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
	State  *Run   `json:"state,omitempty"`
	End    *End   `json:"end,omitempty"`
}

// End is a watched run's last update. Error is nil when the run
// completed; else what the command that ran it fails with: its code
// (parked for a parked run) and its message.
type End struct {
	Error *Error `json:"error,omitempty"`
}
