package status

import (
	"reflect"
	"testing"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-status/status/internal/db"
	"wisp/lib/gateway/sqlite"
)

// at is a time as sqlite.Stamp writes it, so it reads back equal.
func at(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// An agent's status with every column it can have set, and a setup run's
// with its reason NULL, read back as what was written. A status has exactly
// one owner, so the other owner column is NULL in each.
func TestCodecStatusRoundTrips(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneQid(t, "p1"), "%1", "@1")
	a := agent.ID(f.start(t, paneQid(t, "p1"), agent.SourceStartup))
	run := f.setupRun(t, paneQid(t, "s1"))
	q := db.New(f.st.DB)
	cases := []struct {
		name string
		r    record
	}{
		{"every column set", record{owner: owner{agentID: a}, status: NeedsYou, reason: ReasonApproval,
			since: at(t, "2026-12-10T20:00:00.123456789Z"), seen: false}},
		{"reason NULL", record{owner: owner{runID: run}, status: Working,
			since: at(t, "2026-12-10T21:00:00.000000001Z"), seen: true}},
	}
	for _, c := range cases {
		if err := q.InsertStatus(background, insertParams(c.r)); err != nil {
			t.Fatalf("%s: insert: %v", c.name, err)
		}
		row, err := c.r.owner.read(q)
		if err != nil {
			t.Fatalf("%s: read: %v", c.name, err)
		}
		if got := fromStatusRow(row); !reflect.DeepEqual(got, c.r) {
			t.Errorf("%s: read back %+v\nwant %+v", c.name, got, c.r)
		}
	}
	var reason, agentID *string
	if err := f.st.DB.QueryRow(`SELECT reason, agent_id FROM status WHERE setup_run_id = ?`, run).Scan(&reason, &agentID); err != nil {
		t.Fatal(err)
	}
	if reason != nil || agentID != nil {
		t.Errorf("a run's status without a reason stored reason %v, agent %v; want NULL, NULL", reason, agentID)
	}

	// An update writes the new value to its owner's row, and a reason
	// cleared is NULL again.
	next := record{owner: owner{agentID: a}, status: Done, since: at(t, "2026-12-10T22:00:00Z"), seen: false}
	if err := next.owner.update(q, next); err != nil {
		t.Fatal(err)
	}
	row, err := next.owner.read(q)
	if err != nil {
		t.Fatal(err)
	}
	if got := fromStatusRow(row); !reflect.DeepEqual(got, next) {
		t.Errorf("after update read back %+v\nwant %+v", got, next)
	}
	upd := record{owner: owner{runID: run}, status: NeedsYou, reason: ReasonSetupFailed, since: at(t, "2026-12-10T23:00:00Z"), seen: true}
	if err := upd.owner.update(q, upd); err != nil {
		t.Fatal(err)
	}
	if row, err := upd.owner.read(q); err != nil || !reflect.DeepEqual(fromStatusRow(row), upd) {
		t.Errorf("run's status after update = %+v, %v; want %+v", fromStatusRow(row), err, upd)
	}
}

// A history row with every column the codec writes set, a setup run's row,
// and one with every nullable column NULL but the agent it is read by, read
// back as what was written.
func TestCodecStatusHistoryRoundTrips(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneQid(t, "p1"), "%1", "@1")
	q := db.New(f.st.DB)
	a1, a2 := qidtest.ID[qid.Agent](1), qidtest.ID[qid.Agent](2)
	full := Event{PaneID: paneQid(t, "p1"), At: at(t, "2026-12-10T20:00:00.123456789Z"),
		From: Working, To: NeedsYou, Reason: ReasonQuestion, Source: SourceHook}
	setup := Event{PaneID: paneQid(t, "s1"), At: at(t, "2026-12-10T20:01:00Z"), To: Working, Source: SourceSetup}
	sparse := Event{At: at(t, "2026-12-10T20:02:00Z"), Source: SourceCheck}
	run7 := qidtest.ID[qid.SetupRun](7).Qid()
	for _, w := range []struct {
		o owner
		e Event
	}{{owner{agentID: a1}, full}, {owner{runID: run7}, setup}, {owner{agentID: a2}, sparse}} {
		if err := q.InsertHistory(background, historyParams(w.o, w.e)); err != nil {
			t.Fatal(err)
		}
	}

	read := func(name string, rows []db.StatusHistory, err error, want Event) {
		t.Helper()
		if err != nil || len(rows) != 1 {
			t.Fatalf("%s: %d rows, %v; want one", name, len(rows), err)
		}
		if got := fromHistoryRow(rows[0]); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: read back %+v\nwant %+v", name, got, want)
		}
	}
	rows, err := q.HistoryOfAgent(background, db.HistoryOfAgentParams{AgentID: sqlite.Value(string(a1)), MaxRows: 10})
	read("every column set", rows, err, full)
	rows, err = q.HistoryOfRun(background, db.HistoryOfRunParams{SetupRunID: sqlite.Value(string(run7)), PaneID: sqlite.Value(string(paneQid(t, "s1"))), MaxRows: 10})
	read("a setup run's row", rows, err, setup)
	rows, err = q.HistoryOfAgent(background, db.HistoryOfAgentParams{AgentID: sqlite.Value(string(a2)), MaxRows: 10})
	read("every nullable column NULL", rows, err, sparse)

	// The full row names its pane's session, and leaves the run NULL.
	var task, run *string
	if err := f.st.DB.QueryRow(`SELECT task, setup_run_id FROM status_history WHERE agent_id = ?`, string(a1)).Scan(&task, &run); err != nil {
		t.Fatal(err)
	}
	if task == nil || *task != f.ws.TaskName || run != nil {
		t.Errorf("full row stored task %v, run %v; want %q, NULL", task, run, f.ws.TaskName)
	}
	// The sparse row stores NULL, not "", in every nullable column but its agent.
	var n int
	if err := f.st.DB.QueryRow(`SELECT COUNT(*) FROM status_history WHERE agent_id = ? AND setup_run_id IS NULL
		AND pane_id IS NULL AND task IS NULL AND from_status IS NULL AND to_status IS NULL AND reason IS NULL`,
		string(a2)).Scan(&n); err != nil || n != 1 {
		t.Errorf("sparse row with NULLs: %d rows, %v; want 1", n, err)
	}
}

