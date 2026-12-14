package chores

import (
	"context"
	"fmt"
	"math"
	"time"

	"wisp/lib/domain-agent/turn"
	"wisp/lib/domain-platform-events/consumer"
	"wisp/lib/domain-platform-events/log"
	"wisp/lib/domain-platform-notification/channel"
	"wisp/lib/domain-status/status"
	"wisp/lib/gateway/sqlite"
)

const (
	// EventsEvery is how often the events chore prunes.
	EventsEvery = time.Hour
	// EventsKeep is how long an agent's activity is kept (Decision 24).
	EventsKeep = 7 * 24 * time.Hour
)

// agentActivity are the event types the events chore prunes: an agent's
// activity. Every other event, a task's history, is kept for good.
var agentActivity = []string{status.Changed, turn.Started, turn.Ended, channel.Requested}

// Events is the events chore. It deletes the agent-activity events older
// than EventsKeep that every consumer wispd runs has passed, never the
// newest event (log.Prune), the hook inbox's ids older than
// turn.InboxKeep (turn.Forget), and the tool calls that ended, or timed
// out, more than turn.CallsKeep before (turn.ForgetCalls, F17).
type Events struct {
	Store *sqlite.Store
	Now   func() time.Time
	Logf  func(format string, args ...any)
	// Consumers are the names of the consumers wispd runs
	// (consumer.Dispatcher.Names). Only they hold pruning back: a consumer
	// renamed or dropped keeps its row and its old place, which mustn't
	// keep the log for good.
	Consumers []string
	once      once
}

// Pass runs the chore once.
func (e *Events) Pass(context.Context) {
	now := e.Now()
	pruned, err := e.prune(now)
	e.once.result(e.Logf, "pruning the events", err)
	forgot, err := turn.Forget(e.Store.DB, now.Add(-turn.InboxKeep))
	e.once.result(e.Logf, "pruning the hook inbox", err)
	calls, err := turn.ForgetCalls(e.Store.DB, now.Add(-turn.CallsKeep))
	e.once.result(e.Logf, "pruning the tool calls", err)
	if (pruned > 0 || forgot > 0 || calls > 0) && e.Logf != nil {
		e.Logf("pruned %d agent activity events, %d hook inbox ids and %d tool calls", pruned, forgot, calls)
	}
}

// Chore is the events chore at its start and every EventsEvery.
func (e *Events) Chore() Chore {
	return Chore{Name: "events", Every: EventsEvery, AtStart: true, Run: func(ctx context.Context) error { e.Pass(ctx); return nil }}
}

// prune deletes the activity every consumer has passed, as of now.
func (e *Events) prune(now time.Time) (int64, error) {
	upTo := int64(math.MaxInt64)
	passed, ok, err := consumer.Passed(e.Store.DB, e.Consumers)
	if err != nil {
		return 0, fmt.Errorf("read the consumers' places: %w", err)
	}
	if ok {
		upTo = passed
	}
	return log.Prune(e.Store.DB, agentActivity, now.Add(-EventsKeep), upTo)
}
