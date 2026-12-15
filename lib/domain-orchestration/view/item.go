package view

import "time"

// Item is one task as every UI shows it. It and its rows hold only Go's
// built-in types, time.Time and view's own row types, each field tagged
// for JSON, and have no methods: Assemble fills every derived value, so no
// UI computes a rule (Decision 1).
type Item struct {
	ID          string      `json:"id"`      // the task's qid
	Name        string      `json:"name"`    // what commands take
	Session     string      `json:"session"` // its tmux session's name (Decision 7)
	Folder      string      `json:"folder"`
	Outcome     string      `json:"outcome"` // the outcome line as stored
	Line        string      `json:"line"`    // Outcome, else the first agent's conversation title
	LineIsTitle bool        `json:"line_is_title"`
	ParentID    string      `json:"parent_id,omitempty"` // as stored; may name no task
	Parent      string      `json:"parent,omitempty"`    // its parent's name, "" when none or gone
	SubTasks    []string    `json:"sub_tasks"`           // direct sub tasks' names, sorted
	DoneReason  string      `json:"done_reason,omitempty"`
	DoneAt      time.Time   `json:"done_at,omitzero"`
	Live        bool        `json:"live"` // its tmux session is running
	Archived    bool        `json:"archived"`
	Dormant     bool        `json:"dormant"`
	Gone        bool        `json:"gone"` // a worktree's folder is gone
	OldLayout   bool        `json:"old_layout"`
	Attention   string      `json:"attention"` // "" when not running or archived; else idle, working, done or needs_you
	Urgency     int         `json:"urgency"`   // status.Rank(Attention)
	Since       time.Time   `json:"since"`
	Number      int         `json:"number"` // 0 until the first setup
	PortFirst   int         `json:"port_first"`
	PortLast    int         `json:"port_last"`
	Windows     []WindowRow `json:"windows"` // while running, in order
	Repos       []RepoRow   `json:"repos"`   // by repo, then name
	Agents      []AgentRow  `json:"agents"`  // while running; most urgent first
	// Run is its unfinished workflow run; the zero RunRow for none.
	Run RunRow `json:"run,omitzero"`
}

// WindowRow is a window of a running task's session.
type WindowRow struct {
	Index int    `json:"index"`
	Name  string `json:"name"`
}

// RepoRow is one worktree of a task.
type RepoRow struct {
	ID        string    `json:"id"`       // the worktree's qid
	Repo      string    `json:"repo"`     // backend
	RepoURL   string    `json:"repo_url"` // github.com/acme/backend
	Name      string    `json:"name"`
	Address   string    `json:"address"` // how commands name it: <task>/<repo>
	Path      string    `json:"path"`
	Branch    string    `json:"branch"` // "" when it can't be read
	Created   time.Time `json:"created"`
	Archived  bool      `json:"archived"`
	Gone      bool      `json:"gone"` // its folder has no .git (Decision 10)
	OldLayout bool      `json:"old_layout"`
	Setup     SetupRow  `json:"setup"`
}

// SetupRow is where a worktree's setup stands.
type SetupRow struct {
	State      string    `json:"state"` // runs.State's String(): not run, succeeded, running, failed, died
	Running    bool      `json:"running"`
	Failed     bool      `json:"failed"` // failed or died
	Stale      bool      `json:"stale"`  // a lockfile changed since the last success
	Rerun      bool      `json:"rerun"`  // runs.WantsRerun (Decision 13)
	StartedAt  time.Time `json:"started_at,omitzero"`
	FinishedAt time.Time `json:"finished_at,omitzero"` // zero while unfinished
	ExitCode   int       `json:"exit_code"`
	Log        string    `json:"log,omitempty"`
}

// AgentRow is a pane of a running task with a status: an agent's, or a
// setup window's.
type AgentRow struct {
	Pane       string    `json:"pane"`
	TmuxPane   string    `json:"tmux_pane"`
	Window     string    `json:"window"`  // its window's name, else its id
	Harness    string    `json:"harness"` // "setup" for a setup window
	Status     string    `json:"status"`
	Reason     string    `json:"reason,omitempty"`
	Glyph      string    `json:"glyph,omitempty"` // status.Glyph(Status, Reason): ! ? ✗ ✓ ●, "" for idle and none
	Said       string    `json:"said"`            // status.Describe(Status, Reason): "needs you (approval)", "working", "no status"
	Since      time.Time `json:"since"`
	Title      string    `json:"title,omitempty"` // its conversation's
	Recap      string    `json:"recap,omitempty"`
	RecapAt    time.Time `json:"recap_at,omitzero"`
	LastPrompt string    `json:"last_prompt,omitempty"`
	LastReply  string    `json:"last_reply,omitempty"`
}

// RunRow is a task's unfinished workflow run: running, undoing or parked.
// State is "" when the task has none.
type RunRow struct {
	ID        string    `json:"id"`         // the run's qid
	DisplayID string    `json:"display_id"` // what wisp workflow takes
	Workflow  string    `json:"workflow"`
	State     string    `json:"state"`            // running, undoing, interrupted (run.Interrupted) or parked
	Activity  string    `json:"activity"`         // the one it is at (run.Run.At)
	Reason    string    `json:"reason,omitempty"` // why it parked
	Since     time.Time `json:"since"`            // its last checkpoint: updated_at
}
