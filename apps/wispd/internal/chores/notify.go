package chores

import (
	"context"
	"time"

	"wisp/lib/domain-status/notify"
	"wisp/lib/gateway/sqlite"
)

// NotifyEvery is how often the notify chore asks for the notes due.
const NotifyEvery = 250 * time.Millisecond

// Notify is the notify chore: it claims the notes due by now and records
// notification.requested for each one still owed (notify.Deliver), then
// wakes the consumers, which post them.
type Notify struct {
	Store *sqlite.Store
	Now   func() time.Time
	// Look reads a tmux pane of wispd's server: its session's name, and
	// whether you're looking at it.
	Look notify.Look
	Logf func(format string, args ...any)
	Wake func()
	once once
}

// Pass runs the chore once.
func (n *Notify) Pass(context.Context) {
	requested, err := notify.Deliver(n.Store, n.Now(), n.Look)
	n.once.result(n.Logf, "notifying", err)
	if requested > 0 && n.Wake != nil {
		n.Wake()
	}
}
