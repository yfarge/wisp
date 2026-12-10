package timefmt

import (
	"testing"
	"time"
)

func TestStampsSortAsText(t *testing.T) {
	base := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	a := Stamp(base.Add(100 * time.Millisecond)) // .1 would print as ".1Z" in RFC3339Nano
	b := Stamp(base.Add(120 * time.Millisecond))
	if a >= b {
		t.Errorf("%s should sort before %s", a, b)
	}
	got, err := time.Parse(time.RFC3339Nano, a)
	if err != nil || !got.Equal(base.Add(100*time.Millisecond)) {
		t.Errorf("Stamp doesn't parse back: %v, %v", got, err)
	}
}
