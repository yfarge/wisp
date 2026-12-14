package chores

import (
	"context"
	"testing"
	"time"
)

// wisp snapshot, which tmux's hooks run as windows and panes change, asks
// wispd for the snapshots (POST /v1/snapshot), which pokes the snapshot
// chore. It captures every session at once (F27), so it waits 500 ms after
// the last poke, for any session, and captures once: five posts in 100 ms,
// from two sessions, are one capture.
func TestSnapshotsAreDebouncedPerSession(t *testing.T) {
	if SnapshotAfter != 500*time.Millisecond {
		t.Errorf("SnapshotAfter = %v, want 500ms", SnapshotAfter)
	}
	f, l, r := newFakeTimers(t0), &logged{}, newRuns()
	c := Snapshot(func() { _ = r.run(context.Background()) })
	if c.Name != "snapshot" || c.Every != 0 || c.AtStart || c.After != SnapshotAfter {
		t.Errorf("the snapshot chore = %+v; want snapshot, poked only, after %v", c, SnapshotAfter)
	}
	s := scheduled(t, f, l, c)
	for range 5 { // backend/feat's windows, then frontend/x's
		f.poke(t, s, "snapshot")
		f.advance(20 * time.Millisecond)
	}
	f.advance(SnapshotAfter - 21*time.Millisecond)
	r.none(t, "before 500 ms since the last post")
	f.advance(time.Millisecond)
	r.wait(t, "500 ms after the last post")
	r.none(t, "a second time")
	if n := r.count(); n != 1 {
		t.Errorf("%d captures, want 1", n)
	}
}
