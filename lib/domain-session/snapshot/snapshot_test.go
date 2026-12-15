package snapshot

import (
	"testing"
	"time"

	"wisp/lib/common/proc"
	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
)

func TestForegroundCommand(t *testing.T) {
	procs := []proc.Proc{
		{PID: 10, PPID: 1, Stat: "Ss", Args: "-zsh"},
		{PID: 11, PPID: 10, Stat: "S+", Args: "nvim ."},
		{PID: 20, PPID: 1, Stat: "Ss+", Args: "-zsh"},
		{PID: 30, PPID: 1, Stat: "Ss", Args: "-zsh"},
		{PID: 31, PPID: 30, Stat: "S", Args: "sleep 100"}, // background job
		{PID: 32, PPID: 30, Stat: "S+", Args: "pnpm dev"},
		{PID: 33, PPID: 32, Stat: "S+", Args: "node server.js"},
	}
	for pid, want := range map[int]string{10: "nvim .", 20: "", 30: "pnpm dev", 99: ""} {
		if got := ForegroundCommand(pid, procs); got != want {
			t.Errorf("ForegroundCommand(%d) = %q, want %q", pid, got, want)
		}
	}
}

func TestSnapshotsEqualIgnoringWhenTaken(t *testing.T) {
	a := Snapshot{Server: "1", Windows: []Window{{Name: "w", Layout: "l", Panes: []Pane{{ID: qidtest.ID[qid.Pane](1), Dir: "/d"}}}}, Activity: time.Unix(1, 0)}
	b := a
	b.Activity = time.Unix(2, 0)
	if !a.Same(b) {
		t.Error("snapshots differing only in activity aren't the same")
	}
	b.Windows = []Window{{Name: "w2", Layout: "l", Panes: []Pane{{ID: qidtest.ID[qid.Pane](1), Dir: "/d"}}}}
	if a.Same(b) {
		t.Error("a renamed window went unnoticed")
	}
}

func TestLayoutSizeReadsBothLayoutFormats(t *testing.T) {
	cases := map[string][2]int{
		"b25d,200x60,0,0,1":                                      {200, 60},
		"5a1c,120x40,0,0{60x40,0,0,1,59x40,61,0,2}":              {120, 40},
		`{"V":2,"L":{"t":"h","w":80,"h":24,"x":0,"y":0,"c":[]}}`: {80, 24},
		"":        {0, 0},
		"garbage": {0, 0},
	}
	for layout, want := range cases {
		if w, h := LayoutSize(layout); w != want[0] || h != want[1] {
			t.Errorf("LayoutSize(%q) = %d, %d; want %d, %d", layout, w, h, want[0], want[1])
		}
	}
}
