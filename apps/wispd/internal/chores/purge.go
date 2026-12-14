package chores

import (
	"context"
	"time"

	"wisp/lib/domain-worktree/trash"
)

// PurgeEvery is how often the purge chore empties the trash.
const PurgeEvery = time.Hour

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
	// Start runs a command as wispd's child and waits for it
	// (process.RunChild).
	Start func(ctx context.Context, argv []string) error
}

// Run runs the purge once, if the trash holds anything.
func (p *Purge) Run(ctx context.Context) error {
	return trash.StartPurge(p.Dirs(), func() error { return p.Start(ctx, p.Command()) })
}

// Chore is the purge chore: at its start, every PurgeEvery, and poked.
func (p *Purge) Chore() Chore {
	return Chore{Name: "purge", Every: PurgeEvery, AtStart: true, Run: p.Run}
}
