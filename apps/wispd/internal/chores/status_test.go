package chores

import (
	"context"
	"errors"
	"testing"
	"time"

	"wisp/lib/domain-session/snapshot"
	"wisp/lib/domain-status/report"
	"wisp/lib/gateway/claude"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

// ticking is a clock that moves a second each time it is read.
type ticking struct{ n int }

func (c *ticking) now() time.Time {
	c.n++
	return t0.Add(time.Duration(c.n) * time.Second)
}

// statusChore is a status chore over f's store whose reads are fakes:
// tmux lists no panes unless panesErr, `claude agents` answers at once,
// and the check and the capture are recorded.
type statusChore struct {
	*Status
	clock    *ticking
	listedAt time.Time // the clock when `claude agents` ran
	panesErr error
	checks   []report.Check
	captures int
	wakes    int
}

func newStatusChore(f *fixture) *statusChore {
	c := &statusChore{clock: &ticking{}}
	c.Status = &Status{
		Store: f.st, Now: c.clock.now, Logf: f.logf,
		ListPanes:    func() ([]tmux.Pane, error) { return nil, c.panesErr },
		ReadPane:     func(string) (tmux.Pane, error) { return tmux.Pane{}, errors.New("no pane") },
		SetPaneTag:   func(string, string) error { return nil },
		ClaimPaneTag: func(_, id string) (string, error) { return id, nil },
		SetIcon:      func(string, string) error { return nil },
		Focused:      func() map[string]bool { return nil },
		ListAgents: func(context.Context) ([]claude.Agent, error) {
			c.listedAt = c.clock.now()
			return nil, nil
		},
		Procs:      func() ([]snapshot.Proc, error) { return nil, nil },
		StartTimes: func([]int) map[int]string { return map[int]string{} },
		Capture:    func(*sqlite.Store, []snapshot.Proc) { c.captures++ },
		Wake:       func() { c.wakes++ },
	}
	c.runCheck = func(_ *sqlite.Store, ch report.Check, _ time.Time) { c.checks = append(c.checks, ch) }
	return c
}

// A pass runs the check as of before Claude was listed, with what tags
// an untagged pane, then the capture, then wakes the consumers.
func TestAStatusPassChecksAsOfTheListing(t *testing.T) {
	f := newFixture(t)
	c := newStatusChore(f)
	c.Pass(context.Background())
	if len(c.checks) != 1 || c.captures != 1 || c.wakes != 1 {
		t.Fatalf("checks %d, captures %d, wakes %d; want one each", len(c.checks), c.captures, c.wakes)
	}
	ch := c.checks[0]
	if ch.ReadAt.IsZero() || !ch.ReadAt.Before(c.listedAt) {
		t.Errorf("ReadAt = %v, want before the listing, %v", ch.ReadAt, c.listedAt)
	}
	if !ch.AgentsOK || ch.Tag == nil || ch.SetIcon == nil {
		t.Errorf("check = %+v, want AgentsOK and Tag and SetIcon set", ch)
	}
}

// When tmux can't list the panes, the check doesn't run (every pane
// would look gone, and its agent end), but the capture does, and the
// consumers are woken. The lasting error is logged once.
func TestAStatusPassWhoseTmuxFailsSkipsTheCheckOnly(t *testing.T) {
	f := newFixture(t)
	c := newStatusChore(f)
	c.panesErr = errors.New("tmux: no server")
	c.Pass(context.Background())
	c.Pass(context.Background())
	if len(c.checks) != 0 || c.captures != 2 || c.wakes != 2 {
		t.Errorf("checks %d, captures %d, wakes %d; want 0, 2, 2", len(c.checks), c.captures, c.wakes)
	}
	if n := f.logged("tmux: no server"); n != 1 {
		t.Errorf("the failure was logged %d times, want once", n)
	}
	c.panesErr = nil
	c.Pass(context.Background())
	if len(c.checks) != 1 {
		t.Errorf("after tmux came back: %d checks, want 1", len(c.checks))
	}
}
