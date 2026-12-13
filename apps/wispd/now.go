//go:build !wisptest

package wispd

import "time"

// defaultNow is DefaultOptions' Now: the clock.
func defaultNow() func() time.Time { return time.Now }
