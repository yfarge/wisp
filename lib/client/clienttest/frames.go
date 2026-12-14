package clienttest

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strconv"
	"testing"

	"wisp/lib/wire"
)

// ReadFrames decodes body's watch frames as they come. The channel closes
// at the stream's end, or at the first line that doesn't decode.
func ReadFrames(body io.Reader) <-chan wire.WatchFrame {
	out := make(chan wire.WatchFrame, 64)
	go func() {
		defer close(out)
		dec := json.NewDecoder(body)
		for {
			var f wire.WatchFrame
			if dec.Decode(&f) != nil {
				return
			}
			out <- f
		}
	}()
	return out
}

// WatchFrames opens GET /v1/watch on socket as a client of build, and
// gives its frames as they come (ReadFrames). The stream closes when the
// test ends. A reply that isn't 200 fails the test.
func WatchFrames(t testing.TB, socket, build string) <-chan wire.WatchFrame {
	t.Helper()
	c := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", socket)
	}}}
	req, err := http.NewRequest(http.MethodGet, "http://wispd"+wire.PathWatch, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(wire.HeaderBuild, build)
	req.Header.Set(wire.HeaderAPI, strconv.Itoa(wire.API))
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/watch: %d", resp.StatusCode)
	}
	return ReadFrames(resp.Body)
}

// WriteFrames writes each frame on a line of its own and flushes each, as
// wispd's watch does. A stub's handler sets the headers first.
func WriteFrames(w http.ResponseWriter, fs ...wire.WatchFrame) {
	enc := json.NewEncoder(w)
	for _, f := range fs {
		_ = enc.Encode(f)
		w.(http.Flusher).Flush()
	}
}
