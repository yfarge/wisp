package command

import (
	"strings"
	"testing"
	"time"

	"wisp/lib/domain-setup/ports"
	setupruns "wisp/lib/domain-setup/runs"
)

// wisp info says what the picker says of a setup: one that died with tmux
// isn't "running" days later, and a start time carries its date.
func TestInfoSaysWhereSetupStands(t *testing.T) {
	started := time.Date(2026, 12, 1, 10, 3, 1, 0, time.Local)
	ended := started.Add(90 * time.Second)
	exit := 3
	unfinished := &setupruns.Run{StartedAt: started}
	failed := &setupruns.Run{StartedAt: started, FinishedAt: &ended, ExitCode: &exit}
	cases := []struct {
		state setupruns.State
		run   *setupruns.Run
		want  string
	}{
		{setupruns.Running, unfinished, "running since Dec 1 10:03:01"},
		{setupruns.Died, unfinished, "ended without finishing (started Dec 1 10:03:01)"},
		{setupruns.Failed, failed, "failed (exit 3) after 1m30s, Dec 1 10:04"},
	}
	for _, c := range cases {
		if got := setupLine(c.state, c.run); !strings.HasPrefix(got, c.want) {
			t.Errorf("%v: %q, want %q", c.state, got, c.want)
		}
	}
}

func TestNumberLineShowsThePortBlock(t *testing.T) {
	cases := map[int]string{0: "none yet (given at first setup)", 1: "1, ports 20010–20019", 4: "4, ports 20040–20049"}
	for n, want := range cases {
		if got := numberLine(n); got != want {
			t.Errorf("numberLine(%d) = %q, want %q", n, got, want)
		}
	}
}

// A task whose setup never ran has no number: ports says 0, info says so
// and its sessions get no WISP_NUMBER.
func TestATaskWhoseSetupNeverRanHasNoNumber(t *testing.T) {
	st := openTestStore(t)
	w := addTaskWorktree(t, st, "backend", "ENG-1")

	n, err := ports.Number(st.DB, w.TaskID.Qid())
	if err != nil || n != 0 {
		t.Fatalf("ports.Number = %d, %v; want 0", n, err)
	}
	if got := numberLine(n); got != "none yet (given at first setup)" {
		t.Errorf("numberLine = %q", got)
	}
	if env := sessionEnv(n); env != nil {
		t.Errorf("sessionEnv = %v, want no WISP_NUMBER", env)
	}
}
