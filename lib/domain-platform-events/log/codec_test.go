package log

import (
	"reflect"
	"testing"
	"time"
)

// An event with every field set, and one with every optional field empty,
// read back as what was written. A field left out reads as the zero value.
func TestCodecEventRoundTrips(t *testing.T) {
	st := openRealStore(t)
	at := time.Date(2026, 12, 8, 10, 0, 0, 123456789, time.UTC)
	full := Event{
		At: at, Kind: WorktreeAdded, Task: "feat", TaskID: taskID, Repo: "backend",
		Actor:  Actor{Kind: Agent, Task: "other", Pane: paneID},
		Detail: map[string]any{"from": "a", "to": "b"},
		RunID:  runID,
	}
	bare := Event{At: at.Add(time.Second), Kind: TaskArchived, Task: "feat", Actor: Actor{Kind: User}}
	for _, e := range []Event{full, bare} {
		if err := Record(st.DB, e); err != nil {
			t.Fatal(err)
		}
	}
	got, err := Find(st.DB, "", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("events = %+v, want 2", got)
	}
	// The envelope's own fields are TestRecordStillWritesTheOldKinds's.
	if g := oldFields(got[1]); !reflect.DeepEqual(g, full) {
		t.Errorf("full event = %+v, want %+v", g, full)
	}
	if g := oldFields(got[0]); !reflect.DeepEqual(g, bare) {
		t.Errorf("bare event = %+v, want %+v", g, bare)
	}
}

// oldFields is e with only the fields Event had before the envelope.
func oldFields(e Event) Event {
	e.ID, e.Seq, e.Type, e.Payload, e.Source = "", 0, "", nil, Source{}
	return e
}
