package chores

import (
	"context"
	"time"

	"wisp/lib/domain-status/status"
	"wisp/lib/gateway/sqlite"
)

// HistoryEvery is how often the history chore prunes the status history.
const HistoryEvery = time.Hour

// History is the history chore: at wispd's start and hourly it deletes
// the status history older than status.Retention, seven days
// (status.PruneEvents), which the 5 s check did before.
type History struct {
	Store *sqlite.Store
	Now   func() time.Time
}

// Run prunes the history once.
func (h *History) Run(context.Context) error { return status.PruneEvents(h.Store, h.Now()) }

// Chore is the history chore: at its start and every HistoryEvery.
func (h *History) Chore() Chore {
	return Chore{Name: "history", Every: HistoryEvery, AtStart: true, Run: h.Run}
}
