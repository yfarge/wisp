package sqlite

import (
	"database/sql"
	"time"
)

// NullText is s as a nullable column: NULL when s is empty.
func NullText(s string) sql.NullString {
	return sql.NullString{String: s, Valid: s != ""}
}

// Value is s as a nullable column that is never NULL: an empty s is the
// text ”, not NULL. Use it where "" is a value (or a filter that matches
// nothing); use NullText where "" means no value.
func Value(s string) sql.NullString {
	return sql.NullString{String: s, Valid: true}
}

// Text is a nullable column as a string: empty for NULL.
func Text(n sql.NullString) string {
	if !n.Valid {
		return ""
	}
	return n.String
}

// NullTime is t as a nullable column in Stamp's format: NULL for the zero
// time.
func NullTime(t time.Time) sql.NullString {
	if t.IsZero() {
		return sql.NullString{}
	}
	return NullText(Stamp(t))
}

// ParseTime reads a time column written by Stamp, the way to read a NOT NULL
// one. Time reads a nullable one.
func ParseTime(s string) (time.Time, error) {
	return time.Parse(time.RFC3339Nano, s)
}

// Time reads a nullable time column. NULL, empty text and text that isn't a
// time all read as the zero time.
func Time(n sql.NullString) time.Time {
	t, err := ParseTime(Text(n))
	if err != nil {
		return time.Time{}
	}
	return t
}
