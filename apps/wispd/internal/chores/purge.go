package chores

import (
	"context"
	"errors"
	"fmt"
	"time"

	"wisp/lib/domain-worktree/trash"
)

const (
	// PurgeEvery is how often the purge chore empties the trash.
	PurgeEvery = time.Hour
	// PurgeLimit is how long one purge may run: past it the chore stops
	// it (SIGTERM, then SIGKILL 2 s on, process.RunChild), so a purge
	// stuck on a hung disk doesn't hold back the next.
	PurgeLimit = time.Hour
	// PurgeStopWait is how long wispd, as it stops, waits for the purge
	// in flight: past RunChild's SIGKILL, 2 s after its SIGTERM, so a
	// _purge that ignores SIGTERM is killed before wispd exits.
	PurgeStopWait = 3 * time.Second
)

// Purge is the purge chore. It runs wisp _purge (trash.PurgeCommand), at
// background priority, as wispd's child, and waits for it, so one runs at
// a time and the deletion doesn't slow down what you're doing (7b.27's
// ruling M4, 7b-5 F10): at wispd's start, hourly, and when a remove, an
// add or a migrate that moved the old trash pokes it. It starts nothing
// while the trash is empty (trash.StartPurge). _purge reads config.toml
// itself, deletes only what is in the trash, and logs to purge.log; a
// purge cut short as wispd stops leaves the rest for the next.
type Purge struct {
	// Dirs are the trashes, as the config in force names them.
	Dirs func() []string
	// Command is the purge's command line (trash.PurgeCommand).
	Command func() []string
	// Start runs a command as wispd's child and waits for it, stopping it
	// once ctx ends (process.RunChild).
	Start func(ctx context.Context, argv []string) error
	// Limit is how long one purge may run; PurgeLimit when 0.
	Limit time.Duration
}

// Run runs the purge once, if the trash holds anything. A purge still
// running at its Limit is stopped, and Run says so; the next starts
// afresh.
func (p *Purge) Run(ctx context.Context) error {
	limit := p.Limit
	if limit <= 0 {
		limit = PurgeLimit
	}
	return trash.StartPurge(p.Dirs(), func() error {
		run, cancel := context.WithTimeout(ctx, limit)
		defer cancel()
		err := p.Start(run, p.Command())
		if err != nil && ctx.Err() == nil && errors.Is(run.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("_purge ran past its limit of %v; stopped it: %w", limit, err)
		}
		return err
	})
}

// Chore is the purge chore: at its start, every PurgeEvery, and poked;
// wispd's stop waits PurgeStopWait for it.
func (p *Purge) Chore() Chore {
	return Chore{Name: "purge", Every: PurgeEvery, AtStart: true, StopWait: PurgeStopWait, Run: p.Run}
}
