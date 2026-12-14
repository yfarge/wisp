package status

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-platform-events/log"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-task/task/tasktest"
	"wisp/lib/gateway/sqlite"
)

// paneNumbers gives each pane its own qid; the tests name panes by a short
// label.
var paneNumbers = map[string]uint64{
	"p1": 1, "p9": 2, "a": 3, "b": 4, "c": 5, "o1": 6, "t1": 7,
	"r1": 8, "s1": 9, "s2": 10, "old": 11, "new": 12,
}

func paneQid(t testing.TB, label string) pane.ID {
	t.Helper()
	n, ok := paneNumbers[label]
	if !ok {
		t.Fatalf("no pane labelled %q", label)
	}
	return qidtest.ID[qid.Pane](n)
}

// fatalTB records a Fatalf and stops the goroutine, as testing.T does.
type fatalTB struct {
	testing.TB
	failed string
}

func (f *fatalTB) Fatalf(format string, args ...any) {
	f.failed = fmt.Sprintf(format, args...)
	runtime.Goexit()
}

func TestPaneQidHelperFailsOnAnUnknownLabel(t *testing.T) {
	f := &fatalTB{TB: t}
	done := make(chan struct{})
	go func() {
		defer close(done)
		paneQid(f, "nope")
	}()
	<-done
	if f.failed == "" {
		t.Errorf("paneQid(\"nope\") didn't fail the test")
	}
}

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
	f := &fixture{st: st}
	f.ws = f.newTask(t, "feat", "backend")
	return f
}

// newTask records an old-layout task, a worktree of repo named name, and
// its session, named repo/name.
func (f *fixture) newTask(t *testing.T, name, repo string) *task.Worktree {
	t.Helper()
	w := &task.Worktree{Name: name, Repo: "github.com/acme/" + repo, RepoName: repo, Path: t.TempDir()}
	tasktest.MustAddOldLayout(t, f.st, w)
	if _, err := session.Create(f.st.DB, w.TaskID.Qid(), w.Qualified()); err != nil {
		t.Fatal(err)
	}
	return w
}

func (f *fixture) register(t *testing.T, id pane.ID, tmuxPane, window string) {
	t.Helper()
	if err := pane.Register(f.st, pane.Pane{ID: id, SessionID: f.ws.TaskID.Qid(), TmuxPane: tmuxPane, Window: window}); err != nil {
		t.Fatal(err)
	}
}

// start starts an agent in a pane, as its harness's first hook does, and
// returns its id.
func (f *fixture) start(t *testing.T, id pane.ID, source string) string {
	t.Helper()
	a, err := agent.Start(f.st, id, f.ws.TaskID.Qid(), "claude", source, "")
	if err != nil {
		t.Fatal(err)
	}
	return string(a)
}

// set reports a status from the pane's agent, starting one if it has none.
func (f *fixture) set(t *testing.T, id pane.ID, s Status, reason string) bool {
	t.Helper()
	f.start(t, id, agent.SourceHook)
	changed, err := Set(f.st, Change{PaneID: id, Status: s, Reason: reason, Agent: "claude", Source: SourceHook})
	if err != nil {
		t.Fatal(err)
	}
	return changed
}

func (f *fixture) events(t *testing.T, id pane.ID) []Event {
	t.Helper()
	ev, err := Events(f.st, id, 100)
	if err != nil {
		t.Fatal(err)
	}
	return ev
}

func TestSetRecordsAnEventOnlyWhenTheStatusChanges(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneQid(t, "p1"), "%1", "@1")

	if !f.set(t, paneQid(t, "p1"), Working, "") {
		t.Error("first status not reported as a change")
	}
	if f.set(t, paneQid(t, "p1"), Working, "") {
		t.Error("the same status again reported as a change")
	}
	if !f.set(t, paneQid(t, "p1"), NeedsYou, ReasonApproval) {
		t.Error("working → needs you not reported as a change")
	}
	if !f.set(t, paneQid(t, "p1"), NeedsYou, ReasonQuestion) {
		t.Error("a new reason not reported as a change")
	}

	ev := f.events(t, paneQid(t, "p1"))
	if len(ev) != 3 {
		t.Fatalf("events = %d, want 3: %+v", len(ev), ev)
	}
	last := ev[0] // newest first
	if last.From != NeedsYou || last.To != NeedsYou || last.Reason != ReasonQuestion || last.Source != SourceHook {
		t.Errorf("newest event = %+v", last)
	}
}

// setupRun records a setup run of the fixture's worktree in a setup
// window's pane, as domain-setup does, and returns its id.
func (f *fixture) setupRun(t *testing.T, paneID pane.ID) qid.Qid {
	t.Helper()
	return insertSetupRun(t, f.st, f.ws.ID, paneID)
}

// insertSetupRun records a setup run of worktree wt in pane paneID, none
// for "", as domain-setup does: a new qid, and the next seq.
func insertSetupRun(t *testing.T, st *sqlite.Store, wt qid.Of[qid.Worktree], paneID pane.ID) qid.Qid {
	t.Helper()
	id := qid.NewOf[qid.SetupRun](time.Now())
	if _, err := st.DB.Exec(`INSERT INTO setup_run (id, display_id, seq, worktree_id, started_at, log_path, pane_id)
		VALUES (?, ?, (SELECT coalesce(MAX(seq), 0) + 1 FROM setup_run), ?, ?, '/setup.log', NULLIF(?, ''))`,
		id, id.DisplayID(), wt, sqlite.Now(), paneID); err != nil {
		t.Fatal(err)
	}
	return id.Qid()
}

// A setup window reports before anything registered its pane.
func TestSetRegistersAnUnknownPane(t *testing.T) {
	f := newFixture(t)
	_, err := Set(f.st, Change{PaneID: paneQid(t, "p9"), SessionID: f.ws.TaskID.Qid(), TmuxPane: "%9", Window: "@2", Status: Working,
		Source: SourceSetup, SetupRunID: f.setupRun(t, paneQid(t, "p9"))})
	if err != nil {
		t.Fatal(err)
	}
	p, err := Get(f.st, paneQid(t, "p9"))
	if err != nil || p == nil {
		t.Fatalf("Get = %v, %v", p, err)
	}
	if p.Status != Working || p.Window != "@2" || p.TmuxPane != "%9" {
		t.Errorf("pane = %+v", p)
	}
}

