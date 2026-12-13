package api

import (
	"net/http"

	"wisp/lib/domain-status/status"
	"wisp/lib/wire"
)

// queue is GET /v1/queue: the sessions waiting on you (status.Queue), as
// the status line prints them and wisp jump goes to them. It only reads:
// wispd's status chore keeps the statuses current.
func (d Deps) queue(w http.ResponseWriter, _ *http.Request) {
	q, err := status.Queue(d.Store)
	if err != nil {
		d.reply(w, nil, err)
		return
	}
	out := wire.Queue{Line: status.Line(q), Waiting: make([]wire.QueueItem, 0, len(q))}
	for _, e := range q {
		out.Waiting = append(out.Waiting, wire.QueueItem{Pane: e.TmuxPane, Task: e.Session, Status: string(e.Status), Since: e.Since})
	}
	d.reply(w, out, nil)
}
