package proc

import (
	"reflect"
	"testing"
)

func TestParseProcsAndStartTimes(t *testing.T) {
	t.Run("ps lines", func(t *testing.T) {
		got, err := Parse([]byte("  1     0 Ss   /sbin/launchd\n 42     1 S+   node /usr/local/bin/claude --model opus\n short\n"))
		want := []Proc{
			{PID: 1, PPID: 0, Stat: "Ss", Args: "/sbin/launchd"},
			{PID: 42, PPID: 1, Stat: "S+", Args: "node /usr/local/bin/claude --model opus"},
		}
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("Parse = %+v, %v; want %+v", got, err, want)
		}
	})
	t.Run("ps lists none", func(t *testing.T) {
		if got, err := Parse(nil); err == nil {
			t.Errorf("Parse of an empty listing = %+v, want an error", got)
		}
	})
	t.Run("start times", func(t *testing.T) {
		got := ParseStartTimes([]byte("  42 Mon Dec  7 16:13:28 2026\n 7 Tue Dec  8 09:00:01 2026\n 99\n"))
		want := map[int]string{42: "Mon Dec 7 16:13:28 2026", 7: "Tue Dec 8 09:00:01 2026"}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("ParseStartTimes = %v, want %v", got, want)
		}
	})
	t.Run("no start times", func(t *testing.T) {
		if got := ParseStartTimes(nil); got == nil || len(got) != 0 {
			t.Errorf("ParseStartTimes of nothing = %#v, want an empty map", got)
		}
	})
}
