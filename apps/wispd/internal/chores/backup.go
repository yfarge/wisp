package chores

import (
	"context"
	"time"

	"wisp/lib/gateway/sqlite"
)

// BackupEvery is how often the backup chore looks for the day's backup.
const BackupEvery = time.Hour

// BackupStopWait is how long wispd, as it stops, waits for the backup in
// flight: VACUUM INTO takes no context, and copies the whole database.
// One cut short leaves its temp file, which a later backup removes.
const BackupStopWait = 10 * time.Second

// Backup is the backup chore: at wispd's start and hourly it takes the
// day's backup, backups/wisp-<date>.db, unless it is there already, and
// keeps the newest seven (sqlite.Store.Backup). The copy is written to a
// file of its own, linked into place once whole, so a backup cut short as
// wispd stops is never one of them, and a later backup removes the file
// it left; the backups taken before a migration are kept for good. It was every command's, as each opened the store.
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

// Chore is the backup chore: at its start and every BackupEvery; wispd's
// stop waits BackupStopWait for it.
func (b *Backup) Chore() Chore {
	return Chore{Name: "backup", Every: BackupEvery, AtStart: true, StopWait: BackupStopWait, Run: b.Run}
}
