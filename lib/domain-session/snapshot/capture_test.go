package snapshot

import (
	"fmt"
	"os"
	"testing"
)

// CaptureNow reads the process table itself and captures: with no tmux
// server running, the last snapshot stands, and the session isn't marked
// stopped. It asks tmux on a label where no server runs, never yours.
func TestCaptureNowWithNoServerLeavesTheLastSnapshot(t *testing.T) {
	t.Setenv("WISP_TMUX_SOCKET", fmt.Sprintf("wisp-no-server-%d", os.Getpid()))
	st, id := setup(t)
	saved := Snapshot{Server: "100", Windows: []Window{{Name: "agent", Panes: []Pane{{Dir: "/"}}}}}
	if _, err := Save(st, id, saved); err != nil {
		t.Fatal(err)
	}
	var logged []string
	Capturer{Logf: func(f string, a ...any) { logged = append(logged, fmt.Sprintf(f, a...)) }}.CaptureNow(st)
	got, err := Get(st, id)
	if err != nil || got == nil || got.Server != "100" {
		t.Errorf("after CaptureNow with no server the snapshot is %+v, %v; want it as saved", got, err)
	}
	if stopped(t, st, id) {
		t.Error("CaptureNow with no server marked the session stopped")
	}
	if len(logged) != 0 {
		t.Errorf("CaptureNow logged %q, want nothing", logged)
	}
}