// A history row outlives its agent: status_history has no reference to the
// agent table, so deleting an agent leaves its rows, and the pane's history
// still reads them, with their pane id.
func TestHistoryKeepsRowsOfGoneAgents(t *testing.T) {
	f := newFixture(t)
	p1 := paneQid(t, "p1")
	f.register(t, p1, "%1", "@1")
	f.set(t, p1, Working, "")
	f.set(t, p1, NeedsYou, ReasonApproval)
	a, _, err := agent.Current(f.st, p1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.DB.Exec(`DELETE FROM agent WHERE id = ?`, string(a)); err != nil {
		t.Fatal(err)
	}

	ev := f.events(t, p1)
	if len(ev) != 2 {
		t.Fatalf("events = %+v, want the gone agent's 2", ev)
	}
	if ev[0].PaneID != p1 || ev[0].To != NeedsYou || ev[0].Reason != ReasonApproval || ev[1].PaneID != p1 || ev[1].To != Working {
		t.Errorf("events = %+v, want needs you then working, in p1", ev)
	}
}

// A pane read with every column set, and one with no status (its status
// columns NULL), read back as the codec gives them.
func TestCodecPaneRoundTrips(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneQid(t, "p1"), "%1", "@1")
	f.register(t, paneQid(t, "p9"), "", "")
	f.set(t, paneQid(t, "p1"), NeedsYou, ReasonQuestion)

	p, err := Get(f.st, paneQid(t, "p1"))
	if err != nil || p == nil {
		t.Fatalf("Get(p1) = %v, %v", p, err)
	}
	if p.StatusSince.IsZero() {
		t.Fatalf("p1's since is zero")
	}
	a, _, err := agent.Current(f.st, paneQid(t, "p1"))
	if err != nil {
		t.Fatal(err)
	}
	want := &Pane{ID: paneQid(t, "p1"), SessionID: f.ws.TaskID.Qid(), TmuxPane: "%1", Window: "@1", Agent: "claude",
		Status: NeedsYou, Reason: ReasonQuestion, StatusSince: p.StatusSince, Seen: true, AgentID: a}
	if !reflect.DeepEqual(p, want) {
		t.Errorf("Get(p1) = %+v\nwant %+v", p, want)
	}

	p, err = Get(f.st, paneQid(t, "p9"))
	if err != nil || p == nil {
		t.Fatalf("Get(p9) = %v, %v", p, err)
	}
	want = &Pane{ID: paneQid(t, "p9"), SessionID: f.ws.TaskID.Qid(), Seen: true}
	if !reflect.DeepEqual(p, want) {
		t.Errorf("Get(p9) = %+v\nwant %+v", p, want)
	}
}

// An empty id or tmux pane is still a filter, as before sqlc: it matches
// no pane, rather than every pane.
func TestAnEmptyFilterMatchesNoPane(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneQid(t, "p1"), "%1", "@1")
	if p, err := Get(f.st, ""); p != nil || err != nil {
		t.Errorf("Get(\"\") = %+v, %v; want nil", p, err)
	}
	if p, err := ByTmuxPane(f.st, ""); p != nil || err != nil {
		t.Errorf("ByTmuxPane(\"\") = %+v, %v; want nil", p, err)
	}
	if ps, err := SessionPanes(f.st, ""); len(ps) != 0 || err != nil {
		t.Errorf("SessionPanes(\"\") = %+v, %v; want none", ps, err)
	}
	if icon, err := WindowIcon(f.st, ""); icon != "" || err != nil {
		t.Errorf("WindowIcon(\"\") = %q, %v; want none", icon, err)
	}
}

