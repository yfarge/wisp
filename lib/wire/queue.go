package wire

import "time"

// PathQueue is GET /v1/queue: Queue, the sessions waiting on you.
const PathQueue = "/v1/queue"

// Queue is the reply to PathQueue: Line, the status bar's text, which
// wispd renders, and Waiting, the sessions waiting on you, needs you first,
// then done, each oldest first. Waiting is always a list.
type Queue struct {
	Line    string      `json:"line"`
	Waiting []QueueItem `json:"waiting"`
}

// QueueItem is one session waiting on you: the tmux pane waiting longest
// in it, the session's name, the pane's status and since when.
type QueueItem struct {
	Pane   string    `json:"pane"`
	Task   string    `json:"task"`
	Status string    `json:"status"`
	Since  time.Time `json:"since"`
}
