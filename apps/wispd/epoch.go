package wispd

import (
	"crypto/rand"
	"encoding/hex"
)

// newEpoch is a new epoch for the task watch: 16 hex characters from
// crypto/rand, made once each time wispd starts, so a watcher can tell
// one wispd's frames from the next's.
func newEpoch() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b) // crypto/rand.Read never fails
	return hex.EncodeToString(b)
}