func TestDoneIsUnseenAndSeenMakesItIdle(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneQid(t, "p1"), "%1", "@1")
	f.set(t, paneQid(t, "p1"), Done, "")

	changed, err := Seen(f.st, paneQid(t, "p1"))
	if err != nil || !changed {
		t.Fatalf("Seen = %v, %v", changed, err)
	}
	if p, _ := Get(f.st, paneQid(t, "p1")); p.Status != Idle {
		t.Errorf("status after seen = %q, want idle", p.Status)
	}
	if ev := f.events(t, paneQid(t, "p1")); ev[0].Source != SourceFocus {
		t.Errorf("seen event source = %q, want focus", ev[0].Source)
	}

	f.set(t, paneQid(t, "p1"), NeedsYou, ReasonApproval)
	if changed, _ := Seen(f.st, paneQid(t, "p1")); changed {
		t.Error("looking at a pane cleared needs you; only answering should")
	}
}

// The 5-second check decides from a row it read earlier. A hook writing
// in between (you submitted a prompt) wins over the check's correction.
func TestAChangeDecidedFromAnOlderStatusDoesntApply(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneQid(t, "p1"), "%1", "@1")
	f.set(t, paneQid(t, "p1"), Working, "")
	read, _ := Get(f.st, paneQid(t, "p1"))

	f.set(t, paneQid(t, "p1"), Idle, "")    // Esc
	f.set(t, paneQid(t, "p1"), Working, "") // a new prompt, while the check decides
	changed, err := Set(f.st, Change{PaneID: paneQid(t, "p1"), Status: Done, Source: SourceCheck,
		Expect: &Expect{Status: read.Status, Since: read.StatusSince}})
	if err != nil || changed {
		t.Errorf("Set = %v, %v; want no change", changed, err)
	}
	if p, _ := Get(f.st, paneQid(t, "p1")); p.Status != Working {
		t.Errorf("status = %q, want working", p.Status)
	}

	// Decided from the current status, it applies.
	read, _ = Get(f.st, paneQid(t, "p1"))
	if changed, _ := Set(f.st, Change{PaneID: paneQid(t, "p1"), Status: Done, Source: SourceCheck,
		Expect: &Expect{Status: read.Status, Since: read.StatusSince}}); !changed {
		t.Error("a change decided from the current status didn't apply")
	}
}

func TestClearRemovesTheStatus(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneQid(t, "p1"), "%1", "@1")
	f.set(t, paneQid(t, "p1"), Working, "")
	if _, err := Set(f.st, Change{PaneID: paneQid(t, "p1"), Status: None, Source: SourceHook}); err != nil {
		t.Fatal(err)
	}
	if p, _ := Get(f.st, paneQid(t, "p1")); p.Status != None {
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
	f.register(t, paneQid(t, "a"), "%1", "@1")
	f.register(t, paneQid(t, "b"), "%2", "@1")
	f.register(t, paneQid(t, "c"), "%3", "@2")
	f.set(t, paneQid(t, "a"), Working, "")
	f.set(t, paneQid(t, "b"), NeedsYou, ReasonQuestion)
	f.set(t, paneQid(t, "c"), Idle, "")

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
	other := f.newTask(t, "other", "frontend")
	third := f.newTask(t, "third", "frontend")
	if err := pane.Register(f.st, pane.Pane{ID: paneQid(t, "o1"), SessionID: other.TaskID.Qid(), TmuxPane: "%5", Window: "@5"}); err != nil {
		t.Fatal(err)
	}
	if err := pane.Register(f.st, pane.Pane{ID: paneQid(t, "t1"), SessionID: third.TaskID.Qid(), TmuxPane: "%6", Window: "@6"}); err != nil {
		t.Fatal(err)
	}
	f.register(t, paneQid(t, "a"), "%1", "@1")
	f.register(t, paneQid(t, "b"), "%2", "@1")

	f.set(t, paneQid(t, "o1"), Done, "")
	time.Sleep(5 * time.Millisecond)
	f.set(t, paneQid(t, "a"), NeedsYou, ReasonApproval)
	time.Sleep(5 * time.Millisecond)
	f.set(t, paneQid(t, "b"), NeedsYou, ReasonQuestion)
	f.set(t, paneQid(t, "t1"), Working, "")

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

func TestStatusEventsAreKeptSevenDays(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneQid(t, "p1"), "%1", "@1")
	now := time.Now()
	f.set(t, paneQid(t, "p1"), Working, "")
	if _, err := f.st.DB.Exec(`UPDATE status_history SET at = ?`, sqlite.Stamp(now.Add(-8*24*time.Hour))); err != nil {
		t.Fatal(err)
	}
	f.set(t, paneQid(t, "p1"), Done, "")
	if _, err := f.st.DB.Exec(`UPDATE status_history SET at = ? WHERE to_status = 'done'`, sqlite.Stamp(now.Add(-6*24*time.Hour))); err != nil {
		t.Fatal(err)
	}

	if err := PruneEvents(f.st, now); err != nil {
		t.Fatal(err)
	}
	if ev := f.events(t, paneQid(t, "p1")); len(ev) != 1 || ev[0].To != Done {
		t.Errorf("events after prune = %+v, want only the one 6 days old", ev)
	}
}

// A status event names its task, so it still means something once the
// task and its panes are gone.
func TestStatusEventsNameTheirTask(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneQid(t, "p1"), "%1", "@1")
	f.set(t, paneQid(t, "p1"), Working, "")
	var name string
	if err := f.st.DB.QueryRow(`SELECT COALESCE(task, '') FROM status_history WHERE pane_id = ?`, paneQid(t, "p1")).Scan(&name); err != nil {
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
	f.register(t, paneQid(t, "r1"), "%1", "@1")
	f.register(t, paneQid(t, "r1"), "%2", "")
	p, err := Get(f.st, paneQid(t, "r1"))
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
	f.register(t, paneQid(t, "p1"), "%1", "@1")
	f.set(t, paneQid(t, "p1"), Working, "")

	if err := Detach(f.st, paneQid(t, "p1"), SourceHook); err != nil {
		t.Fatal(err)
	}

	p, err := Get(f.st, paneQid(t, "p1"))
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
		if l.ID == paneQid(t, "p1") {
			t.Errorf("Live still lists p1: %+v", l)
		}
	}
}

