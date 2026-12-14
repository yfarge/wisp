package api

import "net/http"

// snapshot is POST /v1/snapshot (wire.PathSnapshot), which wisp snapshot sends as tmux's hooks
// run it: it pokes the snapshot chore (Snapshot), which captures every
// running session once the asks stop for a moment, and answers at once.
// Any caller may ask: a capture records only what tmux shows.
func (d Deps) snapshot(w http.ResponseWriter, r *http.Request) {
	if d.Snapshot != nil {
		d.Snapshot()
	}
	d.reply(w, struct{}{}, nil)
}
