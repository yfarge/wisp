package channel

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/domain-platform-events/log"
	"wisp/lib/gateway/sqlite"
)

// Note is one notification. Pane is the tmux pane (%N) a click goes to.
type Note struct {
	Title   string `json:"title"`
	Message string `json:"message"`
	Mood    string `json:"mood"`
	Pane    string `json:"pane"`
}

// Moods of a note.
const (
	MoodNeedsYou = "needs-you"
	MoodDone     = "done"
	MoodFailed   = "failed"
)

// Channel delivers a note somewhere, stopping when ctx ends.
type Channel interface {
	Deliver(ctx context.Context, n Note) error
}

// Requested is the event a note is asked for with: its payload is the
// Note, and its partition key the note's pane. Each channel consumes it.
const Requested = "notification.requested"

func init() {
	log.Register(Requested, func(payload json.RawMessage) string {
		var n Note
		_ = json.Unmarshal(payload, &n) // Append wrote it, so it is an object
		return n.Pane
	})
}

// Request records notification.requested for n, as of at, in the caller's
// transaction; wisp itself asks for it.
func Request(tx sqlite.Execer, n Note, at time.Time) error {
	_, err := log.Append(tx, Requested, n, log.Source{Kind: actor.System}, at)
	return err
}

// NoteOf is the note a notification.requested event asks for.
func NoteOf(e log.Envelope) (Note, error) {
	var n Note
	if err := json.Unmarshal(e.Payload, &n); err != nil {
		return Note{}, fmt.Errorf("event %s's note: %w", e.ID, err)
	}
	return n, nil
}