// LastUsed is the newest hook or focus row of a pane; the check's rows
// don't count, and a pane with none was never used.
func TestLastUsedIsTheNewestHookOrFocus(t *testing.T) {
	f := newFixture(t)
	p1 := paneQid(t, "p1")
	if got := LastUsed(f.st, p1); !got.IsZero() {
		t.Errorf("LastUsed of a pane with no history = %v, want zero", got)
	}
	q := db.New(f.st.DB)
	o := owner{agentID: qidtest.ID[qid.Agent](1)}
	for _, e := range []Event{
		{PaneID: p1, At: at(t, "2026-12-10T20:00:00Z"), To: Working, Source: SourceHook},
		{PaneID: p1, At: at(t, "2026-12-10T20:05:00Z"), To: Idle, Source: SourceFocus},
		{PaneID: p1, At: at(t, "2026-12-10T20:09:00Z"), To: Done, Source: SourceCheck},
		{PaneID: paneQid(t, "p9"), At: at(t, "2026-12-10T20:10:00Z"), To: Working, Source: SourceHook},
	} {
		if err := q.InsertHistory(background, historyParams(o, e)); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := LastUsed(f.st, p1), at(t, "2026-12-10T20:05:00Z"); !got.Equal(want) {
		t.Errorf("LastUsed = %v, want %v", got, want)
	}
}

// A setup window's history is its newest run's, by seq, the run whose
// status it shows, even when an earlier run has a later started_at.
func TestASetupWindowsHistoryIsTheRunItShows(t *testing.T) {
	f := newFixture(t)
	s1 := paneQid(t, "s1")
	f.register(t, s1, "%3", "@3")
	older := f.setupRun(t, s1)
	newer := f.setupRun(t, s1)
	if _, err := f.st.DB.Exec(`UPDATE setup_run SET started_at = ? WHERE id = ?`, sqlite.Stamp(time.Now().Add(time.Hour)), older); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		run qid.Qid
		s   Status
	}{{older, NeedsYou}, {newer, Working}} {
		if _, err := Set(f.st, Change{PaneID: s1, Status: c.s, Source: SourceSetup, SetupRunID: c.run}); err != nil {
			t.Fatal(err)
		}
	}
	if p, _ := Get(f.st, s1); p == nil || p.SetupRunID != newer || p.Status != Working {
		t.Fatalf("Get(s1) = %+v, want run %s working", p, newer)
	}
	if ev := f.events(t, s1); len(ev) != 1 || ev[0].To != Working {
		t.Errorf("events = %+v, want run %s's working", ev, newer)
	}
}

// Status's copies of agent's latest-agent subquery (in Panes and
// LatestAgentOfPane) pick, for each pane, the agent domain-agent's
// TestLatestAgentOfAPane expects from the same agents: the open one, else
// the one that ended last, then the one that started last, then the one
// recorded last.
func TestStatusPicksAgentsLatestAgent(t *testing.T) {
	f := newFixture(t)
	for _, l := range []string{"a", "b", "c", "o1"} {
		f.register(t, paneQid(t, l), "", "")
	}
	insert := func(n uint64, label, harness, started, ended string) agent.ID {
		t.Helper()
		id := qidtest.ID[qid.Agent](n)
		if _, err := f.st.DB.Exec(`INSERT INTO agent (id, display_id, task_id, pane_id, harness, started_at, ended_at)
			VALUES (?, ?, ?, ?, ?, ?, NULLIF(?, ''))`, string(id), id.DisplayID(), string(f.ws.TaskID), string(paneQid(t, label)),
			harness, started, ended); err != nil {
			t.Fatal(err)
		}
		if err := db.New(f.st.DB).InsertHistory(background, historyParams(owner{agentID: id},
			Event{PaneID: paneQid(t, label), At: at(t, started), To: Working, Reason: harness, Source: SourceHook})); err != nil {
			t.Fatal(err)
		}
		return id
	}
	const t1, t2, t3, t4, t5 = "2026-12-10T01:00:00Z", "2026-12-10T02:00:00Z", "2026-12-10T03:00:00Z", "2026-12-10T04:00:00Z", "2026-12-10T05:00:00Z"
	// a: the open agent, though another started after it.
	insert(1, "a", "a-ended", t2, t3)
	insert(2, "a", "a-open", t1, "")
	// b: none open; the one that ended last, though it started first.
	insert(3, "b", "b-ended-last", t1, t4)
	insert(4, "b", "b-ended-first", t2, t3)
	// c: ended together; the one that started last.
	insert(5, "c", "c-started-last", t2, t5)
	insert(6, "c", "c-started-first", t1, t5)
	// o1: ended and started together; the one recorded last.
	insert(7, "o1", "o1-first", t1, t5)
	insert(8, "o1", "o1-last", t1, t5)

	for label, want := range map[string]string{"a": "a-open", "b": "b-ended-last", "c": "c-started-last", "o1": "o1-last"} {
		p, err := Get(f.st, paneQid(t, label))
		if err != nil || p == nil || p.Agent != want {
			t.Errorf("Get(%s).Agent = %+v, %v; want %s", label, p, err, want)
		}
		ev := f.events(t, paneQid(t, label))
		if len(ev) != 1 || ev[0].Reason != want {
			t.Errorf("Events(%s) = %+v; want %s's row", label, ev, want)
		}
	}
}
