package qid

import (
	"fmt"
	"testing"
	"time"
)

func TestNewDisplayIDIsShortAndUnique(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 1000; i++ {
		id := NewDisplayID()
		if len(id) != 8 {
			t.Fatalf("NewDisplayID() = %q, want 8 characters", id)
		}
		if seen[id] {
			t.Fatalf("NewDisplayID() repeated %q", id)
		}
		seen[id] = true
	}
}

const goldenTask = "qid::task:01a25518-857b-77ed-8d33-7757ed0d3377"

func TestParseAcceptsOneSpelling(t *testing.T) {
	q, err := Parse(goldenTask)
	if err != nil || string(q) != goldenTask {
		t.Fatalf("Parse(%q) = %q, %v; want it accepted", goldenTask, q, err)
	}
	if q.Entity() != "task" {
		t.Errorf("Entity() = %q, want task", q.Entity())
	}
	bad := []string{
		"qid::task:01A25518-857B-77ED-8D33-7757ED0D3377",
		"qid:x:task:01a25518-857b-77ed-8d33-7757ed0d3377",
		"qid::Task:01a25518-857b-77ed-8d33-7757ed0d3377",
		"qid::setup-run:01a25518-857b-77ed-8d33-7757ed0d3377",
		"qid::task:01a25518-857b-47ed-8d33-7757ed0d3377",
		"qid::task:01a25518857b77ed8d337757ed0d3377",
		"urn:uuid:01a25518-857b-77ed-8d33-7757ed0d3377",
		goldenTask + " ",
		"",
	}
	for _, s := range bad {
		_, err := Parse(s)
		want := fmt.Sprintf("not a qid: %q", s)
		if err == nil || err.Error() != want {
			t.Errorf("Parse(%q) error = %v, want %q", s, err, want)
		}
	}
}

func TestNewOfIsAUUIDv7OfThatTime(t *testing.T) {
	at := time.Date(2026, 12, 8, 10, 0, 0, 123456789, time.UTC)
	id := NewOf[Task](at)
	if _, err := ParseOf[Task](string(id)); err != nil {
		t.Fatalf("ParseOf(%q): %v", id, err)
	}
	q := id.Qid()
	if want := time.Date(2026, 12, 8, 10, 0, 0, 123000000, time.UTC); !q.Time().Equal(want) {
		t.Errorf("Time() = %v, want %v", q.Time(), want)
	}
	if v := q.UUID().Version(); v != 7 {
		t.Errorf("version = %d, want 7", v)
	}
	if q.Entity() != "task" {
		t.Errorf("Entity() = %q, want task", q.Entity())
	}
	if other := NewOf[Task](at); other == id {
		t.Errorf("two NewOf calls gave %q", id)
	}
	if n := len(id.DisplayID()); n != 8 {
		t.Errorf("DisplayID() has %d characters, want 8", n)
	}
}

func TestParseOfKeepsEntitiesApart(t *testing.T) {
	s := "qid::agent:01a2554f-7380-7fff-bfff-ffffffffffff"
	_, err := ParseOf[Task](s)
	want := `not a task id: "` + s + `"`
	if err == nil || err.Error() != want {
		t.Errorf("error = %v, want %q", err, want)
	}
	if _, err := ParseOf[Agent](s); err != nil {
		t.Errorf("ParseOf[Agent]: %v", err)
	}
}

func TestDisplayIDIsTheLastFiveBytes(t *testing.T) {
	if got := Qid("qid::pane:0193a1b2-c3d4-7e5f-8a6b-7c8d9e0f1a2b").DisplayID(); got != "rwpa6grl" {
		t.Errorf("DisplayID() = %q, want rwpa6grl", got)
	}
	if got := Qid("junk").DisplayID(); got != "" {
		t.Errorf("DisplayID() of junk = %q, want empty", got)
	}
}

// A time a UUIDv7 can't hold, such as the zero time an import may pass,
// gives a qid of now rather than one whose milliseconds wrapped.
func TestNewOfUsesNowForATimeOutsideItsRange(t *testing.T) {
	for _, at := range []time.Time{{}, time.UnixMilli(maxMillis + 1)} {
		before := time.Now().Truncate(time.Millisecond)
		got := NewOf[Task](at).Qid().Time()
		after := time.Now()
		if got.Before(before) || got.After(after) {
			t.Errorf("NewOf(%v).Time() = %v, want now, between %v and %v", at, got, before, after)
		}
	}
}

func TestStringsAndOfAllConvertEveryIDAndKeepNilEmpty(t *testing.T) {
	a := NewOf[Worktree](time.Now())
	b := NewOf[Worktree](time.Now())
	got := Strings([]Of[Worktree]{a, b})
	if len(got) != 2 || got[0] != string(a) || got[1] != string(b) {
		t.Errorf("Strings = %v, want [%s %s]", got, a, b)
	}
	back := OfAll[Worktree](got)
	if len(back) != 2 || back[0] != a || back[1] != b {
		t.Errorf("OfAll(Strings(ids)) = %v, want [%s %s]", back, a, b)
	}
	if got := Strings[Worktree](nil); got == nil || len(got) != 0 {
		t.Errorf("Strings(nil) = %#v, want an empty non-nil slice", got)
	}
	if got := OfAll[Worktree](nil); got == nil || len(got) != 0 {
		t.Errorf("OfAll(nil) = %#v, want an empty non-nil slice", got)
	}
}

// Every display id DisplayID and NewDisplayID make has IsDisplayID's
// form, and a qid, a short id or another alphabet's doesn't.
func TestIsDisplayIDTakesWhatTheyMake(t *testing.T) {
	for i := 0; i < 200; i++ {
		q := NewOf[Task](time.Now())
		for _, id := range []string{q.DisplayID(), NewDisplayID()} {
			if !IsDisplayID(id) {
				t.Fatalf("IsDisplayID(%q) = false", id)
			}
		}
	}
	for _, s := range []string{"", "abcdefg", "abcdefgh2", "ABCDEFGH", "abcdefg1", "abcdefg8", string(NewOf[Task](time.Now()))} {
		if IsDisplayID(s) {
			t.Errorf("IsDisplayID(%q) = true", s)
		}
	}
}
