package status

import (
	"path/filepath"
	"testing"
	"time"

	"wisp/domain-session/pane"
	"wisp/domain-task/task"
	"wisp/gateway/sqlite"
)

type fixture struct {
	st *sqlite.Store
	ws *task.Worktree
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "ws.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	w := &task.Worktree{Name: "feat", Repo: "github.com/acme/backend", RepoName: "backend", Path: t.TempDir()}
	if err := task.Create(st, w); err != nil {
		t.Fatal(err)
	}
	return &fixture{st: st, ws: w}
}

func (f *fixture) register(t *testing.T, id, tmuxPane, window string) {
	t.Helper()
	if err := pane.Register(f.st, pane.Pane{ID: id, SessionID: f.ws.TaskID, TmuxPane: tmuxPane, Window: window}); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) set(t *testing.T, id string, s Status, reason string) bool {
	t.Helper()
	changed, err := Set(f.st, Change{PaneID: id, Status: s, Reason: reason, Agent: "claude", Source: SourceHook})
	if err != nil {
		t.Fatal(err)
	}
	return changed
}

func (f *fixture) events(t *testing.T, id string) []Event {
	t.Helper()
	ev, err := Events(f.st, id, 100)
	if err != nil {
		t.Fatal(err)
	}
	return ev
}

func TestSetRecordsAnEventOnlyWhenTheStatusChanges(t *testing.T) {
	f := newFixture(t)
	f.register(t, "p1", "%1", "@1")

	if !f.set(t, "p1", Working, "") {
		t.Error("first status not reported as a change")
	}
	if f.set(t, "p1", Working, "") {
		t.Error("the same status again reported as a change")
	}
	if !f.set(t, "p1", NeedsYou, ReasonApproval) {
		t.Error("working → needs you not reported as a change")
	}
	if !f.set(t, "p1", NeedsYou, ReasonQuestion) {
		t.Error("a new reason not reported as a change")
	}

	ev := f.events(t, "p1")
	if len(ev) != 3 {
		t.Fatalf("events = %d, want 3: %+v", len(ev), ev)
	}
	last := ev[0] // newest first
	if last.From != NeedsYou || last.To != NeedsYou || last.Reason != ReasonQuestion || last.Source != SourceHook {
		t.Errorf("newest event = %+v", last)
	}
}

func TestSetRegistersAnUnknownPane(t *testing.T) {
	f := newFixture(t)
	_, err := Set(f.st, Change{PaneID: "p9", SessionID: f.ws.TaskID, TmuxPane: "%9", Window: "@2", Status: Working, Source: SourceHook})
	if err != nil {
		t.Fatal(err)
	}
	p, err := Get(f.st, "p9")
	if err != nil || p == nil {
		t.Fatalf("Get = %v, %v", p, err)
	}
	if p.Status != Working || p.Window != "@2" || p.TmuxPane != "%9" {
		t.Errorf("pane = %+v", p)
	}
}

func TestDoneIsUnseenAndSeenMakesItIdle(t *testing.T) {
	f := newFixture(t)
	f.register(t, "p1", "%1", "@1")
	f.set(t, "p1", Done, "")

	changed, err := Seen(f.st, "p1")
	if err != nil || !changed {
		t.Fatalf("Seen = %v, %v", changed, err)
	}
	if p, _ := Get(f.st, "p1"); p.Status != Idle {
		t.Errorf("status after seen = %q, want idle", p.Status)
	}
	if ev := f.events(t, "p1"); ev[0].Source != SourceFocus {
		t.Errorf("seen event source = %q, want focus", ev[0].Source)
	}

	f.set(t, "p1", NeedsYou, ReasonApproval)
	if changed, _ := Seen(f.st, "p1"); changed {
		t.Error("looking at a pane cleared needs you; only answering should")
	}
}

// The 5-second check decides from a row it read earlier. A hook writing
// in between (you submitted a prompt) wins over the check's correction.
func TestAChangeDecidedFromAnOlderStatusDoesntApply(t *testing.T) {
	f := newFixture(t)
	f.register(t, "p1", "%1", "@1")
	f.set(t, "p1", Working, "")
	read, _ := Get(f.st, "p1")

	f.set(t, "p1", Idle, "")    // Esc
	f.set(t, "p1", Working, "") // a new prompt, while the check decides
	changed, err := Set(f.st, Change{PaneID: "p1", Status: Done, Source: SourceCheck,
		Expect: &Expect{Status: read.Status, Since: read.StatusSince}})
	if err != nil || changed {
		t.Errorf("Set = %v, %v; want no change", changed, err)
	}
	if p, _ := Get(f.st, "p1"); p.Status != Working {
		t.Errorf("status = %q, want working", p.Status)
	}

	// Decided from the current status, it applies.
	read, _ = Get(f.st, "p1")
	if changed, _ := Set(f.st, Change{PaneID: "p1", Status: Done, Source: SourceCheck,
		Expect: &Expect{Status: read.Status, Since: read.StatusSince}}); !changed {
		t.Error("a change decided from the current status didn't apply")
	}
}

