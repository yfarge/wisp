//go:build !wisptest

package wispd

import "time"

// failedStartWait is DefaultOptions' FailedStartWait.
func failedStartWait() time.Duration { return 30 * time.Second }
