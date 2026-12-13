package channel_test

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"wisp/lib/domain-platform-events/log"
	"wisp/lib/domain-platform-notification/channel"
	"wisp/lib/gateway/sqlite"
)

// Request records notification.requested, the note as its payload, keyed
// by its pane, as of the time given; the channels consume it.
func TestRequestRecordsNotificationRequested(t *testing.T) {
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	note := channel.Note{Title: "feat", Message: "done", Pane: "%3", Mood: channel.MoodDone}
	at := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)

	if err := channel.Request(st.DB, note, at); err != nil {
		t.Fatal(err)
	}

	evs, err := log.After(st.DB, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 {
		t.Fatalf("events = %+v, want one", evs)
	}
	e := evs[0]
	if channel.Requested != "notification.requested" || e.Type != channel.Requested || e.PartitionKey != "%3" || !e.ProducedAt.Equal(at) || e.Source.Kind != "system" {
		t.Errorf("event = %+v, want notification.requested keyed %%3 at %v, by the system", e, at)
	}
	var got map[string]string
	if err := json.Unmarshal(e.Payload, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"title": "feat", "message": "done", "mood": "done", "pane": "%3"}
	if len(got) != len(want) || got["title"] != "feat" || got["message"] != "done" || got["mood"] != "done" || got["pane"] != "%3" {
		t.Errorf("payload = %v, want %v", got, want)
	}
	n, err := channel.NoteOf(e)
	if err != nil || n != note {
		t.Errorf("NoteOf = %+v, %v; want %+v", n, err, note)
	}
}
