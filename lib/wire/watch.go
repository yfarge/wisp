package wire

import "time"

const (
	// PathWatch is the task watch: GET answers 200 with one WatchFrame
	// per line, newline-delimited JSON, until wispd stops or the watcher
	// falls behind.
	PathWatch = "/v1/watch"
	// WatchHeartbeat is how long the watch goes without a frame before
	// wispd sends a heartbeat. A watcher that hears nothing for three is
	// cut off.
	WatchHeartbeat = 15 * time.Second
)

// WatchFrame is one line of GET /v1/watch. Exactly one of Snapshot,
// Change, StartOver and Stopping is set, or none for a heartbeat.
//
// Epoch is new each time wispd starts. Seq counts the change frames of
// the epoch: a snapshot's is the last change it includes, a change's is
// one more than the frame before, and a heartbeat's, start-over's or
// stopping's is the last change sent. The first frame is always a
// snapshot; a heartbeat may come before it.
type WatchFrame struct {
	Epoch     string       `json:"epoch"`
	Seq       uint64       `json:"seq"`
	Snapshot  *WatchState  `json:"snapshot,omitempty"`
	Change    *WatchChange `json:"change,omitempty"`
	StartOver string       `json:"start_over,omitempty"` // why; the stream ends
	Stopping  string       `json:"stopping,omitempty"`   // why; the stream ends
}

// WatchState is a snapshot: every task's row, and what went wrong.
type WatchState struct {
	Tasks  []Task `json:"tasks"`            // in Assemble's order
	Config string `json:"config,omitempty"` // why config.toml doesn't decode
	Error  string `json:"error,omitempty"`  // why wispd's last read failed; Tasks are from the one before
}

// WatchChange is what changed since the frame before: the rows that are
// new or changed, whole, the ids that are gone, and every id in order, so
// the watcher never sorts. Config and Error are set only when they
// changed; "" clears them.
type WatchChange struct {
	Tasks  []Task   `json:"tasks,omitempty"`  // whole rows, new or changed
	Gone   []string `json:"gone,omitempty"`   // ids no longer there
	Order  []string `json:"order"`            // every id, in Assemble's order
	Config *string  `json:"config,omitempty"` // set when it changed
	Error  *string  `json:"error,omitempty"`  // set when it changed
}
