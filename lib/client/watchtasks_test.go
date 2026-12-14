package client_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"testing"
	"time"

	"wisp/lib/client"
	"wisp/lib/client/clienttest"
	"wisp/lib/wire"
)

var (
	taskA  = wire.Task{ID: "a", Name: "feat-a"}
	taskB  = wire.Task{ID: "b", Name: "feat-b"}
	taskB2 = wire.Task{ID: "b", Name: "feat-b2"}
)

// frames answers GET /v1/watch from build with fs, then ends the stream.
func frames(build string, fs ...wire.WatchFrame) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(wire.HeaderBuild, build)
		w.Header().Set("Content-Type", "application/x-ndjson")
		clienttest.WriteFrames(w, fs...)
	}
}

func snapshot(epoch string, seq uint64, ts ...wire.Task) wire.WatchFrame {
	return wire.WatchFrame{Epoch: epoch, Seq: seq, Snapshot: &wire.WatchState{Tasks: ts}}
}

func change(epoch string, seq uint64, c wire.WatchChange) wire.WatchFrame {
	return wire.WatchFrame{Epoch: epoch, Seq: seq, Change: &c}
}

func stopping(epoch string, seq uint64) wire.WatchFrame {
	return wire.WatchFrame{Epoch: epoch, Seq: seq, Stopping: "wispd stopped"}
}

// watchTasks runs WatchTasks against h, and gives each list it saw and its end.
func watchTasks(t *testing.T, ctx context.Context, h http.Handler) ([]client.TaskList, error) {
	t.Helper()
	p := clienttest.Stub(t, h)
	var got []client.TaskList
	err := client.New(p.Socket).WatchTasks(ctx, func(l client.TaskList) { got = append(got, l) })
	return got, err
}

// names reads a list's tasks as id=name.
func names(l client.TaskList) []string {
	var out []string
	for _, t := range l.Tasks {
		out = append(out, t.ID+"="+t.Name)
	}
	return out
}

// WatchTasks asks GET /v1/watch, gives the snapshot's list, then the list
// after each change, in the change's order, each with the reply's build.
func TestWatchTasksGivesTheSnapshotThenEachChange(t *testing.T) {
	var asked string
	got, err := watchTasks(t, context.Background(), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = r.Method + " " + r.RequestURI
		frames("b1",
			snapshot("e1", 2, taskA, taskB),
			change("e1", 3, wire.WatchChange{Tasks: []wire.Task{taskB2}, Order: []string{"b", "a"}}),
			change("e1", 4, wire.WatchChange{Gone: []string{"a"}, Order: []string{"b"}}),
			stopping("e1", 4),
		)(w, r)
	}))
	if asked != "GET "+wire.PathWatch {
		t.Errorf("asked %q", asked)
	}
	var se *client.StoppingError
	if !errors.As(err, &se) {
		t.Errorf("WatchTasks = %v, want the stopping", err)
	}
	want := [][]string{{"a=feat-a", "b=feat-b"}, {"b=feat-b2", "a=feat-a"}, {"b=feat-b2"}}
	if len(got) != len(want) {
		t.Fatalf("each saw %d lists, want %d: %+v", len(got), len(want), got)
	}
	for i, l := range got {
		if !slices.Equal(names(l), want[i]) || l.Build != "b1" || l.Epoch != "e1" || l.Seq != uint64(2+i) {
			t.Errorf("list %d = %+v, want %v from build b1, epoch e1, seq %d", i, l, want[i], 2+i)
		}
	}
}