// A pane's agent is named by its harness, which domain-agent keeps: the
// open agent's, else the last one's. A setup window has no agent and reads
// "setup".
func TestAPanesAgentIsItsAgentsHarness(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneQid(t, "p1"), "%1", "@1")
	if p, _ := Get(f.st, paneQid(t, "p1")); p == nil || p.Agent != "" {
		t.Fatalf("Get(p1) = %+v, want no agent yet", p)
	}
	omp, claude := qidtest.ID[qid.Agent](1), qidtest.ID[qid.Agent](2)
	if _, err := f.st.DB.Exec(`INSERT INTO agent (id, display_id, task_id, pane_id, harness, started_at, ended_at)
		VALUES (?, ?, ?, ?, 'omp', ?, ?)`, omp, omp.DisplayID(), f.ws.TaskID, paneQid(t, "p1"), sqlite.Now(), sqlite.Now()); err != nil {
		t.Fatal(err)
	}
	if p, _ := Get(f.st, paneQid(t, "p1")); p.Agent != "omp" {
		t.Errorf("with an ended agent, p1's agent = %q, want omp", p.Agent)
	}
	// An agent that started earlier but left the pane later is its last.
	if _, err := f.st.DB.Exec(`INSERT INTO agent (id, display_id, task_id, pane_id, harness, started_at, ended_at)
		VALUES (?, ?, ?, ?, 'claude', '2020-01-01T00:00:00.000000000Z', '2099-01-01T00:00:00.000000000Z')`, claude, claude.DisplayID(), f.ws.TaskID, paneQid(t, "p1")); err != nil {
		t.Fatal(err)
	}
	if p, _ := Get(f.st, paneQid(t, "p1")); p.Agent != "claude" {
		t.Errorf("p1's agent = %q, want claude, the agent that left it last", p.Agent)
	}

	f.register(t, paneQid(t, "s1"), "%2", "@2")
	run := f.setupRun(t, paneQid(t, "s1"))
	if _, err := Set(f.st, Change{PaneID: paneQid(t, "s1"), Status: Working, Agent: "setup", Source: SourceSetup, SetupRunID: run}); err != nil {
		t.Fatal(err)
	}
	if _, err := Set(f.st, Change{PaneID: paneQid(t, "s1"), Status: None, Agent: "setup", Source: SourceSetup, SetupRunID: run}); err != nil {
		t.Fatal(err)
	}
	if p, _ := Get(f.st, paneQid(t, "s1")); p.Agent != "setup" {
		t.Errorf("the setup window's agent = %q, want setup, also once its setup succeeded", p.Agent)
	}
}

// A status belongs to the pane's open agent, and so does each change in
// its history. A pane with no open agent has no one to hold a status.
func TestSetRecordsTheStatusOnTheCurrentAgent(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneQid(t, "p1"), "%1", "@1")
	if _, err := Set(f.st, Change{PaneID: paneQid(t, "p1"), Status: Working, Source: SourceHook}); err == nil {
		t.Error("Set in a pane with no agent succeeded")
	}

	a := f.start(t, paneQid(t, "p1"), agent.SourceStartup)
	f.set(t, paneQid(t, "p1"), Working, "")
	var owner, st string
	if err := f.st.DB.QueryRow(`SELECT agent_id, status FROM status WHERE setup_run_id IS NULL`).Scan(&owner, &st); err != nil {
		t.Fatal(err)
	}
	if owner != a || st != "working" {
		t.Errorf("status row = %s %s, want %s's working", owner, st, a)
	}
	var histAgent, histPane, origin, task string
	if err := f.st.DB.QueryRow(`SELECT agent_id, pane_id, origin, task FROM status_history`).Scan(&histAgent, &histPane, &origin, &task); err != nil {
		t.Fatal(err)
	}
	if histAgent != a || pane.ID(histPane) != paneQid(t, "p1") || origin != SourceHook || task != f.ws.TaskName {
		t.Errorf("history row = %s %s %s %s, want %s p1 hook %s", histAgent, histPane, origin, task, a, f.ws.TaskName)
	}
	if p, _ := Get(f.st, paneQid(t, "p1")); p.Status != Working {
		t.Errorf("p1's status = %q, want working", p.Status)
	}

	// An agent that ended no longer shows: the pane has no status.
	if err := agent.End(f.st, paneQid(t, "p1"), time.Now()); err != nil {
		t.Fatal(err)
	}
	if p, _ := Get(f.st, paneQid(t, "p1")); p.Status != None {
		t.Errorf("after its agent ended, p1's status = %q, want none", p.Status)
	}
	if live, _ := Live(f.st); len(live) != 0 {
		t.Errorf("Live = %+v, want none", live)
	}
}

// A fresh start in a pane is a new agent, with a status and history of its
// own. The old agent keeps its rows.
func TestAFreshStartHasAFreshHistory(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneQid(t, "p1"), "%1", "@1")
	old := f.start(t, paneQid(t, "p1"), agent.SourceStartup)
	f.set(t, paneQid(t, "p1"), Working, "")
	f.set(t, paneQid(t, "p1"), Done, "")

	f.start(t, paneQid(t, "p1"), agent.SourceStartup)
	if ev := f.events(t, paneQid(t, "p1")); len(ev) != 0 {
		t.Errorf("after a fresh start, events = %+v, want none", ev)
	}
	if p, _ := Get(f.st, paneQid(t, "p1")); p.Status != None {
		t.Errorf("after a fresh start, status = %q, want none", p.Status)
	}
	f.set(t, paneQid(t, "p1"), Working, "")
	if ev := f.events(t, paneQid(t, "p1")); len(ev) != 1 || ev[0].From != None || ev[0].To != Working {
		t.Errorf("events = %+v, want the new agent's none → working", ev)
	}
	var n int
	if err := f.st.DB.QueryRow(`SELECT COUNT(*) FROM status_history WHERE agent_id = ?`, old).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Errorf("the old agent has %d history rows, want its 2", n)
	}
}