func TestClearRemovesTheStatus(t *testing.T) {
	f := newFixture(t)
	f.register(t, "p1", "%1", "@1")
	f.set(t, "p1", Working, "")
	if _, err := Set(f.st, Change{PaneID: "p1", Status: None, Source: SourceHook}); err != nil {
		t.Fatal(err)
	}
	if p, _ := Get(f.st, "p1"); p.Status != None {
		t.Errorf("status = %q, want none", p.Status)
	}
}

func TestMostUrgentOrdersNeedsYouDoneWorkingIdle(t *testing.T) {
	cases := []struct {
		in   []Status
		want Status
	}{
		{[]Status{Idle, Working}, Working},
		{[]Status{Working, Done}, Done},
		{[]Status{Done, NeedsYou, Working}, NeedsYou},
		{[]Status{None, Idle}, Idle},
		{nil, None},
	}
	for _, c := range cases {
		if got := MostUrgent(c.in...); got != c.want {
			t.Errorf("MostUrgent(%v) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestWindowIconIsTheMostUrgentPanesIcon(t *testing.T) {
	f := newFixture(t)
	f.register(t, "a", "%1", "@1")
	f.register(t, "b", "%2", "@1")
	f.register(t, "c", "%3", "@2")
	f.set(t, "a", Working, "")
	f.set(t, "b", NeedsYou, ReasonQuestion)
	f.set(t, "c", Idle, "")

	if got, _ := WindowIcon(f.st, "@1"); got != Icon(NeedsYou, ReasonQuestion) {
		t.Errorf("@1 icon = %q, want the question icon", got)
	}
	if got, _ := WindowIcon(f.st, "@2"); got != "" {
		t.Errorf("idle window icon = %q, want none", got)
	}
}

func TestIcons(t *testing.T) {
	for _, c := range []struct {
		s      Status
		reason string
		glyph  string
	}{
		{NeedsYou, ReasonApproval, "!"},
		{NeedsYou, ReasonQuestion, "?"},
		{NeedsYou, "failed: rate_limit", "✗"},
		{NeedsYou, ReasonSetupFailed, "✗"},
		{Done, "", "✓"},
		{Working, "", "●"},
		{Idle, "", ""},
	} {
		got := Glyph(c.s, c.reason)
		if got != c.glyph {
			t.Errorf("Glyph(%s, %q) = %q, want %q", c.s, c.reason, got, c.glyph)
		}
	}
}

func TestQueueListsNeedsYouFirstThenOldest(t *testing.T) {
	f := newFixture(t)
	other := &task.Worktree{Name: "other", Repo: "github.com/acme/frontend", RepoName: "frontend", Path: t.TempDir()}
	if err := task.Create(f.st, other); err != nil {
		t.Fatal(err)
	}
	third := &task.Worktree{Name: "third", Repo: "github.com/acme/frontend", RepoName: "frontend", Path: t.TempDir()}
	if err := task.Create(f.st, third); err != nil {
		t.Fatal(err)
	}
	if err := pane.Register(f.st, pane.Pane{ID: "o1", SessionID: other.TaskID, TmuxPane: "%5", Window: "@5"}); err != nil {
		t.Fatal(err)
	}
	if err := pane.Register(f.st, pane.Pane{ID: "t1", SessionID: third.TaskID, TmuxPane: "%6", Window: "@6"}); err != nil {
		t.Fatal(err)
	}
	f.register(t, "a", "%1", "@1")
	f.register(t, "b", "%2", "@1")

	f.set(t, "o1", Done, "")
	time.Sleep(5 * time.Millisecond)
	f.set(t, "a", NeedsYou, ReasonApproval)
	time.Sleep(5 * time.Millisecond)
	f.set(t, "b", NeedsYou, ReasonQuestion)
	f.set(t, "t1", Working, "")

	q, err := Queue(f.st)
	if err != nil {
		t.Fatal(err)
	}
	if len(q) != 2 {
		t.Fatalf("queue = %+v, want 2 sessions", q)
	}
	if q[0].Session != "backend/feat" || q[0].Status != NeedsYou || q[0].Count != 2 || q[0].TmuxPane != "%1" {
		t.Errorf("first = %+v, want backend/feat needing you twice, oldest pane %%1", q[0])
	}
	if q[1].Session != "frontend/other" || q[1].Status != Done {
		t.Errorf("second = %+v, want frontend/other done", q[1])
	}
}

func TestStatusEventsAreKept90Days(t *testing.T) {
	f := newFixture(t)
	f.register(t, "p1", "%1", "@1")
	now := time.Now()
	f.set(t, "p1", Working, "")
	if _, err := f.st.DB.Exec(`UPDATE status_events SET at = ?`, sqlite.Stamp(now.Add(-91*24*time.Hour))); err != nil {
		t.Fatal(err)
	}
	f.set(t, "p1", Done, "")
	if _, err := f.st.DB.Exec(`UPDATE status_events SET at = ? WHERE to_status = 'done'`, sqlite.Stamp(now.Add(-89*24*time.Hour))); err != nil {
		t.Fatal(err)
	}

	if err := PruneEvents(f.st, now); err != nil {
		t.Fatal(err)
	}
	if ev := f.events(t, "p1"); len(ev) != 1 || ev[0].To != Done {
		t.Errorf("events after prune = %+v, want only the one 89 days old", ev)
	}
}

// A status event names its task, so it still means something once the
// task and its panes are gone.
func TestStatusEventsNameTheirTask(t *testing.T) {
	f := newFixture(t)
	f.register(t, "p1", "%1", "@1")
	f.set(t, "p1", Working, "")
	var name string
	if err := f.st.DB.QueryRow(`SELECT COALESCE(task, '') FROM status_events WHERE pane_id = 'p1'`).Scan(&name); err != nil {
		t.Fatal(err)
	}
	if name != f.ws.TaskName {
		t.Errorf("the event's task = %q, want %q", name, f.ws.TaskName)
	}
}

// Register on a known pane moves it and keeps the window it had when
// given an empty one.
func TestRegisterKeepsTheWindowWhenGivenAnEmptyOne(t *testing.T) {
	f := newFixture(t)
	f.register(t, "r1", "%1", "@1")
	f.register(t, "r1", "%2", "")
	p, err := Get(f.st, "r1")
	if err != nil || p == nil {
		t.Fatalf("Get(r1) = %+v, %v", p, err)
	}
	if p.TmuxPane != "%2" || p.Window != "@1" {
		t.Errorf("r1 = %s %s, want %%2 @1 (an empty window keeps the old one)", p.TmuxPane, p.Window)
	}
}

// Detach clears the status and forgets the pane's place in tmux.
func TestDetachClearsTheStatusAndForgetsThePlace(t *testing.T) {
	f := newFixture(t)
	f.register(t, "p1", "%1", "@1")
	f.set(t, "p1", Working, "")

	if err := Detach(f.st, "p1", SourceHook); err != nil {
		t.Fatal(err)
	}

	p, err := Get(f.st, "p1")
	if err != nil || p == nil {
		t.Fatalf("Get(p1) = %+v, %v", p, err)
	}
	if p.TmuxPane != "" || p.Status != None {
		t.Errorf("after Detach: tmux pane %q, status %q; want both empty", p.TmuxPane, p.Status)
	}
	live, err := Live(f.st)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range live {
		if l.ID == "p1" {
			t.Errorf("Live still lists p1: %+v", l)
		}
	}
}

// A pane's agent is named by its harness, which domain-agent keeps: the
// open agent's, else the last one's. A setup window has no agent and reads
// "setup".
func TestAPanesAgentIsItsAgentsHarness(t *testing.T) {
	f := newFixture(t)
	f.register(t, "p1", "%1", "@1")
	f.set(t, "p1", Working, "") // a change naming claude records no agent
	if p, _ := Get(f.st, "p1"); p == nil || p.Agent != "" {
		t.Fatalf("Get(p1) = %+v, want no agent yet", p)
	}
	if _, err := f.st.DB.Exec(`INSERT INTO agent (id, task_id, pane_id, harness, started_at, ended_at)
		VALUES ('a1', ?, 'p1', 'omp', ?, ?)`, f.ws.TaskID, sqlite.Now(), sqlite.Now()); err != nil {
		t.Fatal(err)
	}
	if p, _ := Get(f.st, "p1"); p.Agent != "omp" {
		t.Errorf("with an ended agent, p1's agent = %q, want omp", p.Agent)
	}
	// An agent that started earlier but left the pane later is its last.
	if _, err := f.st.DB.Exec(`INSERT INTO agent (id, task_id, pane_id, harness, started_at, ended_at)
		VALUES ('a0', ?, 'p1', 'claude', '2020-01-01T00:00:00.000000000Z', '2099-01-01T00:00:00.000000000Z')`, f.ws.TaskID); err != nil {
		t.Fatal(err)
	}
	if p, _ := Get(f.st, "p1"); p.Agent != "claude" {
		t.Errorf("p1's agent = %q, want claude, the agent that left it last", p.Agent)
	}

	f.register(t, "s1", "%2", "@2")
	if _, err := Set(f.st, Change{PaneID: "s1", Status: Working, Agent: "setup", Source: SourceSetup}); err != nil {
		t.Fatal(err)
	}
	if p, _ := Get(f.st, "s1"); p.Agent != "setup" {
		t.Errorf("the setup window's agent = %q, want setup", p.Agent)
	}
}
