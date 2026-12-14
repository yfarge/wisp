package chores

import (
	"context"
	"time"

	"wisp/lib/domain-platform-workflow/run"
	"wisp/lib/gateway/sqlite"
)

// SweepEvery is how often the sweep chore deletes old runs.
const SweepEvery = time.Hour

// Sweep is the sweep chore: at wispd's start and hourly it deletes the
// runs that ended more than 30 days before, with their activities and
// locks (run.Sweep), which a run's end did before. A run with no end,
// however old, stays; so do their events.
type Sweep struct {
	Store *sqlite.Store
	Now   func() time.Time
	Logf  func(format string, args ...any)
}

// Run sweeps once.
func (s *Sweep) Run(context.Context) error {
	n, err := run.Sweep(s.Store.DB, s.Now())
	if n > 0 && s.Logf != nil {
		s.Logf("swept %d runs that ended over 30 days ago", n)
	}
	return err
}

// Chore is the sweep chore: at its start and every SweepEvery.
func (s *Sweep) Chore() Chore {
	return Chore{Name: "sweep", Every: SweepEvery, AtStart: true, Run: s.Run}
}