// The config's and the read's errors stay as the last frame that set
// them said, until a change sets them again; "" clears them.
func TestWatchTasksCarriesConfigAndErrorUntilTheyChange(t *testing.T) {
	bad, locked, none := "bad", "database is locked", ""
	first := snapshot("e1", 0, taskA)
	first.Snapshot.Config = "was bad"
	got, _ := watchTasks(t, context.Background(), frames("b1",
		first,
		change("e1", 1, wire.WatchChange{Order: []string{"a"}, Config: &bad, Error: &locked}),
		change("e1", 2, wire.WatchChange{Tasks: []wire.Task{taskA}, Order: []string{"a"}}),
		change("e1", 3, wire.WatchChange{Order: []string{"a"}, Config: &none}),
		change("e1", 4, wire.WatchChange{Order: []string{"a"}, Error: &none}),
	))
	want := []struct{ config, err string }{{"was bad", ""}, {"bad", locked}, {"bad", locked}, {"", locked}, {"", ""}}
	if len(got) != len(want) {
		t.Fatalf("each saw %d lists, want %d: %+v", len(got), len(want), got)
	}
	for i, l := range got {
		if l.Config != want[i].config || l.Error != want[i].err {
			t.Errorf("list %d has Config %q, Error %q; want %q, %q", i, l.Config, l.Error, want[i].config, want[i].err)
		}
	}
}

// A frame out of order is ErrStartOver: a seq that skips one, another
// epoch, an order naming a task it never had, or a first frame that isn't
// a snapshot. A heartbeat before the snapshot is fine.
func TestWatchTasksStartsOverOnAGap(t *testing.T) {
	for name, tc := range map[string]struct {
		fs    []wire.WatchFrame
		lists int
	}{
		"a skipped seq": {[]wire.WatchFrame{snapshot("e1", 2, taskA),
			change("e1", 4, wire.WatchChange{Order: []string{"a"}})}, 1},
		"another epoch": {[]wire.WatchFrame{snapshot("e1", 2, taskA),
			change("e2", 3, wire.WatchChange{Order: []string{"a"}})}, 1},
		"an unknown id": {[]wire.WatchFrame{snapshot("e1", 2, taskA),
			change("e1", 3, wire.WatchChange{Order: []string{"a", "c"}})}, 1},
		"a change first": {[]wire.WatchFrame{
			change("e1", 3, wire.WatchChange{Tasks: []wire.Task{taskA}, Order: []string{"a"}})}, 0},
		"a second snapshot": {[]wire.WatchFrame{snapshot("e1", 2, taskA), snapshot("e1", 2, taskB)}, 1},
	} {
		got, err := watchTasks(t, context.Background(), frames("b1", tc.fs...))
		if !errors.Is(err, client.ErrStartOver) || !errors.Is(err, client.ErrUnavailable) || len(got) != tc.lists {
			t.Errorf("%s: WatchTasks = %v after %d lists, want ErrStartOver after %d", name, err, len(got), tc.lists)
		}
	}

	got, err := watchTasks(t, context.Background(), frames("b1",
		wire.WatchFrame{}, snapshot("e1", 0, taskA), wire.WatchFrame{Epoch: "e1"}, stopping("e1", 0)))
	var se *client.StoppingError
	if !errors.As(err, &se) || len(got) != 1 {
		t.Errorf("heartbeats around a snapshot: WatchTasks = %v after %d lists, want the stopping after 1", err, len(got))
	}
}

// A frame that doesn't decode is ErrStartOver, which is ErrUnavailable:
// the caller watches again from a new snapshot.
func TestWatchTasksStartsOverOnAGarbledFrame(t *testing.T) {
	got, err := watchTasks(t, context.Background(), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		frames("b1", snapshot("e1", 0, taskA))(w, r)
		_, _ = w.Write([]byte("{\"epoch\":\njunk\n"))
	}))
	if !errors.Is(err, client.ErrStartOver) || !errors.Is(err, client.ErrUnavailable) || len(got) != 1 {
		t.Errorf("a garbled frame: WatchTasks = %v after %d lists, want ErrStartOver after 1", err, len(got))
	}
}

// A start-over frame is ErrStartOver, and a stopping frame a
// *StoppingError with wispd's why; both are ErrUnavailable.
func TestWatchTasksEndsOnStartOverAndStopping(t *testing.T) {
	got, err := watchTasks(t, context.Background(), frames("b1",
		snapshot("e1", 0, taskA), wire.WatchFrame{Epoch: "e1", StartOver: "fell behind"}))
	if !errors.Is(err, client.ErrStartOver) || !errors.Is(err, client.ErrUnavailable) || len(got) != 1 {
		t.Errorf("a start-over: WatchTasks = %v after %d lists, want ErrStartOver after 1", err, len(got))
	}

	got, err = watchTasks(t, context.Background(), frames("b1", snapshot("e1", 0, taskA), stopping("e1", 0)))
	var se *client.StoppingError
	if !errors.As(err, &se) || se.Why != "wispd stopped" || !errors.Is(err, client.ErrUnavailable) || len(got) != 1 {
		t.Errorf("a stopping: WatchTasks = %v after %d lists, want *StoppingError{wispd stopped} after 1", err, len(got))
	}
}

