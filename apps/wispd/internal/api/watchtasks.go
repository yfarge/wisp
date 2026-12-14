package api

import (
	"encoding/json"
	"net/http"
	"time"

	"wisp/lib/common/errs"
	"wisp/lib/wire"
)

// heartbeatEvery is how long the task watch goes without a frame before
// it sends a heartbeat: wire.WatchHeartbeat. Tests lower it.
var heartbeatEvery = wire.WatchHeartbeat

// watchTasks is GET /v1/watch (wire.PathWatch): the hub's frames for this
// watcher (Watch.Watch), newline-delimited JSON, each flushed as it
// comes, and a heartbeat (the epoch and the last seq) after
// heartbeatEvery without one. The headers go at once: the first frame
// waits for a read. It returns when the hub closes the watcher's channel
// (after a start-over or stopping frame, or once the client went) or a
// write fails. It doesn't return on the request's context alone, so a
// stopping frame queued as wispd stops is still written.
func (d Deps) watchTasks(w http.ResponseWriter, r *http.Request) {
	if d.Watch == nil {
		write(w, nil, errs.New(errs.Internal, "this wispd has no task watch"))
		return
	}
	frames := d.Watch.Watch(r.Context())
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.WriteHeader(http.StatusOK)
	flush := http.NewResponseController(w)
	if flush.Flush() != nil {
		return
	}
	enc := json.NewEncoder(w)
	send := func(f wire.WatchFrame) bool { return enc.Encode(f) == nil && flush.Flush() == nil }
	every := heartbeatEvery
	quiet := time.NewTimer(every)
	defer quiet.Stop()
	var seq uint64 // the last frame's
	for {
		select {
		case f, ok := <-frames:
			if !ok || !send(f) {
				return
			}
			seq = f.Seq
		case <-quiet.C:
			if !send(wire.WatchFrame{Epoch: d.Watch.Epoch(), Seq: seq}) {
				return
			}
		}
		quiet.Reset(every)
	}
}
