package notify

import (
	"context"
	"database/sql"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-agent/conversation"
	"wisp/lib/domain-platform-events/consumer"
	"wisp/lib/domain-platform-events/log"
	"wisp/lib/domain-platform-notification/channel"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-session/session"
	"wisp/lib/domain-status/status"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-task/task/tasktest"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/sqlite/sqlitetest"
)

// requested is every note notification.requested asked for, in order.
func (f *fixture) requested(t *testing.T) []channel.Note {
	t.Helper()
	evs, err := log.After(f.st.DB, 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	var out []channel.Note
	for _, e := range evs {
		if e.Type != channel.Requested {
			continue
		}
		n, err := channel.NoteOf(e)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, n)
	}
	return out
}

// lookAt is a Look for a pane in the session named session, which you are
// or aren't looking at.
func lookAt(session string, looking bool) Look {
	return func(string) (string, bool, error) { return session, looking, nil }
}

type fixture struct {
	path string
	st   *sqlite.Store
	ws   *task.Worktree
	disp *consumer.Dispatcher // runs the status/notify consumer alone
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{path: filepath.Join(t.TempDir(), "ws.db")}
	f.st = f.open(t)
	f.disp = consumer.NewDispatcher(f.st, []consumer.Consumer{Consumer()}, nil, func(format string, args ...any) { t.Errorf(format, args...) })
	if err := f.disp.PlaceNew(); err != nil {
		t.Fatal(err)
	}
	f.ws = &task.Worktree{Name: "feat", Repo: "github.com/acme/backend", RepoName: "backend", Path: t.TempDir()}
	tasktest.MustAddOldLayout(t, f.st, f.ws)
	if _, err := session.Create(f.st.DB, f.ws.TaskID.Qid(), f.ws.Qualified()); err != nil {
		t.Fatal(err)
	}
	return f
}