// A stream that ends with no stopping frame was cut short: ErrCutShort,
// whose words name no run, since the picker shows them. With no wispd,
// it is ErrDown.
func TestWatchTasksCutShort(t *testing.T) {
	got, err := watchTasks(t, context.Background(), frames("b1", snapshot("e1", 0, taskA)))
	if !errors.Is(err, client.ErrCutShort) || !errors.Is(err, client.ErrUnavailable) || len(got) != 1 {
		t.Errorf("WatchTasks = %v after %d lists, want ErrCutShort after 1", err, len(got))
	}
	if want := "wispd is unavailable: wispd's stream stopped before its end"; client.ErrCutShort.Error() != want {
		t.Errorf("ErrCutShort reads %q, want %q", client.ErrCutShort, want)
	}
	err = client.New(clienttest.Paths(t).Socket).WatchTasks(context.Background(), func(client.TaskList) {})
	if !errors.Is(err, client.ErrDown) {
		t.Errorf("WatchTasks with no wispd = %v, want ErrDown", err)
	}
}

// No frame for three heartbeats is ErrSilent; each heartbeat starts the
// count again. ctx ending first is ctx's error.
func TestWatchTasksGoesSilent(t *testing.T) {
	client.SetWatchHeartbeat(t, 100*time.Millisecond) // silent after 300 ms
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	hold := func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}

	got, err := watchTasks(t, context.Background(), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		frames("b1", snapshot("e1", 0, taskA))(w, r)
		hold(w, r)
	}))
	if !errors.Is(err, client.ErrSilent) || !errors.Is(err, client.ErrUnavailable) || len(got) != 1 {
		t.Errorf("a silent stream: WatchTasks = %v after %d lists, want ErrSilent after 1", err, len(got))
	}

	got, err = watchTasks(t, context.Background(), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		frames("b1", snapshot("e1", 0, taskA))(w, r)
		for end := time.Now().Add(1200 * time.Millisecond); time.Now().Before(end); time.Sleep(30 * time.Millisecond) {
			clienttest.WriteFrames(w, wire.WatchFrame{Epoch: "e1"})
		}
		clienttest.WriteFrames(w, stopping("e1", 0))
	}))
	var se *client.StoppingError
	if !errors.As(err, &se) || len(got) != 1 {
		t.Errorf("heartbeats for 4 silences: WatchTasks = %v after %d lists, want the stopping after 1", err, len(got))
	}

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err = watchTasks(t, ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		frames("b1", snapshot("e1", 0, taskA))(w, r)
		hold(w, r)
	}))
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("WatchTasks with ctx ended = %v, want ctx's error", err)
	}
}

// A 426 is a *SkewError with wispd's build, and a refusal its *wire.Error.
func TestWatchTasksOnSkewAndRefusal(t *testing.T) {
	_, err := watchTasks(t, context.Background(), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(wire.HeaderBuild, "other")
		w.Header().Set(wire.HeaderAPI, strconv.Itoa(wire.API+1))
		w.Header().Set(wire.HeaderMinAPI, strconv.Itoa(wire.API+1))
		w.WriteHeader(http.StatusUpgradeRequired)
	}))
	var skew *client.SkewError
	if !errors.As(err, &skew) || skew.DaemonBuild != "other" {
		t.Errorf("a 426: WatchTasks = %v, want a *SkewError from build other", err)
	}

	_, err = watchTasks(t, context.Background(), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(wire.Error{Code: wire.CodeNotFound, Message: "no route GET /v1/watch"})
	}))
	var we *wire.Error
	if !errors.As(err, &we) || we.Code != wire.CodeNotFound || we.Message != "no route GET /v1/watch" {
		t.Errorf("a 404: WatchTasks = %v, want its *wire.Error", err)
	}
}
