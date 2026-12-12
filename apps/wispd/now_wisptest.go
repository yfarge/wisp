//go:build wisptest

package wispd

import (
	"os"
	"time"
)

// defaultNow is DefaultOptions' Now. In a test build, WISP_TEST_NOW (an
// RFC 3339 time) stops the clock there, so an end-to-end test of the reads
// gets the items it would assemble at that time.
func defaultNow() func() time.Time {
	if at, err := time.Parse(time.RFC3339, os.Getenv("WISP_TEST_NOW")); err == nil {
		return func() time.Time { return at }
	}
	return time.Now
}
