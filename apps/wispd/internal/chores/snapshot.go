package chores

import (
	"context"
	"time"
)

// SnapshotAfter is how long the snapshot chore waits after the last ask.
const SnapshotAfter = 500 * time.Millisecond

// Snapshot is the snapshot chore. wisp snapshot, which tmux's hooks run
// when windows and panes come, go or are renamed, asks wispd for the
// snapshots (POST /v1/snapshot), which pokes it. capture saves every
// running session at once (snapshot.Capturer), so the chore waits until
// no ask, for any session, has come for SnapshotAfter, then captures
// once (F27); one asked for as wispd stops is captured before it exits,
// with a context that ends after the chore's StopWait (2 s), which kills
// a hung tmux. capture's tmux and ps calls take its context.
// It has no timer: the status chore captures every 5 s.
func Snapshot(capture func(ctx context.Context)) Chore {
	return Chore{Name: "snapshot", After: SnapshotAfter, Run: func(ctx context.Context) error {
		capture(ctx)
		return nil
	}}
}
