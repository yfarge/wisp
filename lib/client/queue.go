package client

import (
	"context"
	"time"

	"wisp/lib/wire"
)

// ReadQueue reads wispd's queue within budget, for jump and the status
// line. On a miss (Missed) it kicks launchd (KickQuietly), so wispd starts
// for the next read.
func (p Paths) ReadQueue(budget time.Duration) (wire.Queue, error) {
	q, err := New(p.Socket, WithKind("cli")).Queue(context.Background(), budget)
	if Missed(err) {
		KickQuietly(p, KickDetached, time.Now())
	}
	return q, err
}
