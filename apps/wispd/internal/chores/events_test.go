package chores

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-agent/turn"
	"wisp/lib/domain-platform-events/log"
	"wisp/lib/domain-platform-notification/channel"
	"wisp/lib/domain-status/status"
	"wisp/lib/gateway/sqlite"
)

const day = 24 * time.Hour

// eventsFixture is an empty store and the events chore over it, as of t0,
// for the consumers wispd runs.
type eventsFixture struct {
	t   *testing.T
	st  *sqlite.Store
	ch  *Events
	log []string
}

func newEventsFixture(t *testing.T) *eventsFixture {
	t.Helper()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	f := &eventsFixture{t: t, st: st}
	f.ch = &Events{
		Store: st, Now: func() time.Time { return t0 },
		Consumers: []string{"status/notify", "desktop"},
		Logf:      func(format string, args ...any) { f.log = append(f.log, fmt.Sprintf(format, args...)) },
	}
	return f
}

// add appends an event of typ as of at and gives its seq.
func (f *eventsFixture) add(typ string, at time.Time) int64 {
	f.t.Helper()
	if _, err := log.Append(f.st.DB, typ, map[string]string{"n": "1"}, log.Source{Kind: "agent"}, at); err != nil {
		f.t.Fatal(err)
	}
	var seq int64
	if err := f.st.DB.QueryRow(`SELECT MAX(seq) FROM event`).Scan(&seq); err != nil {
		f.t.Fatal(err)
	}
	return seq
}

// place stores a consumer's place.
func (f *eventsFixture) place(consumer string, seq int64) {
	f.t.Helper()
	if _, err := f.st.DB.Exec(`INSERT INTO event_consumer (consumer, last_seq) VALUES (?, ?)
		ON CONFLICT (consumer) DO UPDATE SET last_seq = excluded.last_seq`, consumer, seq); err != nil {
		f.t.Fatal(err)
	}
}

// placeAll stores both of wispd's consumers' places at seq.
func (f *eventsFixture) placeAll(seq int64) {
	f.t.Helper()
	f.place("status/notify", seq)
	f.place("desktop", seq)
}

