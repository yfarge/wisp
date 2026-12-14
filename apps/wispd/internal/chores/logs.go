package chores

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"
)

const (
	// LogsEvery is how often the log chore looks at wispd.log.
	LogsEvery = 24 * time.Hour
	// LogMax is the size past which the log chore rotates it.
	LogMax = 10 << 20
)

// Logs is the log chore: at wispd's start and daily, a wispd.log past
// LogMax is copied to wispd.log.1, in place of the one before, and
// truncated, and the rotation is logged in the new log. launchd opened it
// to append wispd's output, so its file stays the one launchd writes to;
// what wispd logs between the copy and the truncation is lost. The copy
// is written beside it and renamed into place, so a rotation cut short
// leaves the log whole, for the next.
type Logs struct {
	Path string // wispd.log
	Max  int64  // LogMax when 0
	Logf func(format string, args ...any)
}

// Run rotates the log once, if it is past Max.
func (l *Logs) Run(context.Context) error {
	limit := l.Max
	if limit <= 0 {
		limit = LogMax
	}
	fi, err := os.Stat(l.Path)
	if errors.Is(err, os.ErrNotExist) || (err == nil && fi.Size() <= limit) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := copyFile(l.Path, l.Path+".1"); err != nil {
		return fmt.Errorf("copy %s: %w", l.Path, err)
	}
	if err := os.Truncate(l.Path, 0); err != nil {
		return fmt.Errorf("truncate %s: %w", l.Path, err)
	}
	if l.Logf != nil {
		l.Logf("rotated %s to %s.1", l.Path, l.Path)
	}
	return nil
}

// Chore is the log chore: at its start and every LogsEvery.
func (l *Logs) Chore() Chore {
	return Chore{Name: "logs", Every: LogsEvery, AtStart: true, Run: l.Run}
}

// copyFile copies from to to, through to.tmp renamed into place.
func copyFile(from, to string) (err error) {
	src, err := os.Open(from)
	if err != nil {
		return err
	}
	defer src.Close()
	tmp := to + ".tmp"
	dst, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(tmp) // the copy failed; the error is err
		}
	}()
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close() // the copy's error is the one returned
		return err
	}
	if err := dst.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, to)
}