// A setup window has no agent: its status is its setup run's. A failing
// run needs you, in the window and in the queue. A retry is a new run,
// which the window shows from then on.
func TestSetupStatusIsKeyedToTheRun(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneQid(t, "s1"), "%2", "@2")
	run := f.setupRun(t, paneQid(t, "s1"))
	setup := func(run qid.Qid, s Status, reason string) {
		t.Helper()
		if _, err := Set(f.st, Change{PaneID: paneQid(t, "s1"), Status: s, Reason: reason, Agent: "setup", Source: SourceSetup, SetupRunID: run}); err != nil {
			t.Fatal(err)
		}
	}
	setup(run, Working, "")
	setup(run, NeedsYou, ReasonSetupFailed)

	p, err := Get(f.st, paneQid(t, "s1"))
	if err != nil || p == nil {
		t.Fatalf("Get(s1) = %+v, %v", p, err)
	}
	if p.Status != NeedsYou || p.Reason != ReasonSetupFailed || p.Agent != "setup" || p.SetupRunID != run {
		t.Errorf("the setup window = %+v, want run %s's needs you (setup failed)", p, run)
	}
	var owner qid.Qid
	if err := f.st.DB.QueryRow(`SELECT setup_run_id FROM status WHERE agent_id IS NULL`).Scan(&owner); err != nil || owner != run {
		t.Errorf("the status row's setup run = %s, %v; want %s", owner, err, run)
	}
	if _, open, _ := agent.Current(f.st, paneQid(t, "s1")); open {
		t.Error("the setup window got an agent")
	}
	q, err := Queue(f.st)
	if err != nil {
		t.Fatal(err)
	}
	if len(q) != 1 || q[0].Status != NeedsYou || q[0].Reason != ReasonSetupFailed || q[0].TmuxPane != "%2" {
		t.Errorf("queue = %+v, want the setup window needing you", q)
	}

	next := f.setupRun(t, paneQid(t, "s1"))
	setup(next, Working, "")
	if p, _ := Get(f.st, paneQid(t, "s1")); p.Status != Working || p.SetupRunID != next {
		t.Errorf("after a retry, the setup window = %+v, want run %s working", p, next)
	}
	if q, _ := Queue(f.st); len(q) != 0 {
		t.Errorf("after a retry, queue = %+v, want none", q)
	}
	if ev := f.events(t, paneQid(t, "s1")); len(ev) != 1 || ev[0].To != Working || ev[0].Source != SourceSetup {
		t.Errorf("events = %+v, want the retry's none → working", ev)
	}

	// The check detaches a gone setup window as any other pane.
	if err := Detach(f.st, paneQid(t, "s1"), SourceCheck); err != nil {
		t.Fatal(err)
	}
	if p, _ := Get(f.st, paneQid(t, "s1")); p.Status != None || p.TmuxPane != "" {
		t.Errorf("after Detach, the setup window = %+v, want no status and no place", p)
	}
}

// A status is an agent's or a setup run's, never both or neither.
func TestStatusesAcceptOneOwner(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneQid(t, "p1"), "%1", "@1")
	a := f.start(t, paneQid(t, "p1"), agent.SourceStartup)
	run := f.setupRun(t, "")
	insert := func(agentID, runID any) error {
		_, err := f.st.DB.Exec(`INSERT INTO status (agent_id, setup_run_id, status, since) VALUES (?, ?, 'working', ?)`, agentID, runID, sqlite.Now())
		return err
	}
	if insert(a, run) == nil {
		t.Error("a status with an agent and a setup run was accepted")
	}
	if insert(nil, nil) == nil {
		t.Error("a status with no owner was accepted")
	}
	if err := insert(a, nil); err != nil {
		t.Errorf("an agent's status: %v", err)
	}
	if err := insert(nil, run); err != nil {
		t.Errorf("a setup run's status: %v", err)
	}
}

// A setup window's run is the newest run recorded in it. Removing a
// worktree removes its runs, and a later run never takes a freed id: the
// old window then has no run, and only the new window shows the new run.
func TestARemovedSetupRunsWindowShowsNoLaterRun(t *testing.T) {
	f := newFixture(t)
	setup := func(paneID pane.ID, run qid.Qid, s Status, reason string) {
		t.Helper()
		if _, err := Set(f.st, Change{PaneID: paneID, Status: s, Reason: reason, Agent: "setup", Source: SourceSetup, SetupRunID: run}); err != nil {
			t.Fatal(err)
		}
	}
	f.register(t, paneQid(t, "old"), "%2", "@2")
	run := f.setupRun(t, paneQid(t, "old"))
	setup(paneQid(t, "old"), run, Working, "")
	setup(paneQid(t, "old"), run, NeedsYou, ReasonSetupFailed)
	if _, err := f.st.DB.Exec(`DELETE FROM setup_run WHERE worktree_id = ?`, f.ws.ID); err != nil {
		t.Fatal(err)
	}

	f.register(t, paneQid(t, "new"), "%3", "@3")
	reused := f.setupRun(t, paneQid(t, "new"))
	if reused == run {
		t.Fatalf("the new run took the removed run's id %s", run)
	}
	setup(paneQid(t, "new"), reused, Working, "")

	if p, _ := Get(f.st, paneQid(t, "old")); p == nil || p.Status != None || p.SetupRunID != "" {
		t.Errorf("the old window = %+v, want no run and no status", p)
	}
	old := f.events(t, paneQid(t, "old"))
	for _, e := range old {
		if e.PaneID != paneQid(t, "old") {
			t.Errorf("the old window's events include %+v, from another window", e)
		}
	}
	if len(old) != 2 {
		t.Errorf("the old window's events = %+v, want its own two", old)
	}
	if p, _ := Get(f.st, paneQid(t, "new")); p == nil || p.Status != Working || p.SetupRunID != reused {
		t.Errorf("the new window = %+v, want run %s working", p, reused)
	}
	if ev := f.events(t, paneQid(t, "new")); len(ev) != 1 || ev[0].PaneID != paneQid(t, "new") || ev[0].To != Working {
		t.Errorf("the new window's events = %+v, want its run's none → working", ev)
	}
}

// A new setup run of a worktree clears the statuses of its earlier runs, so
// a failed run's needs you doesn't stay behind it. Other worktrees' runs
// keep theirs.
func TestANewSetupRunClearsTheEarlierRunsStatuses(t *testing.T) {
	f := newFixture(t)
	other := f.newTask(t, "other", "web")
	f.register(t, paneQid(t, "s1"), "%2", "@2")
	f.register(t, paneQid(t, "s2"), "%3", "@3")
	failed := f.setupRun(t, paneQid(t, "s1"))
	if _, err := Set(f.st, Change{PaneID: paneQid(t, "s1"), Status: NeedsYou, Reason: ReasonSetupFailed, Source: SourceSetup, SetupRunID: failed}); err != nil {
		t.Fatal(err)
	}
	otherRun := insertSetupRun(t, f.st, other.ID, paneQid(t, "s2"))
	if _, err := Set(f.st, Change{PaneID: paneQid(t, "s2"), Status: NeedsYou, Reason: ReasonSetupFailed, Source: SourceSetup, SetupRunID: otherRun}); err != nil {
		t.Fatal(err)
	}

	retry := f.setupRun(t, paneQid(t, "s1"))
	if err := ClearEarlierRuns(f.st, retry); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := f.st.DB.QueryRow(`SELECT COUNT(*) FROM status WHERE setup_run_id = ?`, failed).Scan(&n); err != nil || n != 0 {
		t.Errorf("the failed run's statuses = %d, %v; want none", n, err)
	}
	if err := f.st.DB.QueryRow(`SELECT COUNT(*) FROM status WHERE setup_run_id = ?`, otherRun).Scan(&n); err != nil || n != 1 {
		t.Errorf("the other worktree's run's statuses = %d, %v; want its needs you kept", n, err)
	}
}

