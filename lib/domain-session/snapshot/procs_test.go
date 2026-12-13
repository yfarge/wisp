package snapshot

import (
	"reflect"
	"testing"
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
