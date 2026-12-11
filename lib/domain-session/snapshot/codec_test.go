package snapshot

import (
	"testing"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
)

func TestCodecSnapshotRoundTrips(t *testing.T) {
	full := Snapshot{
		Server: "1700000000", Activity: time.Date(2026, 3, 12, 10, 0, 0, 123456789, time.UTC),
		Windows: []Window{
			{Name: "claude", Layout: "b25d,200x60,0,0,1", Active: true, Panes: []Pane{
				{ID: qidtest.ID[qid.Pane](1), Dir: "/wt", Command: "claude --model opus", Active: true},
				{ID: qidtest.ID[qid.Pane](2), Dir: "/wt/sub"},
			}},
			{Name: "empty", Layout: "l"},
		},
	}
	// Windows is nil, not empty, in a snapshot that has none.
	bare := Snapshot{Server: "1"}
	for i, snap := range []Snapshot{full, bare} {
		st, id := setup(t)
		if _, err := Save(st, id, snap); err != nil {
			t.Fatalf("snapshot %d: %v", i, err)
		}
		got, err := Get(st, id)
		if err != nil || got == nil {
			t.Fatalf("snapshot %d: Get = %+v, %v", i, got, err)
		}
		if !got.Same(snap) || !got.Activity.Equal(snap.Activity) {
			t.Errorf("round trip of %+v = %+v", snap, *got)
		}
	}
}