// panesOf lists the ids of a session's panes.
func (f *fixture) panesOf(t *testing.T, sessionID qid.Qid) []pane.ID {
	t.Helper()
	ps, err := SessionPanes(f.st, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	var ids []pane.ID
	for _, p := range ps {
		if p.SessionID != sessionID {
			t.Errorf("pane %s's session = %q, want %q", p.ID, p.SessionID, sessionID)
		}
		ids = append(ids, p.ID)
	}
	return ids
}

// A pane belongs to its session.
func TestSessionPanesFollowsTheSessionColumn(t *testing.T) {
	f := newFixture(t)
	other := f.newTask(t, "other", "frontend")
	if err := pane.Register(f.st, pane.Pane{ID: paneQid(t, "p1"), SessionID: other.TaskID.Qid(), TmuxPane: "%1", Window: "@1"}); err != nil {
		t.Fatal(err)
	}

	if got := f.panesOf(t, other.TaskID.Qid()); len(got) != 1 || got[0] != paneQid(t, "p1") {
		t.Errorf("other's panes = %v, want p1", got)
	}
	if got := f.panesOf(t, f.ws.TaskID.Qid()); len(got) != 0 {
		t.Errorf("feat's panes = %v, want none", got)
	}
	if p, _ := Get(f.st, paneQid(t, "p1")); p == nil || p.SessionID != other.TaskID.Qid() {
		t.Errorf("Get(p1) = %+v, want it in other's session", p)
	}
}

// renameSession gives the fixture's session a tmux name of its own, unlike
// its task's.
func (f *fixture) renameSession(t *testing.T, name string) {
	t.Helper()
	if err := session.Rename(f.st.DB, f.ws.TaskID.Qid(), name); err != nil {
		t.Fatal(err)
	}
}

func TestHistoryNamesThePanesSession(t *testing.T) {
	f := newFixture(t)
	f.renameSession(t, "feat-session")
	f.register(t, paneQid(t, "p1"), "%1", "@1")
	f.set(t, paneQid(t, "p1"), Working, "")
	var name string
	if err := f.st.DB.QueryRow(`SELECT COALESCE(task, '') FROM status_history WHERE pane_id = ?`, paneQid(t, "p1")).Scan(&name); err != nil {
		t.Fatal(err)
	}
	if name != "feat-session" {
		t.Errorf("the event's task = %q, want the session's name feat-session", name)
	}
}

func TestQueueNamesThePanesSession(t *testing.T) {
	f := newFixture(t)
	f.renameSession(t, "feat-session")
	f.register(t, paneQid(t, "p1"), "%1", "@1")
	f.set(t, paneQid(t, "p1"), NeedsYou, ReasonApproval)
	q, err := Queue(f.st)
	if err != nil {
		t.Fatal(err)
	}
	if len(q) != 1 || q[0].Session != "feat-session" {
		t.Errorf("queue = %+v, want the session feat-session", q)
	}
}

// A setup window reports for a pane nothing registered yet while a hook
// registers it, each from its own process with its own connection.
func TestSetAndRegisterOfANewPaneAtOnceLeaveOneRow(t *testing.T) {
	f := newFixture(t)
	other, err := sqlite.Open(f.st.Path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { other.Close() })

	const rounds = 20
	for i := range rounds {
		id := qidtest.ID[qid.Pane](uint64(100 + i))
		run := f.setupRun(t, id)
		start := make(chan struct{})
		var setErr, registerErr error
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			_, setErr = Set(f.st, Change{PaneID: id, SessionID: f.ws.TaskID.Qid(), TmuxPane: "%1", Window: "@1",
				Status: Working, Source: SourceSetup, SetupRunID: run})
		}()
		go func() {
			defer wg.Done()
			<-start
			registerErr = pane.Register(other, pane.Pane{ID: id, SessionID: f.ws.TaskID.Qid(), TmuxPane: "%2", Window: "@1"})
		}()
		close(start)
		wg.Wait()
		if setErr != nil || registerErr != nil {
			t.Fatalf("round %d: Set: %v; Register: %v", i, setErr, registerErr)
		}
	}

	var n, created, inSession int
	if err := f.st.DB.QueryRow(`SELECT COUNT(*), COUNT(created_at), COUNT(*) FILTER (WHERE session_id = ?) FROM pane`,
		f.ws.TaskID).Scan(&n, &created, &inSession); err != nil {
		t.Fatal(err)
	}
	if n != rounds || created != rounds || inSession != rounds {
		t.Errorf("%d pane rows, %d with a creation time, %d in the session; want %d each", n, created, inSession, rounds)
	}
}

func TestRankOrdersByUrgency(t *testing.T) {
	for i, s := range []Status{NeedsYou, Done, Working, Idle, None} {
		if got := Rank(s); got != i {
			t.Errorf("Rank(%q) = %d, want %d", s, got, i)
		}
	}
}

func TestBefore(t *testing.T) {
	older := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	newer := older.Add(time.Hour)
	for _, c := range []struct {
		name   string
		a      Status
		aSince time.Time
		b      Status
		bSince time.Time
		want   bool
	}{
		{"needs you before done", NeedsYou, newer, Done, older, true},
		{"done after needs you", Done, older, NeedsYou, newer, false},
		{"two needs you: the older first", NeedsYou, older, NeedsYou, newer, true},
		{"two needs you: the newer after", NeedsYou, newer, NeedsYou, older, false},
		{"two working: the newer first", Working, newer, Working, older, true},
		{"two working: the older after", Working, older, Working, newer, false},
		{"equal status and time", Done, older, Done, older, false},
	} {
		if got := Before(c.a, c.aSince, c.b, c.bSince); got != c.want {
			t.Errorf("%s: Before = %v, want %v", c.name, got, c.want)
		}
	}
}