// open opens another store on the fixture's database file.
func (f *fixture) open(t *testing.T) *sqlite.Store {
	t.Helper()
	st, err := sqlite.Open(f.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// pane registers pane n of the fixture's session at tmux pane %N.
func (f *fixture) pane(t *testing.T, n uint64, tmuxPane string) pane.ID {
	t.Helper()
	id := qidtest.ID[qid.Pane](n)
	if err := pane.Register(f.st, pane.Pane{ID: id, SessionID: f.ws.TaskID.Qid(), TmuxPane: tmuxPane, Window: "@1"}); err != nil {
		t.Fatal(err)
	}
	return id
}

// say reports a status from the pane's agent, starting one if it has none,
// and returns the status's since.
func (f *fixture) say(t *testing.T, id pane.ID, s status.Status, reason string) time.Time {
	t.Helper()
	if _, err := agent.Start(f.st, id, f.ws.TaskID.Qid(), "claude", agent.SourceHook, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := status.Set(f.st, status.Change{PaneID: id, Status: s, Reason: reason, Agent: "claude", Source: status.SourceHook, Notify: true}); err != nil {
		t.Fatal(err)
	}
	return f.since(t, id)
}

func (f *fixture) since(t *testing.T, id pane.ID) time.Time {
	t.Helper()
	p, err := status.Get(f.st, id)
	if err != nil || p == nil {
		t.Fatalf("status.Get = %v, %v", p, err)
	}
	return p.StatusSince
}

// schedule runs the status/notify consumer over the status changes since
// it last ran: it schedules the notes they owe.
func (f *fixture) schedule(t *testing.T) {
	t.Helper()
	f.disp.Pass(context.Background())
	if got := f.disp.Failing(); len(got) != 0 {
		t.Fatalf("the consumer is failing: %+v", got)
	}
}

func (f *fixture) deliver(t *testing.T, now time.Time, look Look) {
	t.Helper()
	if _, err := Deliver(f.st, now, look); err != nil {
		t.Fatal(err)
	}
}

// pendingRow is a pending_notification row as stored.
type pendingRow struct {
	agentID sql.NullString
	runID   sql.NullString
	paneID  string
	since   string
	due     string
}

func (f *fixture) pending(t *testing.T) []pendingRow {
	t.Helper()
	rows, err := f.st.DB.Query(`SELECT agent_id, setup_run_id, pane_id, status_since, due_at FROM pending_notification ORDER BY rowid`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []pendingRow
	for rows.Next() {
		var r pendingRow
		if err := rows.Scan(&r.agentID, &r.runID, &r.paneID, &r.since, &r.due); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// mustBePending fails the test unless exactly one row is pending.
func (f *fixture) mustBePending(t *testing.T) pendingRow {
	t.Helper()
	rows := f.pending(t)
	if len(rows) != 1 {
		t.Fatalf("pending rows = %+v, want one", rows)
	}
	return rows[0]
}

func (f *fixture) wantNothingPending(t *testing.T) {
	t.Helper()
	if rows := f.pending(t); len(rows) != 0 {
		t.Errorf("pending rows = %+v, want none", rows)
	}
}

func (f *fixture) wantNoNotes(t *testing.T) {
	t.Helper()
	if got := f.requested(t); len(got) != 0 {
		t.Errorf("notes = %+v, want none", got)
	}
}

func TestDeliverWaitsTwoSeconds(t *testing.T) {
	f := newFixture(t)
	id := f.pane(t, 1, "%3")
	since := f.say(t, id, status.NeedsYou, status.ReasonApproval)
	if err := conversation.New(f.st, id, agent.Info{SessionID: "c1", Title: "Fix login"}); err != nil {
		t.Fatal(err)
	}
	f.schedule(t)

	f.deliver(t, since.Add(1900*time.Millisecond), lookAt("feat", false))
	f.wantNoNotes(t)
	f.mustBePending(t)

	f.deliver(t, since.Add(2*time.Second), lookAt("feat", false))
	want := []channel.Note{{Title: "feat", Message: "needs you (approval) · Fix login", Mood: "needs-you", Pane: "%3"}}
	if got := f.requested(t); !reflect.DeepEqual(got, want) {
		t.Errorf("notes = %+v, want %+v", got, want)
	}
	f.wantNothingPending(t)
}

func TestANewerStatusDropsIt(t *testing.T) {
	f := newFixture(t)
	id := f.pane(t, 1, "%3")
	since := f.say(t, id, status.NeedsYou, status.ReasonApproval)
	f.schedule(t)
	f.mustBePending(t)
	f.say(t, id, status.Working, "") // in the real flow, a second later
	f.schedule(t)

	f.deliver(t, since.Add(2*time.Second), lookAt("feat", false))
	f.wantNoNotes(t)
	f.wantNothingPending(t)
}

func TestAnOlderScheduleNeverReplacesANewerOne(t *testing.T) {
	f := newFixture(t)
	id := f.pane(t, 1, "%3")
	a, err := agent.Start(f.st, id, f.ws.TaskID.Qid(), "claude", agent.SourceHook, "")
	if err != nil {
		t.Fatal(err)
	}
	s2 := time.Date(2026, 12, 11, 10, 0, 1, 0, time.UTC)
	s1 := s2.Add(-time.Second)
	if err := schedule(f.st.DB, owner{agentID: a}, id, s2); err != nil {
		t.Fatal(err)
	}
	if err := schedule(f.st.DB, owner{agentID: a}, id, s1); err != nil {
		t.Fatal(err)
	}
	row := f.mustBePending(t)
	if row.since != sqlite.Stamp(s2) || row.due != sqlite.Stamp(s2.Add(Delay)) {
		t.Errorf("row = %+v, want since %s, due %s", row, sqlite.Stamp(s2), sqlite.Stamp(s2.Add(Delay)))
	}
}

func TestTwoDeliversRequestOnce(t *testing.T) {
	f := newFixture(t)
	id := f.pane(t, 1, "%3")
	since := f.say(t, id, status.Done, "")
	f.schedule(t)
	f.mustBePending(t)

	stores := []*sqlite.Store{f.open(t), f.open(t)}
	start := make(chan struct{})
	errs := make(chan error, len(stores))
	var wg sync.WaitGroup
	for _, st := range stores {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := Deliver(st, since.Add(2*time.Second), lookAt("feat", false))
			errs <- err
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
	if got := f.requested(t); len(got) != 1 {
		t.Errorf("notes = %+v, want exactly one", got)
	}
}

func TestFocusDropsIt(t *testing.T) {
	f := newFixture(t)
	id := f.pane(t, 1, "%3")
	since := f.say(t, id, status.NeedsYou, status.ReasonQuestion)
	f.schedule(t)
	f.mustBePending(t)

	if err := Drop(f.st, id); err != nil {
		t.Fatal(err)
	}
	f.wantNothingPending(t)
	f.deliver(t, since.Add(2*time.Second), lookAt("feat", false))
	f.wantNoNotes(t)
}

func TestLookingAtThePaneDropsIt(t *testing.T) {
	f := newFixture(t)
	id := f.pane(t, 1, "%3")
	since := f.say(t, id, status.Done, "")
	f.schedule(t)
	f.mustBePending(t)

	f.deliver(t, since.Add(2*time.Second), lookAt("feat", true))
	f.wantNoNotes(t)
	f.wantNothingPending(t)
}

func TestAGonePaneIsntNotified(t *testing.T) {
	f := newFixture(t)
	id := f.pane(t, 1, "%3")
	since := f.say(t, id, status.Done, "")
	f.schedule(t)
	f.mustBePending(t)
	if err := pane.Forget(f.st, id); err != nil { // tmux lost it
		t.Fatal(err)
	}

	look := func(string) (string, bool, error) {
		t.Error("looked at a pane with no tmux pane")
		return "", false, nil
	}
	f.deliver(t, since.Add(2*time.Second), look)
	f.wantNoNotes(t)
	f.wantNothingPending(t)
}

func TestALateRowIsDroppedUndelivered(t *testing.T) {
	f := newFixture(t)
	id := f.pane(t, 1, "%3")
	since := f.say(t, id, status.Done, "")
	f.schedule(t)
	f.mustBePending(t)

	due := since.Add(Delay)
	f.deliver(t, due.Add(31*time.Second), lookAt("feat", false))
	f.wantNoNotes(t)
	f.wantNothingPending(t)
}

// setupRun records a setup run of the fixture's worktree in a setup
// window's pane, as domain-setup does, and returns its id.
func (f *fixture) setupRun(t *testing.T, paneID pane.ID) qid.Qid {
	t.Helper()
	id := qid.NewOf[qid.SetupRun](time.Now())
	if _, err := f.st.DB.Exec(`INSERT INTO setup_run (id, display_id, seq, worktree_id, started_at, log_path, pane_id)
		VALUES (?, ?, (SELECT coalesce(MAX(seq), 0) + 1 FROM setup_run), ?, ?, '/setup.log', ?)`,
		id, id.DisplayID(), f.ws.ID, sqlite.Now(), paneID); err != nil {
		t.Fatal(err)
	}
	return id.Qid()
}

func TestAFailedSetupIsNotifiedByItsRun(t *testing.T) {
	f := newFixture(t)
	id := f.pane(t, 1, "%3")
	run := f.setupRun(t, id)
	if _, err := status.Set(f.st, status.Change{PaneID: id, Status: status.NeedsYou, Reason: status.ReasonSetupFailed,
		Agent: "setup", Source: status.SourceSetup, SetupRunID: run, Notify: true}); err != nil {
		t.Fatal(err)
	}
	since := f.since(t, id)
	f.schedule(t)

	row := f.mustBePending(t)
	if row.agentID.Valid || !row.runID.Valid || row.runID.String != string(run) {
		t.Errorf("row = %+v, want setup run %s and no agent", row, run)
	}

	f.deliver(t, since.Add(Delay), lookAt("feat", false))
	want := []channel.Note{{Title: "feat", Message: "needs you (setup failed)", Mood: "failed", Pane: "%3"}}
	if got := f.requested(t); !reflect.DeepEqual(got, want) {
		t.Errorf("notes = %+v, want %+v", got, want)
	}
}

func TestOnlyANeedsYouOrDoneThatAsksIsScheduled(t *testing.T) {
	f := newFixture(t)
	id := f.pane(t, 1, "%3")
	for _, s := range []status.Status{status.Working, status.Idle} {
		f.say(t, id, s, "")
		f.schedule(t)
		f.wantNothingPending(t)
	}
	// A needs you that doesn't ask (the check's first sight of an agent).
	if _, err := status.Set(f.st, status.Change{PaneID: id, Status: status.NeedsYou, Reason: status.ReasonQuestion, Agent: "claude", Source: status.SourceCheck}); err != nil {
		t.Fatal(err)
	}
	f.schedule(t)
	f.wantNothingPending(t)
	f.say(t, id, status.NeedsYou, status.ReasonApproval)
	f.schedule(t)
	f.mustBePending(t)
}

// Only the consumer schedules: a status change schedules nothing itself,
// and the consumer schedules each change's note once, at the change's
// since, however often it runs (F11).
func TestANoteIsScheduledOnce(t *testing.T) {
	f := newFixture(t)
	id := f.pane(t, 1, "%3")
	since := f.say(t, id, status.Done, "")
	f.wantNothingPending(t)
	f.schedule(t)
	f.schedule(t)
	row := f.mustBePending(t)
	if row.since != sqlite.Stamp(since) || row.due != sqlite.Stamp(since.Add(Delay)) {
		t.Errorf("row = %+v, want since %s, due %s", row, sqlite.Stamp(since), sqlite.Stamp(since.Add(Delay)))
	}
	f.deliver(t, since.Add(Delay), lookAt("feat", false))
	f.schedule(t)
	f.deliver(t, since.Add(2*Delay), lookAt("feat", false))
	if got := f.requested(t); len(got) != 1 {
		t.Errorf("notes = %+v, want exactly one", got)
	}
}

func TestMood(t *testing.T) {
	cases := []struct {
		s      status.Status
		reason string
		want   string
	}{
		{status.Done, "", channel.MoodDone},
		{status.NeedsYou, status.ReasonApproval, channel.MoodNeedsYou},
		{status.NeedsYou, status.ReasonQuestion, channel.MoodNeedsYou},
		{status.NeedsYou, "permission", channel.MoodNeedsYou},
		{status.NeedsYou, status.ReasonFailed, channel.MoodFailed},
		{status.NeedsYou, status.ReasonFailed + ": rate_limit", channel.MoodFailed},
		{status.NeedsYou, status.ReasonSetupFailed, channel.MoodFailed},
	}
	for _, c := range cases {
		if got := Mood(c.s, c.reason); got != c.want {
			t.Errorf("Mood(%s, %q) = %q, want %q", c.s, c.reason, got, c.want)
		}
	}
}

func TestOwed(t *testing.T) {
	for s, want := range map[status.Status]bool{
		status.NeedsYou: true, status.Done: true,
		status.Working: false, status.Idle: false, status.None: false,
	} {
		if got := Owed(s); got != want {
			t.Errorf("Owed(%s) = %v, want %v", s, got, want)
		}
	}
}

// otherAgent starts an agent in a second pane and returns its id.
func (f *fixture) otherAgent(t *testing.T) agent.ID {
	t.Helper()
	other := f.pane(t, 2, "%4")
	a, err := agent.Start(f.st, other, f.ws.TaskID.Qid(), "claude", agent.SourceHook, "")
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestARowOfAnotherAgentIsntDelivered(t *testing.T) {
	f := newFixture(t)
	id := f.pane(t, 1, "%3")
	since := f.say(t, id, status.Done, "")
	// A row for the pane and its status, held by an agent that isn't the
	// pane's current one.
	if err := schedule(f.st.DB, owner{agentID: f.otherAgent(t)}, id, since); err != nil {
		t.Fatal(err)
	}
	f.mustBePending(t)

	f.deliver(t, since.Add(2*time.Second), lookAt("feat", false))
	f.wantNoNotes(t)
	f.wantNothingPending(t)
}

func TestAnOlderRunScheduleNeverReplacesANewerOne(t *testing.T) {
	f := newFixture(t)
	id := f.pane(t, 1, "%3")
	run := f.setupRun(t, id)
	s2 := time.Date(2026, 12, 11, 10, 0, 1, 0, time.UTC)
	s1 := s2.Add(-time.Second)
	for _, since := range []time.Time{s2, s1} {
		if err := schedule(f.st.DB, owner{runID: run}, id, since); err != nil {
			t.Fatal(err)
		}
	}
	row := f.mustBePending(t)
	if row.since != sqlite.Stamp(s2) || row.due != sqlite.Stamp(s2.Add(Delay)) {
		t.Errorf("row = %+v, want since %s, due %s", row, sqlite.Stamp(s2), sqlite.Stamp(s2.Add(Delay)))
	}
}

func TestDropLeavesAnotherPanesRow(t *testing.T) {
	f := newFixture(t)
	a := f.pane(t, 1, "%3")
	b := f.pane(t, 2, "%4")
	f.say(t, a, status.Done, "")
	f.say(t, b, status.Done, "")
	f.schedule(t)
	if rows := f.pending(t); len(rows) != 2 {
		t.Fatalf("pending rows = %+v, want two", rows)
	}

	if err := Drop(f.st, a); err != nil {
		t.Fatal(err)
	}
	if row := f.mustBePending(t); row.paneID != string(b) {
		t.Errorf("pending row is for pane %s, want %s", row.paneID, b)
	}
}

func TestARowWithAnUnreadableDueTimeIsReportedNotNotified(t *testing.T) {
	f := newFixture(t)
	id := f.pane(t, 1, "%3")
	since := f.say(t, id, status.Done, "")
	f.schedule(t)
	if _, err := f.st.DB.Exec(`UPDATE pending_notification SET due_at = '0 soon'`); err != nil {
		t.Fatal(err)
	}

	_, err := Deliver(f.st, since.Add(2*time.Second), lookAt("feat", false))
	if err == nil || !strings.Contains(err.Error(), "0 soon") {
		t.Errorf("Deliver error = %v, want one naming the due time %q", err, "0 soon")
	}
	f.wantNoNotes(t)
	f.wantNothingPending(t)
}

// A status.changed written before migration 23 named its setup run by the
// old integer id. Once migrated, status/notify reads the run's qid from
// it, as it reads a new one's, and the event is keyed by that qid (F3).
func TestAChangeFromBeforeMigration23IsNotifiedByItsRunsQid(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wisp.db")
	sqlitetest.At19(t, path)
	tk, wt, pn := qidtest.ID[qid.Task](1), qidtest.ID[qid.Worktree](1), qidtest.ID[qid.Pane](1)
	const started, changed = "2026-12-11T09:00:00.000000000Z", "2026-12-11T09:01:00.000000000Z"
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO task (id, display_id, name, folder, created_at) VALUES ('` + string(tk) + `', '` + tk.DisplayID() + `', 'T', '/t', '` + started + `')`,
		`INSERT INTO session (id, key, tmux_name) VALUES ('` + string(tk) + `', '` + string(tk) + `', 'T')`,
		`INSERT INTO pane (id, display_id, session_id, tmux_pane, window, created_at) VALUES ('` + string(pn) + `', '` + pn.DisplayID() + `', '` + string(tk) + `', '%3', '@1', '` + started + `')`,
		`INSERT INTO worktree (id, display_id, repo, repo_name, name, path, created_at) VALUES ('` + string(wt) + `', '` + wt.DisplayID() + `', 'github.com/acme/backend', 'backend', 'T', '/t/backend', '` + started + `')`,
		`INSERT INTO task_member (worktree_id, task_id) VALUES ('` + string(wt) + `', '` + string(tk) + `')`,
		`INSERT INTO setup_run (id, worktree_id, started_at, log_path, pane_id) VALUES (5, '` + string(wt) + `', '` + started + `', '/setup.log', '` + string(pn) + `')`,
		`INSERT INTO event (at, kind, task, actor, detail) VALUES ('` + changed + `', 'status.changed', 'T', 'system',
			'{"pane_id":"` + string(pn) + `","setup_run_id":5,"from":"working","to":"needs_you","reason":"setup failed","source":"setup","notify":true}')`,
	} {
		if _, err := old.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	old.Close()

	st, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var run, key string
	if err := st.DB.QueryRow(`SELECT id FROM setup_run WHERE seq = 5`).Scan(&run); err != nil {
		t.Fatal(err)
	}
	if err := st.DB.QueryRow(`SELECT partition_key FROM event WHERE type = ?`, status.Changed).Scan(&key); err != nil || key != run {
		t.Errorf("the change's partition key = %q, %v; want the run's qid %s", key, err, run)
	}
	// status/notify was placed before the change, as a wispd running then was.
	if _, err := st.DB.Exec(`INSERT INTO event_consumer (consumer, last_seq) VALUES (?, 0)`, ConsumerName); err != nil {
		t.Fatal(err)
	}
	disp := consumer.NewDispatcher(st, []consumer.Consumer{Consumer()}, nil, func(format string, args ...any) { t.Errorf(format, args...) })
	disp.Pass(context.Background())
	if got := disp.Failing(); len(got) != 0 {
		t.Fatalf("the consumer is failing: %+v", got)
	}
	var owner, due string
	if err := st.DB.QueryRow(`SELECT setup_run_id, due_at FROM pending_notification WHERE pane_id = ?`, pn).Scan(&owner, &due); err != nil ||
		owner != run || due != "2026-12-11T09:01:02.000000000Z" {
		t.Errorf("pending notification of run %q due %q, %v; want run %s due 2 seconds after the change", owner, due, err, run)
	}
}
