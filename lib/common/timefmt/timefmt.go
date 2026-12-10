// Package timefmt is how wisp writes times as text: RFC 3339 in UTC with all
// nine digits of the fraction, so stored times sort as text.
package timefmt

import "time"

// Format is RFC 3339 in UTC with all nine digits of the fraction, so
// stored times sort as text. It parses with time.RFC3339Nano.
const Format = "2006-01-02T15:04:05.000000000Z07:00"

// Stamp is how a time is stored in the database.
func Stamp(t time.Time) string { return t.UTC().Format(Format) }
