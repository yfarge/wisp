package wire

// PathSnapshot asks wispd for the snapshots of the running sessions: POST
// /v1/snapshot, which wisp snapshot sends as tmux's hooks run it, its
// environment the caller's (its tmux server and pane). wispd captures
// every session once no ask has come for a moment, and answers at once.
const PathSnapshot = "/v1/snapshot"

// Snapshot is POST /v1/snapshot's body: nothing more than the request's
// environment, which every client sends.
type Snapshot struct{}
