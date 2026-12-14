package chores

import (
	"context"
	"time"

	"wisp/lib/gateway/sqlite"
)

// BackupEvery is how often the backup chore looks for the day's backup.
const BackupEvery = time.Hour

// Backup is the backup chore: at wispd's start and hourly it takes the
// day's backup, backups/wisp-<date>.db, unless it is there already, and
// keeps the newest seven (sqlite.Store.Backup). The copy is written to a
// file of its own, linked into place once whole, so a backup cut short as
// wispd stops is never one of them; the backups taken before a migration
// are kept for good. It was every command's, as each opened the store.
type Backup struct {
	Store *sqlite.Store
	Now   func() time.Time
	Logf  func(format string, args ...any)
}

// Run takes the day's backup, if it isn't there.
func (b *Backup) Run(context.Context) error {
	path, err := b.Store.Backup(b.Now())
	if path != "" && b.Logf != nil {
		b.Logf("took the daily backup %s", path)
	}
	return err
}

// Chore is the backup chore: at its start and every BackupEvery.
func (b *Backup) Chore() Chore {
	return Chore{Name: "backup", Every: BackupEvery, AtStart: true, Run: b.Run}
}
