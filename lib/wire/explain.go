package wire

import "time"

// PathExplain is wisp explain: GET /v1/explain/{ref}, answered with
// Explain. ref is what wisp explain takes, url.PathEscape'd: a tmux pane
// id (%N), a pane's display id or qid, or a task. It always has one.
const PathExplain = "/v1/explain/"

// Explain is the reply to PathExplain: the panes ref names, each with its
// status and its recent status events, newest first, as wisp explain
// prints them. Lines are the config's warnings, said first, when ref was
// read as a task.
type Explain struct {
	Lines []Line        `json:"lines,omitempty"`
	Panes []ExplainPane `json:"panes"`
}

// ExplainPane is one pane wisp explain shows: its display id, its tmux
// pane ("" once gone), its window, its agent's harness ("" for none), its
// status described (status.Describe) and since when (zero when not known),
// and its recent events.
type ExplainPane struct {
	ID       string         `json:"id"`
	TmuxPane string         `json:"tmux_pane"`
	Window   string         `json:"window"`
	Agent    string         `json:"agent"`
	Status   string         `json:"status"`
	Since    time.Time      `json:"since,omitzero"`
	Events   []ExplainEvent `json:"events"`
}

// ExplainEvent is one status change of a pane: when, what made it, and
// the status before and after it, each described.
type ExplainEvent struct {
	At     time.Time `json:"at"`
	Source string    `json:"source"`
	From   string    `json:"from"`
	To     string    `json:"to"`
}
