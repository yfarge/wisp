package desktop

import (
	"wisp/lib/domain-platform-notification/channel"
	"wisp/lib/gateway/notify"
)

// Desktop delivers notes as desktop notifications.
type Desktop struct{ n notify.Notifier }

// New returns a Desktop that posts through n.
func New(n notify.Notifier) Desktop { return Desktop{n: n} }

// Deliver posts the note unchanged.
func (d Desktop) Deliver(n channel.Note) error {
	return d.n.Notify(notify.Note{Title: n.Title, Message: n.Message, Pane: n.Pane, Mood: n.Mood})
}
