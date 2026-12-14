package client_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"wisp/lib/client"
	"wisp/lib/client/clienttest"
	"wisp/lib/wire"
)

// ndjson answers each update a line, flushing each, as wispd's watch does.
func ndjson(us ...wire.RunUpdate) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-ndjson")
		enc := json.NewEncoder(w)
		for _, u := range us {
			_ = enc.Encode(u)
			w.(http.Flusher).Flush()
		}
	}
}

// Watch asks GET /v1/runs/{id}?watch and gives each update in order, then
// the run's end.
func TestWatchGivesEachUpdateThenTheEnd(t *testing.T) {
	var asked string
	p := clienttest.Stub(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = r.Method + " " + r.RequestURI
		ndjson(wire.RunUpdate{State: &wire.Run{State: "running"}},
			wire.RunUpdate{Line: "wisp: wrote one", Stream: wire.StreamErr},
			wire.RunUpdate{Line: "wrote one", Stream: wire.StreamOut},
			wire.RunUpdate{End: &wire.End{Error: &wire.Error{Code: "parked", Message: "K: parked"}}})(w, r)
	}))
	var got []wire.RunUpdate
	end, err := client.New(p.Socket).Watch(context.Background(), "qid::run:r", func(u wire.RunUpdate) { got = append(got, u) })
	if err != nil {
		t.Fatal(err)
	}
	if asked != "GET "+wire.PathRun+"qid::run:r?watch" {
		t.Errorf("asked %q", asked)
	}
	if end == nil || end.Error == nil || end.Error.Code != "parked" || len(got) != 3 ||
		got[0].State == nil || got[1].Line != "wisp: wrote one" || got[2].Stream != wire.StreamOut {
		t.Errorf("Watch = %+v, %+v", end, got)
	}
}

// A stream that stops before the run's end was cut short (wispd stopping):
// ErrCutShort, which is ErrUnavailable, so the caller reads it again.
func TestAWatchCutShortIsUnavailable(t *testing.T) {
	p := clienttest.Stub(t, ndjson(wire.RunUpdate{State: &wire.Run{State: "running"}}))
	n := 0
	end, err := client.New(p.Socket).Watch(context.Background(), "r", func(wire.RunUpdate) { n++ })
	if end != nil || !errors.Is(err, client.ErrCutShort) || !errors.Is(err, client.ErrUnavailable) || n != 1 {
		t.Errorf("Watch = %+v, %v after %d updates; want ErrCutShort after 1", end, err, n)
	}
	if _, err := client.New(clienttest.Paths(t).Socket).Watch(context.Background(), "r", func(wire.RunUpdate) {}); !errors.Is(err, client.ErrDown) {
		t.Errorf("Watch with no wispd = %v, want ErrDown", err)
	}
}

// A watch wispd refuses is its *wire.Error, as Do gives it.
func TestARefusedWatchIsAWireError(t *testing.T) {
	p := clienttest.Stub(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(wire.Error{Code: wire.CodeNotFound, Message: "no workflow run nope"})
	}))
	_, err := client.New(p.Socket).Watch(context.Background(), "nope", func(wire.RunUpdate) {})
	var we *wire.Error
	if !errors.As(err, &we) || we.Code != wire.CodeNotFound || we.Message != "no workflow run nope" {
		t.Errorf("Watch = %v, want the not found", err)
	}
}

// A watch has no budget: it waits for the run's end as long as ctx does,
// and stops when ctx ends.
func TestAWatchWaitsUntilCtxEnds(t *testing.T) {
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	p := clienttest.Stub(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ndjson(wire.RunUpdate{State: &wire.Run{State: "running"}})(w, r)
		time.Sleep(client.CommandBudget + 300*time.Millisecond) // past any budget a call has
		ndjson(wire.RunUpdate{End: &wire.End{}})(w, r)
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	end, err := client.New(p.Socket).Watch(context.Background(), "r", func(wire.RunUpdate) {})
	if err != nil || end == nil || end.Error != nil {
		t.Errorf("a slow run's Watch = %+v, %v; want its end", end, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := client.New(p.Socket).Watch(ctx, "r", func(wire.RunUpdate) {}); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Watch with ctx ended = %v, want ctx's error", err)
	}
}
