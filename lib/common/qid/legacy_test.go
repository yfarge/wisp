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

func TestFromLegacyRefusesABadEntity(t *testing.T) {
	at := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	for _, entity := range []string{"", "Task", "setup-run", "1task", "task:x", "_task"} {
		_, err := FromLegacy(entity, "k7wq2m3x", at)
		want := fmt.Sprintf("not an entity name: %q", entity)
		if err == nil || err.Error() != want {
			t.Errorf("FromLegacy(%q, k7wq2m3x) error = %v, want %q", entity, err, want)
		}
	}
	if _, err := FromLegacy("setup_run", "k7wq2m3x", at); err != nil {
		t.Errorf("FromLegacy(setup_run): %v", err)
	}
}

func TestFromLegacyRefusesATimeOutsideItsRange(t *testing.T) {
	last := time.UnixMilli(1<<48 - 1).UTC()
	for _, at := range []time.Time{
		time.Date(1969, 12, 31, 23, 59, 59, 999000000, time.UTC),
		last.Add(time.Millisecond),
		{},
	} {
		_, err := FromLegacy("task", "k7wq2m3x", at)
		want := fmt.Sprintf("time out of a qid's range: %s", at.UTC().Format(time.RFC3339Nano))
		if err == nil || err.Error() != want {
			t.Errorf("FromLegacy at %v error = %v, want %q", at, err, want)
		}
	}
	for _, at := range []time.Time{time.UnixMilli(0).UTC(), last} {
		if _, err := FromLegacy("task", "k7wq2m3x", at); err != nil {
			t.Errorf("FromLegacy at %v: %v", at, err)
		}
	}
}

// These are golden vectors. Migration 22 stores what FromSeq returns as
// each old event's id: never change them.
func TestFromSeqIsFixed(t *testing.T) {
	at := time.Date(2026, 12, 8, 10, 0, 0, 123456789, time.UTC)
	cases := []struct {
		seq  int64
		at   time.Time
		want string
	}{
		{1, at, "qid::event:01a25518-857b-7000-8000-000000000001"},
		{17, at, "qid::event:01a25518-857b-7000-8000-000000000011"},
		{1<<56 + 2, at, "qid::event:01a25518-857b-7000-8100-000000000002"},
		{-1, at, "qid::event:01a25518-857b-7003-bfff-ffffffffffff"},
		// A time a qid can't hold is the Unix epoch.
		{1, time.Time{}, "qid::event:00000000-0000-7000-8000-000000000001"},
		{1, time.UnixMilli(maxMillis).Add(time.Millisecond), "qid::event:00000000-0000-7000-8000-000000000001"},
		{2, time.Date(1969, 12, 31, 0, 0, 0, 0, time.UTC), "qid::event:00000000-0000-7000-8000-000000000002"},
	}
	for _, c := range cases {
		got := FromSeq[Event](c.seq, c.at)
		if string(got) != c.want {
			t.Errorf("FromSeq(%d, %v) = %q, want %q", c.seq, c.at, got, c.want)
		}
		if _, err := ParseOf[Event](string(got)); err != nil {
			t.Errorf("FromSeq(%d, %v) doesn't parse as an event id: %v", c.seq, c.at, err)
		}
	}
}

// Two events in one millisecond get different ids: the seq is in the
// random bits.
func TestFromSeqKeepsEventsOfOneMillisecondApart(t *testing.T) {
	at := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	seen := map[Of[Event]]int64{}
	for _, seq := range []int64{0, 1, 2, 1 << 40, 1<<40 + 1, 1 << 56, 1 << 62, 1<<63 - 1, -1} {
		id := FromSeq[Event](seq, at)
		if prev, ok := seen[id]; ok {
			t.Errorf("seq %d and %d both give %s", prev, seq, id)
		}
		seen[id] = seq
	}
}

// These are golden vectors. Migration 23 stores what FromEntitySeq returns
// as each old setup run's id: never change them.
func TestFromEntitySeqIsFixed(t *testing.T) {
	at := time.Date(2026, 12, 8, 10, 0, 0, 123456789, time.UTC)
	cases := []struct {
		entity string
		seq    int64
		at     time.Time
		want   string
	}{
		{"setup_run", 1, at, "qid::setup_run:01a25518-857b-7000-8000-000000000001"},
		{"setup_run", 17, at, "qid::setup_run:01a25518-857b-7000-8000-000000000011"},
		{"setup_run", 1<<56 + 2, at, "qid::setup_run:01a25518-857b-7000-8100-000000000002"},
		{"setup_run", -1, at, "qid::setup_run:01a25518-857b-7003-bfff-ffffffffffff"},
		{"setup_run", 1, time.Time{}, "qid::setup_run:00000000-0000-7000-8000-000000000001"},
		{"event", 17, at, "qid::event:01a25518-857b-7000-8000-000000000011"},
	}
	for _, c := range cases {
		got, err := FromEntitySeq(c.entity, c.seq, c.at)
		if err != nil || string(got) != c.want {
			t.Errorf("FromEntitySeq(%q, %d, %v) = %q, %v; want %q", c.entity, c.seq, c.at, got, err, c.want)
		}
	}
	// FromSeq is FromEntitySeq of its entity.
	if got, _ := FromEntitySeq("setup_run", 5, at); got != FromSeq[SetupRun](5, at).Qid() {
		t.Errorf("FromEntitySeq(setup_run) = %q, FromSeq[SetupRun] = %q", got, FromSeq[SetupRun](5, at))
	}
}

func TestFromEntitySeqRefusesABadEntity(t *testing.T) {
	for _, entity := range []string{"", "Setup_run", "setup-run", "1run"} {
		_, err := FromEntitySeq(entity, 1, time.Now())
		want := fmt.Sprintf("not an entity name: %q", entity)
		if err == nil || err.Error() != want {
			t.Errorf("FromEntitySeq(%q) error = %v, want %q", entity, err, want)
		}
	}
}