// Reporting is the placed panes with a status, in registration order: a
// setup window among them, with no agent.
func TestReportingSkipsUnplacedAndSilentPanes(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneQid(t, "a"), "%1", "@1") // placed, with a status
	f.register(t, paneQid(t, "b"), "%2", "@1") // placed, no status
	f.register(t, paneQid(t, "c"), "%4", "@1") // not placed (below), with a status
	f.register(t, paneQid(t, "s1"), "%3", "@2")
	f.set(t, paneQid(t, "a"), Working, "")
	f.start(t, paneQid(t, "b"), agent.SourceStartup)
	f.set(t, paneQid(t, "c"), Done, "")
	if err := pane.Forget(f.st, paneQid(t, "c")); err != nil {
		t.Fatal(err)
	}
	run := f.setupRun(t, paneQid(t, "s1"))
	if _, err := Set(f.st, Change{PaneID: paneQid(t, "s1"), Status: Working, Agent: "setup", Source: SourceSetup, SetupRunID: run}); err != nil {
		t.Fatal(err)
	}

	got, err := Reporting(f.st.DB)
	if err != nil {
		t.Fatal(err)
	}
	var ids []pane.ID
	for _, p := range got {
		ids = append(ids, p.ID)
	}
	want := []pane.ID{paneQid(t, "a"), paneQid(t, "s1")}
	if len(ids) != len(want) || ids[0] != want[0] || ids[1] != want[1] {
		t.Fatalf("Reporting = %v, want a then s1: %v", ids, want)
	}
	if got[1].AgentID != "" || got[1].SetupRunID != run {
		t.Errorf("the setup window = %+v, want no agent and run %s", got[1], run)
	}
}

func TestPaneCarriesItsLatestAgent(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneQid(t, "p1"), "%1", "@1")
	a := agent.ID(f.start(t, paneQid(t, "p1"), agent.SourceStartup))
	if p, err := Get(f.st, paneQid(t, "p1")); err != nil || p.AgentID != a {
		t.Fatalf("Get(p1) = %+v, %v; want agent %s", p, err, a)
	}
	if err := agent.End(f.st, paneQid(t, "p1"), time.Now()); err != nil {
		t.Fatal(err)
	}
	if p, err := Get(f.st, paneQid(t, "p1")); err != nil || p.AgentID != a {
		t.Errorf("after it ended, Get(p1) = %+v, %v; want still agent %s", p, err, a)
	}
	if p, err := ByTmuxPane(f.st, "%1"); err != nil || p.AgentID != a {
		t.Errorf("ByTmuxPane(%%1) = %+v, %v; want agent %s", p, err, a)
	}
}

// statusChanged reads the status.changed events in seq order.
func (f *fixture) statusChanged(t *testing.T) []log.Envelope {
	t.Helper()
	all, err := log.After(f.st.DB, 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	var out []log.Envelope
	for _, e := range all {
		if e.Type == Changed {
			out = append(out, e)
		}
	}
	return out
}

// setAt reports a status from the pane's agent with the hook's time.
func (f *fixture) setAt(t *testing.T, id pane.ID, s Status, at time.Time) bool {
	t.Helper()
	applied, err := Set(f.st, Change{PaneID: id, Status: s, Agent: "claude", Source: SourceHook, At: at})
	if err != nil {
		t.Fatal(err)
	}
	return applied
}

func (f *fixture) count(t *testing.T, table string) int {
	t.Helper()
	var n int
	if err := f.st.DB.QueryRow(`SELECT count(*) FROM ` + table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// A hook that arrives late, from the spool, says what was true before the
// status the pane has now. It changes nothing: not the status, not the
// pane's place, and it records no event.
func TestAnOlderHookNeverOverwritesANewerStatus(t *testing.T) {
	f := newFixture(t)
	p1 := paneQid(t, "p1")
	f.register(t, p1, "%1", "@1")
	f.start(t, p1, agent.SourceHook)
	at := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)

	if !f.setAt(t, p1, Working, at) {
		t.Fatal("working at t didn't apply")
	}
	applied, err := Set(f.st, Change{PaneID: p1, TmuxPane: "%7", Window: "@7", Status: Done, Agent: "claude",
		Source: SourceHook, Notify: true, At: at.Add(-time.Second)})
	if err != nil || applied {
		t.Errorf("done at t-1s: Set = %v, %v; want not applied, no error", applied, err)
	}

	p, err := Get(f.st, p1)
	if err != nil {
		t.Fatal(err)
	}
	if p.Status != Working || !p.StatusSince.Equal(at) {
		t.Errorf("status = %q since %v, want working since %v", p.Status, p.StatusSince, at)
	}
	if p.TmuxPane != "%1" || p.Window != "@1" {
		t.Errorf("place = %s %s, want %%1 @1: an older change moves nothing", p.TmuxPane, p.Window)
	}
	if got := f.statusChanged(t); len(got) != 1 {
		t.Errorf("status.changed events = %d, want only working's", len(got))
	}
	if n := f.count(t, "status_history"); n != 1 {
		t.Errorf("status_history rows = %d, want 1", n)
	}
	if n := f.count(t, "pending_notification"); n != 0 {
		t.Errorf("pending_notification rows = %d, want 0", n)
	}
}

// Two hooks in one millisecond keep their order of arrival: a change as
// old as the status applies.
func TestASameTimeChangeApplies(t *testing.T) {
	f := newFixture(t)
	p1 := paneQid(t, "p1")
	f.register(t, p1, "%1", "@1")
	f.start(t, p1, agent.SourceHook)
	at := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)

	f.setAt(t, p1, Working, at)
	if !f.setAt(t, p1, Done, at) {
		t.Error("done at the same time as working didn't apply")
	}
	if p, _ := Get(f.st, p1); p.Status != Done {
		t.Errorf("status = %q, want done", p.Status)
	}
	if got := f.statusChanged(t); len(got) != 2 {
		t.Errorf("status.changed events = %d, want 2", len(got))
	}
}

// A status's since, its history row and its event all carry the time the
// change happened, not the time it was applied. A change with no time is
// stamped now.
func TestSinceIsTheChangesTime(t *testing.T) {
	f := newFixture(t)
	p1 := paneQid(t, "p1")
	f.register(t, p1, "%1", "@1")
	f.start(t, p1, agent.SourceHook)
	at := time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC) // before now, so the change stamped now is newer

	f.setAt(t, p1, Working, at)
	if p, _ := Get(f.st, p1); !p.StatusSince.Equal(at) {
		t.Errorf("since = %v, want %v", p.StatusSince, at)
	}
	if ev := f.events(t, p1); len(ev) != 1 || !ev[0].At.Equal(at) {
		t.Errorf("history = %+v, want one row at %v", ev, at)
	}
	if got := f.statusChanged(t); len(got) != 1 || !got[0].ProducedAt.Equal(at) {
		t.Errorf("status.changed = %+v, want one produced at %v", got, at)
	}

	before := time.Now()
	f.setAt(t, p1, Done, time.Time{})
	if p, _ := Get(f.st, p1); p.StatusSince.Before(before) {
		t.Errorf("with no time, since = %v, want now (not before %v)", p.StatusSince, before)
	}
}

