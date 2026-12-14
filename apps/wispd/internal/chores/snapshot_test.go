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

// A snapshot asked for less than 500 ms before wispd stops is still taken
// before the chores stop: a restore after a logout finds the windows as
// they were when tmux's hooks last ran.
func TestASnapshotPendingAsWispdStopsIsTaken(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	f, r := newFakeTimers(t0), newRuns()
	s := schedule(ctx, []Chore{Snapshot(func() { _ = r.run(context.Background()) })}, f, (&logged{}).logf)
	f.poke(t, s, "snapshot")
	f.advance(SnapshotAfter / 2)
	cancel()
	s.Wait()
	if n := r.count(); n != 1 {
		t.Errorf("%d captures as wispd stopped, want the one asked for", n)
	}
}

// A chore with nothing pending as it stops runs nothing more.
func TestNothingPendingRunsNothingAtTheStop(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	f, r := newFakeTimers(t0), newRuns()
	s := schedule(ctx, []Chore{Snapshot(func() { _ = r.run(context.Background()) })}, f, (&logged{}).logf)
	f.poke(t, s, "snapshot")
	f.advance(SnapshotAfter)
	r.wait(t, "500 ms after the post")
	cancel()
	s.Wait()
	if n := r.count(); n != 1 {
		t.Errorf("%d captures, want 1: nothing was pending at the stop", n)
	}
}
