package snapshot

import (
	"os"
	"reflect"
	"testing"
	"time"
)

func TestParseProcsReadsPsLines(t *testing.T) {
	got, err := ParseProcs([]byte("  1     0 Ss   /sbin/launchd\n 42     1 S+   node /usr/local/bin/claude --model opus\n short\n"))
	want := []Proc{
		{PID: 1, PPID: 0, Stat: "Ss", Args: "/sbin/launchd"},
		{PID: 42, PPID: 1, Stat: "S+", Args: "node /usr/local/bin/claude --model opus"},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("ParseProcs = %+v, %v; want %+v", got, err, want)
	}
}

func TestParseProcsFailsWhenPsListsNone(t *testing.T) {
	if got, err := ParseProcs(nil); err == nil {
		t.Errorf("ParseProcs of an empty listing = %+v, want an error", got)
	}
}

func TestParentsMapsEachPidToItsParent(t *testing.T) {
	got := Parents([]Proc{{PID: 1, PPID: 0}, {PID: 42, PPID: 1}})
	if want := map[int]int{1: 0, 42: 1}; !reflect.DeepEqual(got, want) {
		t.Errorf("Parents = %v, want %v", got, want)
	}
}

// ps prints start times in the local time zone: a recorded agent mustn't
// look like a different process after the Mac changes zone.
func TestStartTimesDontDependOnTheTimeZone(t *testing.T) {
	pid := os.Getpid()
	t.Setenv("TZ", "America/Chicago")
	chicago := StartTimes([]int{pid})[pid]
	t.Setenv("TZ", "Asia/Tokyo")
	tokyo := StartTimes([]int{pid})[pid]
	if chicago == "" || chicago != tokyo {
		t.Errorf("start time %q in Chicago, %q in Tokyo", chicago, tokyo)
	}
}

// ps formats start times by the locale too, and a hook and the check can
// run with different ones.
func TestStartTimesDontDependOnTheLocale(t *testing.T) {
	pid := os.Getpid()
	t.Setenv("LC_ALL", "en_US.UTF-8")
	us := StartTimes([]int{pid})[pid]
	t.Setenv("LC_ALL", "de_DE.UTF-8")
	de := StartTimes([]int{pid})[pid]
	if us == "" || us != de {
		t.Errorf("start time %q in en_US, %q in de_DE", us, de)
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
