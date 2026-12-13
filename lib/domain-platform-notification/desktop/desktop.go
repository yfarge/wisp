package desktop

import (
	"context"
	"sync"
	"time"

	"wisp/lib/domain-platform-events/consumer"
	"wisp/lib/domain-platform-events/log"
	"wisp/lib/domain-platform-notification/channel"
	"wisp/lib/gateway/notify"
)

// ConsumerName is the desktop consumer's name, its place in the event log.
const ConsumerName = "desktop"

// Desktop delivers notes as desktop notifications.
type Desktop struct{ n notify.Notifier }

// New returns a Desktop that posts through n.
func New(n notify.Notifier) Desktop { return Desktop{n: n} }

// Deliver posts the note unchanged, stopping when ctx ends.
func (d Desktop) Deliver(ctx context.Context, n channel.Note) error {
	return d.n.Notify(ctx, notify.Note{Title: n.Title, Message: n.Message, Pane: n.Pane, Mood: n.Mood})
}

// Consumer is the desktop consumer: it posts each notification.requested
// with no transaction open, skipping one requested more than late before
// now, which you would get long after the fact. Delivery is best effort,
// as a desktop notification is: a failure is logged, once until a post
// goes through or another failure comes, and never fails the consumer, so
// one note that can't be posted holds up no later one.
func (d Desktop) Consumer(now func() time.Time, late time.Duration, logf func(format string, args ...any)) consumer.Consumer {
	var mu sync.Mutex
	logged := ""
	return consumer.Consumer{
		Name:  ConsumerName,
		Types: []string{channel.Requested},
		Deliver: func(ctx context.Context, e log.Envelope) error {
			if now().Sub(e.ProducedAt) > late {
				return nil
			}
			n, err := channel.NoteOf(e)
			if err == nil {
				err = d.Deliver(ctx, n)
			}
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				logged = ""
			case err.Error() != logged:
				logged = err.Error()
				logf("posting a desktop notification: %v", err)
			}
			return nil
		},
	}
}