func TestAChangeRecordsStatusChanged(t *testing.T) {
	f := newFixture(t)
	p1 := paneQid(t, "p1")
	f.register(t, p1, "%1", "@1")
	a := f.start(t, p1, agent.SourceHook)
	at := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)

	f.setAt(t, p1, Working, at)
	if _, err := Set(f.st, Change{PaneID: p1, Status: NeedsYou, Reason: ReasonApproval, Agent: "claude", Source: SourceHook,
		Notify: true, At: at.Add(time.Second)}); err != nil {
		t.Fatal(err)
	}
	if applied, err := Set(f.st, Change{PaneID: p1, Status: NeedsYou, Reason: ReasonApproval, Agent: "claude",
		Source: SourceHook, At: at.Add(2 * time.Second)}); err != nil || applied { // the same status: no event
		t.Fatalf("the same status again: Set = %v, %v", applied, err)
	}
	if _, err := Seen(f.st, p1); err != nil { // needs you stays: no change
		t.Fatal(err)
	}

	got := f.statusChanged(t)
	if len(got) != 2 {
		t.Fatalf("status.changed events = %d, want 2: %+v", len(got), got)
	}
	payload := func(e log.Envelope) map[string]any {
		t.Helper()
		var m map[string]any
		if err := json.Unmarshal(e.Payload, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	first := map[string]any{"pane_id": string(p1), "agent_id": a, "from": "", "to": "working", "reason": "",
		"source": "hook", "notify": false}
	if m := payload(got[0]); !reflect.DeepEqual(m, first) {
		t.Errorf("first payload = %v, want %v", m, first)
	}
	second := map[string]any{"pane_id": string(p1), "agent_id": a, "from": "working", "to": "needs_you",
		"reason": "approval", "source": "hook", "notify": true}
	if m := payload(got[1]); !reflect.DeepEqual(m, second) {
		t.Errorf("second payload = %v, want %v", m, second)
	}
	if got[1].PartitionKey != a {
		t.Errorf("partition key = %q, want the agent's id %q", got[1].PartitionKey, a)
	}
	if !got[1].ProducedAt.Equal(at.Add(time.Second)) {
		t.Errorf("produced at %v, want %v", got[1].ProducedAt, at.Add(time.Second))
	}
	if want := (log.Source{Kind: "agent", AgentID: a, Pane: string(p1)}); got[1].Source != want {
		t.Errorf("source = %+v, want %+v", got[1].Source, want)
	}

	// A setup run's status is keyed by the run.
	s1 := paneQid(t, "s1")
	f.register(t, s1, "%2", "@2")
	run := f.setupRun(t, s1)
	if _, err := Set(f.st, Change{PaneID: s1, Status: NeedsYou, Reason: ReasonSetupFailed, Agent: "setup",
		Source: SourceSetup, SetupRunID: run, Notify: true}); err != nil {
		t.Fatal(err)
	}
	got = f.statusChanged(t)
	if len(got) != 3 {
		t.Fatalf("status.changed events = %d, want 3", len(got))
	}
	setup := map[string]any{"pane_id": string(s1), "setup_run": string(run), "from": "", "to": "needs_you",
		"reason": "setup failed", "source": "setup", "notify": true}
	if m := payload(got[2]); !reflect.DeepEqual(m, setup) {
		t.Errorf("setup payload = %v, want %v", m, setup)
	}
	if want := string(run); got[2].PartitionKey != want {
		t.Errorf("setup partition key = %q, want the run's id %q", got[2].PartitionKey, want)
	}
	if want := (log.Source{Kind: "system", Pane: string(s1)}); got[2].Source != want {
		t.Errorf("setup source = %+v, want %+v", got[2].Source, want)
	}
}

// The event goes with the change: a change that fails to commit records
// none, and one that commits records exactly one.
func TestAStatusAndItsEventCommitTogether(t *testing.T) {
	f := newFixture(t)
	p1 := paneQid(t, "p1")
	f.register(t, p1, "%1", "@1")
	f.start(t, p1, agent.SourceHook)
	if _, err := f.st.DB.Exec(`CREATE TRIGGER no_history BEFORE INSERT ON status_history BEGIN SELECT RAISE(ABORT, 'no'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := Set(f.st, Change{PaneID: p1, Status: Working, Agent: "claude", Source: SourceHook}); err == nil {
		t.Fatal("Set succeeded with status_history refusing rows")
	}
	if got := f.statusChanged(t); len(got) != 0 {
		t.Errorf("status.changed events = %d after a failed change, want 0", len(got))
	}
}

// A None change deletes the status row, so nothing stored holds its time.
// A change older than it still doesn't bring a status back: the owner's
// last change in the history is newer.
func TestALateChangeAfterNoneBringsNoStatusBack(t *testing.T) {
	f := newFixture(t)
	p1 := paneQid(t, "p1")
	f.register(t, p1, "%1", "@1")
	f.start(t, p1, agent.SourceHook)
	at := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)

	f.setAt(t, p1, Working, at)
	if !f.setAt(t, p1, None, at.Add(2*time.Second)) {
		t.Fatal("none at t+2s didn't apply")
	}
	if f.setAt(t, p1, Working, at.Add(time.Second)) {
		t.Error("working at t+1s, after none at t+2s, applied")
	}
	if p, _ := Get(f.st, p1); p.Status != None {
		t.Errorf("status = %q, want none", p.Status)
	}
	if f.setAt(t, p1, Working, at.Add(3*time.Second)); func() bool { p, _ := Get(f.st, p1); return p.Status != Working }() {
		t.Error("working at t+3s, after none at t+2s, didn't apply")
	}
}

// A change with no time is a local write, as of now: it always applies,
// even when the stored since is ahead of this machine's clock (the clock
// stepped back, or a hook's was ahead).
func TestAChangeWithNoTimeAlwaysApplies(t *testing.T) {
	f := newFixture(t)
	p1 := paneQid(t, "p1")
	f.register(t, p1, "%1", "@1")
	f.start(t, p1, agent.SourceHook)
	ahead := time.Now().Add(time.Hour)

	f.setAt(t, p1, Working, ahead)
	if !f.setAt(t, p1, Done, time.Time{}) {
		t.Error("a change with no time, behind a since ahead of the clock, didn't apply")
	}
	if p, _ := Get(f.st, p1); p.Status != Done {
		t.Errorf("status = %q, want done", p.Status)
	}
}

// SetIn is Set inside the caller's transaction: it commits nothing, and
// what it writes goes with the transaction.
func TestSetInWritesInTheCallersTransaction(t *testing.T) {
	f := newFixture(t)
	p1 := paneQid(t, "p1")
	f.register(t, p1, "%1", "@1")
	f.start(t, p1, agent.SourceHook)

	tx, err := f.st.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if changed, err := SetIn(tx, Change{PaneID: p1, Status: Working, Agent: "claude", Source: SourceHook}); err != nil || !changed {
		t.Fatalf("SetIn = %v, %v", changed, err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if p, _ := Get(f.st, p1); p.Status != None {
		t.Errorf("after a rollback, status = %q, want none", p.Status)
	}
	if n := f.count(t, "event"); n != 0 {
		t.Errorf("after a rollback, %d events, want none", n)
	}
}

// A change that says who made it records that as its event's source: a
// hook's envelope names its agent's task as well as its pane.
func TestAChangeRecordsWhoItSaysMadeIt(t *testing.T) {
	f := newFixture(t)
	p1 := paneQid(t, "p1")
	f.register(t, p1, "%1", "@1")
	id := f.start(t, p1, agent.SourceHook)
	by := log.Source{Kind: "agent", TaskID: string(f.ws.TaskID), Task: "feat", Pane: string(p1)}
	if _, err := Set(f.st, Change{PaneID: p1, Status: Working, Agent: "claude", Source: SourceHook, By: &by}); err != nil {
		t.Fatal(err)
	}
	got := f.statusChanged(t)
	if len(got) != 1 {
		t.Fatalf("status.changed events = %d, want 1", len(got))
	}
	want := by
	want.AgentID = id // the status's owner, filled in
	if got[0].Source != want {
		t.Errorf("source = %+v, want %+v", got[0].Source, want)
	}
}

// The status bar's text: each session's icon, a count when more than one
// pane waits, and at most five sessions, then how many more.
func TestLineRendersTheQueue(t *testing.T) {
	if got := Line(nil); got != "" {
		t.Errorf("empty queue = %q, want nothing", got)
	}
	q := []Entry{{Session: "a", Status: NeedsYou, Count: 2}, {Session: "b", Status: Done, Count: 1}}
	want := Icon(NeedsYou, "") + "#[fg=colour245]2#[default] a  " + Icon(Done, "") + " b  "
	if got := Line(q); got != want {
		t.Errorf("Line = %q, want %q", got, want)
	}
	var seven []Entry
	for _, s := range []string{"a", "b", "c", "d", "e", "f", "g"} {
		seven = append(seven, Entry{Session: s, Status: Done, Count: 1})
	}
	if got := Line(seven); !strings.HasSuffix(got, Icon(Done, "")+" e  #[dim]+2#[default]  ") || strings.Contains(got, " f") {
		t.Errorf("Line of seven = %q, want five and +2", got)
	}
}

// insertRun records setup run id of the fixture's worktree at place seq,
// started at at, in pane paneID.
func (f *fixture) insertRun(t *testing.T, id qid.Of[qid.SetupRun], seq int, at time.Time, paneID pane.ID) {
	t.Helper()
	if _, err := f.st.DB.Exec(`INSERT INTO setup_run (id, display_id, seq, worktree_id, started_at, log_path, pane_id)
		VALUES (?, ?, ?, ?, ?, '/setup.log', ?)`, id, id.DisplayID(), seq, f.ws.ID, sqlite.Stamp(at), paneID); err != nil {
		t.Fatal(err)
	}
}

// Two runs begun in one millisecond: the later one, by seq, is the run a
// setup window shows and explains, though its qid sorts first, and
// clearing the runs before it keeps its status (F2).
func TestTheLaterRunOfOneMillisecondIsTheWindows(t *testing.T) {
	f := newFixture(t)
	s := paneQid(t, "s1")
	f.register(t, s, "%2", "@2")
	at := time.Date(2026, 3, 12, 10, 0, 0, 0, time.UTC)
	first, second := qid.FromSeq[qid.SetupRun](1<<39, at), qid.FromSeq[qid.SetupRun](7, at)
	f.insertRun(t, first, 1, at, s)
	f.insertRun(t, second, 2, at, s)
	for _, c := range []struct {
		run    qid.Of[qid.SetupRun]
		status Status
	}{{first, NeedsYou}, {second, Working}} {
		if _, err := Set(f.st, Change{PaneID: s, Status: c.status, Agent: "setup", Source: SourceSetup, SetupRunID: c.run.Qid()}); err != nil {
			t.Fatal(err)
		}
	}
	if p, err := Get(f.st, s); err != nil || p == nil || p.SetupRunID != second.Qid() || p.Status != Working {
		t.Errorf("the window = %+v, %v; want run %s working", p, err, second)
	}
	if ev, err := Events(f.st, s, 10); err != nil || len(ev) != 1 || ev[0].To != Working {
		t.Errorf("the window's events = %+v, %v; want the later run's one", ev, err)
	}
	if err := ClearEarlierRuns(f.st, second.Qid()); err != nil {
		t.Fatal(err)
	}
	for run, want := range map[qid.Of[qid.SetupRun]]int{first: 0, second: 1} {
		var n int
		if err := f.st.DB.QueryRow(`SELECT COUNT(*) FROM status WHERE setup_run_id = ?`, run).Scan(&n); err != nil || n != want {
			t.Errorf("run %s's statuses = %d, %v; want %d", run, n, err, want)
		}
	}
}
