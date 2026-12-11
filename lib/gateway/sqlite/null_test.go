package sqlite

import (
	"database/sql"
	"testing"
	"time"
)

func TestNullTextAndTextRoundTrip(t *testing.T) {
	if got := NullText(""); got != (sql.NullString{}) {
		t.Errorf("NullText(\"\") = %+v, want NULL", got)
	}
	if got := NullText("x"); got != (sql.NullString{String: "x", Valid: true}) {
		t.Errorf("NullText(\"x\") = %+v, want valid x", got)
	}
	for _, s := range []string{"", "x"} {
		if got := Text(NullText(s)); got != s {
			t.Errorf("Text(NullText(%q)) = %q", s, got)
		}
	}
	if got := Text(sql.NullString{String: "ignored"}); got != "" {
		t.Errorf("Text of a NULL = %q, want empty", got)
	}
}

func TestNullTimeAndTimeRoundTrip(t *testing.T) {
	at := time.Date(2026, 3, 13, 9, 30, 0, 123456789, time.UTC)
	if got := Time(NullTime(at)); !got.Equal(at) {
		t.Errorf("Time(NullTime(at)) = %v, want %v", got, at)
	}
	if got := NullTime(time.Time{}); got.Valid {
		t.Errorf("NullTime(zero) = %+v, want NULL", got)
	}
	for _, in := range []sql.NullString{{}, {Valid: true}, {String: "yesterday", Valid: true}} {
		if got := Time(in); !got.IsZero() {
			t.Errorf("Time(%+v) = %v, want the zero time", in, got)
		}
	}
}

func TestValueIsAlwaysValid(t *testing.T) {
	for _, s := range []string{"", "x"} {
		if got := Value(s); got != (sql.NullString{String: s, Valid: true}) {
			t.Errorf("Value(%q) = %+v, want valid %q", s, got, s)
		}
		if got := Text(Value(s)); got != s {
			t.Errorf("Text(Value(%q)) = %q", s, got)
		}
	}
}

func TestParseTimeReadsStamp(t *testing.T) {
	at := time.Date(2026, 3, 13, 9, 30, 0, 123456789, time.UTC)
	if got, err := ParseTime(Stamp(at)); err != nil || !got.Equal(at) {
		t.Errorf("ParseTime(Stamp(at)) = %v, %v; want %v", got, err, at)
	}
	if _, err := ParseTime("yesterday"); err == nil {
		t.Error("ParseTime(\"yesterday\") succeeded, want an error")
	}
}