// seqs are the events left, in seq order.
func (f *eventsFixture) seqs() []int64 {
	f.t.Helper()
	rows, err := f.st.DB.Query(`SELECT seq FROM event ORDER BY seq`)
	if err != nil {
		f.t.Fatal(err)
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var s int64
		if err := rows.Scan(&s); err != nil {
			f.t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		f.t.Fatal(err)
	}
	return out
}

func (f *eventsFixture) pass() {
	f.t.Helper()
	f.ch.Pass(context.Background())
	if f.t.Failed() {
		f.t.Logf("the chore's log: %q", f.log)
	}
}

// An agent's activity (its status changes, turns and notifications) is
// deleted once every consumer wispd runs has passed it and it is more than
// a week old. A younger one stays.
func TestAgentActivityEventsArePrunedOnceConsumedAndAWeekOld(t *testing.T) {
	f := newEventsFixture(t)
	old := t0.Add(-8 * day)
	var gone []int64
	for _, typ := range []string{status.Changed, turn.Started, turn.Ended, channel.Requested} {
		gone = append(gone, f.add(typ, old))
	}
	young := f.add(status.Changed, t0.Add(-6*day))
	newest := f.add(log.TaskCreated, t0)
	f.placeAll(newest)

	f.pass()
	if got, want := f.seqs(), []int64{young, newest}; !slices.Equal(got, want) {
		t.Errorf("events left = %v, want %v: %v are a week old and passed", got, want, gone)
	}
}

// An old activity event that a consumer wispd runs hasn't passed yet is
// kept until it has.
func TestAnUnconsumedEventIsKept(t *testing.T) {
	f := newEventsFixture(t)
	old := t0.Add(-8 * day)
	first := f.add(status.Changed, old)
	second := f.add(status.Changed, old)
	newest := f.add(log.TaskCreated, t0)
	f.place("status/notify", newest)
	f.place("desktop", first)

	f.pass()
	if got, want := f.seqs(), []int64{second, newest}; !slices.Equal(got, want) {
		t.Fatalf("events left = %v, want %v: desktop hasn't passed %d", got, want, second)
	}
	f.place("desktop", newest)
	f.pass()
	if got, want := f.seqs(), []int64{newest}; !slices.Equal(got, want) {
		t.Errorf("once passed: events left = %v, want %v", got, want)
	}
}

// Every other event, a task's history, is kept for good, however old and
// whoever has passed it.
func TestOtherEventsAreKeptForGood(t *testing.T) {
	f := newEventsFixture(t)
	old := t0.Add(-400 * day)
	var want []int64
	for _, typ := range []string{
		log.TaskCreated, log.WorktreeAdded, log.WorktreeRemoved, log.TaskArchived, log.TaskResumed,
		log.TaskRenamed, log.TaskRemoved, log.SetupFinished, log.AboutSet, log.DoneMarked,
		log.DoneCleared, log.HookBlocked, log.RouterError, log.Migrated,
	} {
		want = append(want, f.add(typ, old))
	}
	want = append(want, f.add(status.Changed, t0))
	f.placeAll(want[len(want)-1])

	f.pass()
	if got := f.seqs(); !slices.Equal(got, want) {
		t.Errorf("events left = %v, want all of %v", got, want)
	}
}

// The newest event is never pruned, so the next event's seq is past every
// consumer's place: seq never goes back, and no consumer skips what comes
// next, even after a quiet week whose newest events were all activity
// (F12).
func TestSeqNeverGoesBackAfterPruning(t *testing.T) {
	f := newEventsFixture(t)
	old := t0.Add(-8 * day)
	f.add(status.Changed, old)
	f.add(turn.Started, old)
	last := f.add(turn.Ended, old)
	f.placeAll(last)

	f.pass()
	if got, want := f.seqs(), []int64{last}; !slices.Equal(got, want) {
		t.Fatalf("events left = %v, want only the newest, %v", got, want)
	}
	if next := f.add(status.Changed, t0); next <= last {
		t.Errorf("the next event's seq = %d, want past the consumers' place %d", next, last)
	}
}

// Only the consumers wispd runs hold pruning back. A consumer renamed or
// dropped keeps its row and its old place, and would hold it back for
// good (F24). With none run, nothing holds it back.
func TestOnlyTheConsumersWispdRunsHoldPruningBack(t *testing.T) {
	f := newEventsFixture(t)
	old := t0.Add(-8 * day)
	f.add(status.Changed, old)
	f.add(status.Changed, old)
	newest := f.add(log.TaskCreated, t0)
	f.placeAll(newest)
	f.place("status/renamed", 0)

	f.pass()
	if got, want := f.seqs(), []int64{newest}; !slices.Equal(got, want) {
		t.Fatalf("events left = %v, want %v: status/renamed isn't run", got, want)
	}

	f.add(status.Changed, old)
	next := f.add(log.TaskCreated, t0)
	f.ch.Consumers = nil
	f.pass()
	if got, want := f.seqs(), []int64{newest, next}; !slices.Equal(got, want) {
		t.Errorf("with no consumers run: events left = %v, want %v", got, want)
	}
}

// The hook inbox forgets an envelope's id a week after it applied: an
// envelope older than that is dropped unapplied (hooks.MaxAge), so its id
// is no longer needed to tell a copy (F9).
func TestTheInboxForgetsAnIdAWeekAfterItApplied(t *testing.T) {
	f := newEventsFixture(t)
	for id, at := range map[string]time.Time{"old": t0.Add(-turn.InboxKeep - time.Second), "young": t0.Add(-6 * day)} {
		if _, err := turn.Claim(f.st.DB, id, "claude", at); err != nil {
			t.Fatal(err)
		}
	}
	f.pass()
	for id, want := range map[string]bool{"old": false, "young": true} {
		if got, err := turn.Applied(f.st.DB, id); err != nil || got != want {
			t.Errorf("%s in the inbox = %v, %v; want %v", id, got, err, want)
		}
	}
}

// The events chore runs hourly, and keeps a week of agent activity and
// of the inbox.
func TestTheEventsChoreRunsHourlyAndKeepsAWeek(t *testing.T) {
	if EventsEvery != time.Hour || EventsKeep != 7*day || turn.InboxKeep != 7*day {
		t.Errorf("EventsEvery, EventsKeep, turn.InboxKeep = %v, %v, %v; want 1h, 7 days, 7 days", EventsEvery, EventsKeep, turn.InboxKeep)
	}
}

// The events chore also deletes the tool calls whose end, or timeout, came
// more than a day before (turn.CallsKeep, F17): those still in flight, and
// a background call's, which has no end, stay. So do each agent's latest
// end, which dates its calls (turn.InFlight.Since). Every call of an agent
// that ended goes (fix round 1 M3).
func TestTheEventsChoreForgetsToolCallsADayAfterTheyEnd(t *testing.T) {
	if turn.CallsKeep != day {
		t.Errorf("turn.CallsKeep = %v, want a day", turn.CallsKeep)
	}
	f := newEventsFixture(t)
	agentOf := func(n uint64, ended bool) string {
		t.Helper()
		task, id := qidtest.ID[qid.Task](n), qidtest.ID[qid.Agent](n)
		var endedAt any
		if ended {
			endedAt = sqlite.Stamp(t0.Add(-time.Hour))
		}
		if _, err := f.st.DB.Exec(`INSERT INTO task (id, display_id, name, folder, created_at) VALUES (?, ?, ?, ?, ?)`,
			string(task), task.DisplayID(), fmt.Sprintf("t%d", n), fmt.Sprintf("/t/%d", n), sqlite.Stamp(t0.Add(-4*day))); err != nil {
			t.Fatal(err)
		}
		if _, err := f.st.DB.Exec(`INSERT INTO agent (id, display_id, task_id, harness, started_at, ended_at) VALUES (?, ?, ?, 'claude', ?, ?)`,
			string(id), id.DisplayID(), string(task), sqlite.Stamp(t0.Add(-4*day)), endedAt); err != nil {
			t.Fatal(err)
		}
		return string(id)
	}
	open, gone := agentOf(1, false), agentOf(2, true)
	callOf := func(agentID, id string, until *time.Time) {
		t.Helper()
		var u any
		if until != nil {
			u = sqlite.Stamp(*until)
		}
		if _, err := f.st.DB.Exec(`INSERT INTO tool_call (agent_id, session_id, tool_use_id, started_at, until)
			VALUES (?, 's1', ?, ?, ?)`, agentID, id, sqlite.Stamp(t0.Add(-3*day)), u); err != nil {
			t.Fatal(err)
		}
	}
	call := func(id string, until *time.Time) { t.Helper(); callOf(open, id, until) }
	callOf(gone, "of-an-agent-that-ended", nil)
	at := func(d time.Duration) *time.Time { x := t0.Add(d); return &x }
	call("ended-two-days-ago", at(-2*day))
	call("timed-out-a-day-and-a-minute-ago", at(-day-time.Minute))
	call("ended-an-hour-ago", at(-time.Hour))
	call("in-flight", at(time.Minute))
	call("background", nil)
	f.pass()
	rows, err := f.st.DB.Query(`SELECT tool_use_id FROM tool_call ORDER BY tool_use_id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var left []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		left = append(left, id)
	}
	if want := []string{"background", "ended-an-hour-ago", "in-flight"}; !slices.Equal(left, want) {
		t.Errorf("tool calls left = %q, want %q", left, want)
	}
}
