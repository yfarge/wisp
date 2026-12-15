package chores

import (
	"context"
	"errors"
	"strings"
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
		ListPanes:    func(context.Context) ([]tmux.Pane, error) { return nil, c.panesErr },
		ReadPane:     func(string) (tmux.Pane, error) { return tmux.Pane{}, errors.New("no pane") },
		SetPaneTag:   func(context.Context, string, string) error { return nil },
		ClaimPaneTag: func(_ context.Context, _, id string) (string, error) { return id, nil },
		SetIcon:      func(context.Context, string, string) error { return nil },
		Focused:      func(context.Context) map[string]bool { return nil },
		ListAgents: func(context.Context) ([]claude.Agent, error) {
			c.listedAt = c.clock.now()
			return nil, nil
		},
		Procs:      func(context.Context) ([]snapshot.Proc, error) { return nil, nil },
		StartTimes: func(context.Context, []int) map[int]string { return map[int]string{} },
		Capture:    func(context.Context, *sqlite.Store, []snapshot.Proc) { c.captures++ },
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
// consumers are woken. The lasting error is logged once for each of the
// pass's two listings.
func TestAStatusPassWhoseTmuxFailsSkipsTheCheckOnly(t *testing.T) {
	f := newFixture(t)
	c := newStatusChore(f)
	c.panesErr = errors.New("tmux: no server")
	c.Pass(context.Background())
	c.Pass(context.Background())
	if len(c.checks) != 0 || c.captures != 2 || c.wakes != 2 {
		t.Errorf("checks %d, captures %d, wakes %d; want 0, 2, 2", len(c.checks), c.captures, c.wakes)
	}
	for _, step := range []string{"listing the panes for the check", "listing the panes for the resume commands"} {
		if n := f.logged(step + ": tmux: no server"); n != 1 {
			t.Errorf("%s: the failure was logged %d times, want once", step, n)
		}
	}
	c.panesErr = nil
	c.Pass(context.Background())
	if len(c.checks) != 1 {
		t.Errorf("after tmux came back: %d checks, want 1", len(c.checks))
	}
}

// An empty `claude agents` list while a Claude runs under a wisp pane is
// unusable (report.Check.MissedClaude): the check is told so, and it is
// logged once however many passes see it.
func TestAnEmptyAgentsListWithAClaudeInAPaneIsLoggedOnce(t *testing.T) {
	f := newFixture(t)
	c := newStatusChore(f)
	c.ListPanes = func(context.Context) ([]tmux.Pane, error) {
		return []tmux.Pane{{ID: "%1", PID: 100, Window: "@1", WsPane: string(featPane), WsSession: string(featID)}}, nil
	}
	c.Procs = func(context.Context) ([]snapshot.Proc, error) {
		return []snapshot.Proc{{PID: 500, PPID: 100, Args: "claude"}}, nil
	}
	c.Pass(context.Background())
	c.Pass(context.Background())
	if len(c.checks) != 2 || c.checks[0].MissedClaude() == nil {
		t.Fatalf("checks %+v, want two that know the list missed a Claude", c.checks)
	}
	if n := f.logged("claude agents"); n != 1 {
		t.Errorf("the unusable list was logged %d times, want once:\n%s", n, strings.Join(f.logs, "\n"))
	}
}

// The status pass lists the panes twice, for the check and for the resume
// commands. Each listing logs under its own step, so one that fails while
// the other succeeds is logged once, not every pass.
func TestOneFailingPaneListingIsLoggedOnce(t *testing.T) {
	f := newFixture(t)
	c := newStatusChore(f)
	n := 0
	c.ListPanes = func(context.Context) ([]tmux.Pane, error) {
		n++
		if n%2 == 1 { // the check's listing
			return nil, errors.New("tmux: list-panes failed")
		}
		return nil, nil
	}
	for range 3 {
		c.Pass(context.Background())
	}
	if got := f.logged("list-panes failed"); got != 1 {
		t.Errorf("the failing listing was logged %d times, want once:\n%s", got, strings.Join(f.logs, "\n"))
	}
}

// passKey marks the context a test hands Pass.
type passKey struct{}

// A pass hands its context to each call that runs tmux or ps, its check's
// included, so they are killed once wispd stops: a hung tmux neither holds
// the pass nor outlives wispd.
func TestAStatusPassHandsItsContextToTmuxAndPs(t *testing.T) {
	f := newFixture(t)
	c := newStatusChore(f)
	var got []string
	saw := func(name string, ctx context.Context) {
		if ctx.Value(passKey{}) == nil {
			got = append(got, name)
		}
	}
	c.ListPanes = func(ctx context.Context) ([]tmux.Pane, error) { saw("ListPanes", ctx); return nil, nil }
	c.Procs = func(ctx context.Context) ([]snapshot.Proc, error) { saw("Procs", ctx); return nil, nil }
	c.Capture = func(ctx context.Context, _ *sqlite.Store, _ []snapshot.Proc) { saw("Capture", ctx) }
	c.Focused = func(ctx context.Context) map[string]bool { saw("Focused", ctx); return nil }
	c.StartTimes = func(ctx context.Context, _ []int) map[int]string { saw("StartTimes", ctx); return nil }
	c.ClaimPaneTag = func(ctx context.Context, _, id string) (string, error) { saw("ClaimPaneTag", ctx); return id, nil }
	c.SetIcon = func(ctx context.Context, _, _ string) error { saw("SetIcon", ctx); return nil }
	c.Pass(context.WithValue(context.Background(), passKey{}, true))
	if len(c.checks) != 1 {
		t.Fatalf("%d checks, want 1", len(c.checks))
	}
	ch := c.checks[0]
	ch.Focused()
	ch.StartTimes([]int{1})
	_, _ = ch.Tag("%1", "p")
	_ = ch.SetIcon("@1", "x")
	if len(got) != 0 {
		t.Errorf("%q ran without the pass's context", got)
	}
}

// When wispd stops during a pass, once tmux has listed the panes, the pass
// neither runs the check nor clears the resume commands: their own tmux and
// ps reads would be cut short, and a check run on them could store a pane
// in a focused session as done rather than idle.
func TestAStatusPassCutShortRunsNoCheck(t *testing.T) {
	f := newFixture(t)
	c := newStatusChore(f)
	ctx, cancel := context.WithCancel(context.Background())
	c.ListPanes = func(context.Context) ([]tmux.Pane, error) {
		cancel() // wispd stops just after the listing
		return nil, nil
	}
	startTimes := 0
	c.StartTimes = func(context.Context, []int) map[int]string { startTimes++; return nil }
	c.Pass(ctx)
	if len(c.checks) != 0 {
		t.Errorf("%d checks after wispd stopped, want none", len(c.checks))
	}
	if startTimes != 0 {
		t.Errorf("the resume commands were checked after wispd stopped (%d ps calls), want none", startTimes)
	}
}
