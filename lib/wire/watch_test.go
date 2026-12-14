package wire

import (
	"encoding/json"
	"reflect"
	"testing"
)

// Each kind of frame encodes and decodes to itself, and a heartbeat is
// only its epoch and seq.
func TestWatchFrameRoundTrips(t *testing.T) {
	bad, none := "bad", ""
	for name, f := range map[string]WatchFrame{
		"snapshot": {Epoch: "e1", Seq: 3, Snapshot: &WatchState{
			Tasks:  []Task{{ID: "a", Name: "feat-x"}, {ID: "b", Name: "feat-y"}},
			Config: "config.toml: bad", Error: "reading tasks: database is locked",
		}},
		"change": {Epoch: "e1", Seq: 4, Change: &WatchChange{
			Tasks: []Task{{ID: "b", Name: "feat-z"}}, Gone: []string{"a"},
			Order: []string{"b"}, Config: &bad, Error: &none,
		}},
		"start over": {Epoch: "e1", Seq: 4, StartOver: "fell behind"},
		"stopping":   {Epoch: "e1", Seq: 4, Stopping: "the executable changed"},
		"heartbeat":  {Epoch: "e1", Seq: 4},
	} {
		data, err := json.Marshal(f)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var got WatchFrame
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !reflect.DeepEqual(got, f) {
			t.Errorf("%s: %s decodes to %+v, want %+v", name, data, got, f)
		}
		if name == "heartbeat" && string(data) != `{"epoch":"e1","seq":4}` {
			t.Errorf("a heartbeat is %s, want only its epoch and seq", data)
		}
	}
	if PathWatch != "/v1/watch" || WatchHeartbeat.Seconds() != 15 {
		t.Errorf("PathWatch = %q, WatchHeartbeat = %v", PathWatch, WatchHeartbeat)
	}
}
