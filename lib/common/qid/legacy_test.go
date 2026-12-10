package qid

import (
	"fmt"
	"testing"
	"time"
)

// These are golden vectors. Migration 16 depends on them: never change them.
func TestFromLegacyIsFixed(t *testing.T) {
	at := time.Date(2026, 12, 8, 10, 0, 0, 123456789, time.UTC)
	cases := []struct {
		entity, id string
		at         time.Time
		want       string
	}{
		{"task", "k7wq2m3x", at, "qid::task:01a25518-857b-77ed-8d33-7757ed0d3377"},
		{"task", "aaaaaaaa", at, "qid::task:01a25518-857b-7000-8000-000000000000"},
		{"task", "77777777", at, "qid::task:01a25518-857b-7fff-bfff-ffffffffffff"},
		{"task", "k7wq2m3x", time.Date(2026, 12, 8, 10, 0, 0, 123999999, time.UTC), "qid::task:01a25518-857b-77ed-8d33-7757ed0d3377"},
		{"agent", "77777777", time.Date(2026, 12, 8, 11, 0, 0, 0, time.UTC), "qid::agent:01a2554f-7380-7fff-bfff-ffffffffffff"},
		{"pane", "bbbbbbbb", time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC), "qid::pane:01a254e1-9680-7842-9084-210842108421"},
	}
	for _, c := range cases {
		got, err := FromLegacy(c.entity, c.id, c.at)
		if err != nil || string(got) != c.want {
			t.Errorf("FromLegacy(%q, %q, %v) = %q, %v; want %q", c.entity, c.id, c.at, got, err, c.want)
			continue
		}
		if d := got.DisplayID(); d != c.id {
			t.Errorf("%q.DisplayID() = %q, want %q", got, d, c.id)
		}
	}
}

func TestFromLegacyRefusesWhatIsNotAnID(t *testing.T) {
	at := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	for _, id := range []string{"K7WQ2M3X", "k7wq2m3", "k7wq2m31", "", "qid::pane:01a254e1-9680-7842-9084-210842108421"} {
		_, err := FromLegacy("task", id, at)
		want := fmt.Sprintf("not a display id or task qid: %q", id)
		if err == nil || err.Error() != want {
			t.Errorf("FromLegacy(task, %q) error = %v, want %q", id, err, want)
		}
	}
}

func TestFromLegacyKeepsAQidOfThatEntity(t *testing.T) {
	got, err := FromLegacy("task", goldenTask, time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil || string(got) != goldenTask {
		t.Errorf("FromLegacy = %q, %v; want %q", got, err, goldenTask)
	}
}
