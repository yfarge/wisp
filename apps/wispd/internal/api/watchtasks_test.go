package api

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"wisp/apps/wispd/internal/taskwatch"
	"wisp/lib/wire"
)

// heldRead is a hub's Read whose reads the test ends: began says a read
// began, and the read returns the next state given.
type heldRead struct {
	began chan struct{}
	give  chan taskwatch.State
}

func newHeldRead() *heldRead {
	return &heldRead{began: make(chan struct{}, 8), give: make(chan taskwatch.State)}
}

func (h *heldRead) read(ctx context.Context) (taskwatch.State, error) {
	h.began <- struct{}{}
	select {
	case st := <-h.give:
		return st, nil
	case <-ctx.Done():
		return taskwatch.State{}, ctx.Err()
	}
}

// next waits for a read to begin, and ends it with st.
func (h *heldRead) next(t *testing.T, st taskwatch.State) {
	t.Helper()
	select {
	case <-h.began:
	case <-time.After(5 * time.Second):
		t.Fatal("no read began within 5 s")
	}
	h.give <- st
}

// watchServer serves GET /v1/watch from a hub over read, epoch e1, as
// wispd does: each request's context is a child of the hub's.
func watchServer(t *testing.T, read *heldRead) (*httptest.Server, *taskwatch.Hub) {
	t.Helper()
	hub := taskwatch.New(taskwatch.Options{Epoch: "e1", Read: read.read, Delay: time.Millisecond, Gap: time.Millisecond})
	ctx, cancel := context.WithCancel(context.Background())
	ran := make(chan struct{})
	go func() { hub.Run(ctx); close(ran) }()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(Deps{Watch: hub}.watchTasks))
	srv.Config.BaseContext = func(net.Listener) context.Context { return ctx }
	srv.Start()
	t.Cleanup(func() {
		cancel()
		<-ran
		srv.Close()
	})
	return srv, hub
}

// startWatch sends GET /v1/watch; its reply comes on the channel once
// its headers have, or the channel closes on an error.
func startWatch(t *testing.T, srv *httptest.Server) <-chan *http.Response {
	got := make(chan *http.Response, 1)
	go func() {
		defer close(got)
		resp, err := http.Get(srv.URL + wire.PathWatch)
		if err != nil {
			t.Error(err)
			return
		}
		got <- resp
	}()
	return got
}

// headers waits for startWatch's reply.
func headers(t *testing.T, got <-chan *http.Response) *http.Response {
	t.Helper()
	select {
	case resp, ok := <-got:
		if !ok {
			t.FailNow()
		}
		t.Cleanup(func() { resp.Body.Close() })
		return resp
	case <-time.After(5 * time.Second):
		t.Fatal("no reply headers within 5 s")
		return nil
	}
}

// frames decodes body's frames as they come; the channel closes at the
// stream's end.
func frames(body io.Reader) <-chan wire.WatchFrame {
	out := make(chan wire.WatchFrame, 64)
	go func() {
		defer close(out)
		dec := json.NewDecoder(body)
		for {
			var f wire.WatchFrame
			if err := dec.Decode(&f); err != nil {
				return
			}
			out <- f
		}
	}()
	return out
}

func nextFrame(t *testing.T, fs <-chan wire.WatchFrame) wire.WatchFrame {
	t.Helper()
	select {
	case f, ok := <-fs:
		if !ok {
			t.Fatal("the stream ended")
		}
		return f
	case <-time.After(5 * time.Second):
		t.Fatal("no frame within 5 s")
		return wire.WatchFrame{}
	}
}

// GET /v1/watch answers 200, newline-delimited JSON, with its headers
// before the first read ends, then writes the hub's frames in order, a
// line each, and ends after a stopping frame.
func TestWatchStreamsTheHubsFrames(t *testing.T) {
	read := newHeldRead()
	srv, hub := watchServer(t, read)
	reply := startWatch(t, srv)
	select {
	case <-read.began:
	case <-time.After(5 * time.Second):
		t.Fatal("the watch began no read")
	}
	resp := headers(t, reply) // the read hasn't ended
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "application/x-ndjson" {
		t.Fatalf("GET /v1/watch: %d %s, want 200 application/x-ndjson", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	fs := frames(resp.Body)

	a, b := wire.Task{ID: "a", Name: "feat-a"}, wire.Task{ID: "b", Name: "feat-b"}
	read.give <- taskwatch.State{Tasks: []wire.Task{a, b}}
	a2 := wire.Task{ID: "a", Name: "feat-a", Outcome: "ship it"}
	var got []wire.WatchFrame
	got = append(got, nextFrame(t, fs))
	hub.Poke()
	read.next(t, taskwatch.State{Tasks: []wire.Task{a2, b}})
	got = append(got, nextFrame(t, fs))
	hub.Stop("asked by pid 1")
	got = append(got, nextFrame(t, fs))
	if f, ok := <-fs; ok {
		t.Errorf("a frame after the stopping frame: %+v", f)
	}

	want := []wire.WatchFrame{
		{Epoch: "e1", Seq: 0, Snapshot: &wire.WatchState{Tasks: []wire.Task{a, b}}},
		{Epoch: "e1", Seq: 1, Change: &wire.WatchChange{Tasks: []wire.Task{a2}, Order: []string{"a", "b"}}},
		{Epoch: "e1", Seq: 1, Stopping: "asked by pid 1"},
	}
	if !reflect.DeepEqual(got, want) {
		gj, _ := json.Marshal(got)
		wj, _ := json.Marshal(want)
		t.Errorf("frames\n%s\nwant\n%s", gj, wj)
	}
}

// A stream with no frame for heartbeatEvery gets a heartbeat: the epoch
// and the last seq, and nothing else.
func TestWatchSendsAHeartbeat(t *testing.T) {
	prev := heartbeatEvery
	heartbeatEvery = 50 * time.Millisecond
	t.Cleanup(func() { heartbeatEvery = prev })
	read := newHeldRead()
	srv, hub := watchServer(t, read)
	fs := frames(headers(t, startWatch(t, srv)).Body)
	a := wire.Task{ID: "a", Name: "feat-a"}
	read.next(t, taskwatch.State{Tasks: []wire.Task{a}})
	hub.Poke()
	read.next(t, taskwatch.State{Tasks: []wire.Task{{ID: "a", Name: "feat-a", Outcome: "ship it"}}})
	for f := nextFrame(t, fs); f.Change == nil; f = nextFrame(t, fs) {
		if f.Snapshot == nil && f != (wire.WatchFrame{Epoch: "e1"}) {
			t.Fatalf("before the change: %+v, want the snapshot or a heartbeat", f)
		}
	}
	if f := nextFrame(t, fs); f != (wire.WatchFrame{Epoch: "e1", Seq: 1}) {
		t.Errorf("after the change and a quiet while: %+v, want a heartbeat, epoch e1, seq 1", f)
	}
}
