package channel

import "errors"

// Note is one notification. Pane is the tmux pane (%N) a click goes to.
type Note struct{ Title, Message, Mood, Pane string }

// Moods of a note.
const (
	MoodNeedsYou = "needs-you"
	MoodDone     = "done"
	MoodFailed   = "failed"
)

// Channel delivers a note somewhere.
type Channel interface{ Deliver(Note) error }

// Requests takes notification requests and hands them to the channels.
type Requests struct{ channels []Channel }

// New returns Requests that deliver to chs.
func New(chs ...Channel) *Requests { return &Requests{channels: chs} }

// Request is notification.requested. Today it delivers to each channel in
// turn and joins their errors; in stage 7 it writes the event, and each
// channel consumes it.
func (r *Requests) Request(n Note) error {
	var errs []error
	for _, c := range r.channels {
		errs = append(errs, c.Deliver(n))
	}
	return errors.Join(errs...)
}
