package snapshot

import (
	"reflect"
	"testing"
	"time"

	"wisp/lib/common/proc"
)

func TestParentsMapsEachPidToItsParent(t *testing.T) {
	got := Parents([]proc.Proc{{PID: 1, PPID: 0}, {PID: 42, PPID: 1}})
	if want := map[int]int{1: 0, 42: 1}; !reflect.DeepEqual(got, want) {
		t.Errorf("Parents = %v, want %v", got, want)
	}
}

// Records written before start times were zone-independent hold local
// time: they still match the agent that wrote them.
func TestAStartTimeInLocalTimeStillMatches(t *testing.T) {
	// Go reads TZ once, at start, so setting it here would change nothing:
	// set time.Local itself.
	loc, err := time.LoadLocation("America/Chicago")
	if err != nil {
		t.Fatal(err)
	}
	old := time.Local
	time.Local = loc
	t.Cleanup(func() { time.Local = old })
	if !SameStart("Mon Dec 7 10:13:28 2026", "Mon Dec 7 16:13:28 2026") {
		t.Error("a local-time record doesn't match its UTC start time")
	}
	if SameStart("Mon Dec 7 10:13:29 2026", "Mon Dec 7 16:13:28 2026") {
		t.Error("another process's start time matches")
	}
	if !SameStart("Mon Dec 7 16:13:28 2026", "Mon Dec 7 16:13:28 2026") {
		t.Error("the same UTC start time doesn't match")
	}
}
