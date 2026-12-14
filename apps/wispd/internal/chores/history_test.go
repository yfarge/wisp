package chores

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"wisp/lib/domain-status/status"
	"wisp/lib/gateway/sqlite"
)

// The history chore runs at wispd's start and hourly, and deletes the
// status history older than seven days (status.Retention), which the 5 s
// check no longer prunes.
func TestStatusHistoryIsKeptSevenDays(t *testing.T) {
	if status.Retention != 7*day || HistoryEvery != time.Hour {
		t.Errorf("status.Retention, HistoryEvery = %v, %v; want 7 days, 1h", status.Retention, HistoryEvery)
	}
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	f, l := newFakeTimers(t0), &logged{}
	put := func(reason string, age time.Duration) {
		t.Helper()
		if _, err := st.DB.Exec(`INSERT INTO status_history (pane_id, at, from_status, to_status, reason, origin)
			VALUES ('qid::pane:x', ?, 'idle', 'working', ?, 'hook')`, sqlite.Stamp(f.Now().Add(-age)), reason); err != nil {
			t.Fatal(err)
		}
	}
	left := func() []string {
		t.Helper()
		rows, err := st.DB.Query(`SELECT reason FROM status_history ORDER BY at`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var r string
			if err := rows.Scan(&r); err != nil {
				t.Fatal(err)
			}
			out = append(out, r)
		}
		return out
	}
	put("eight days", 8*day)
	put("six days", 6*day)
	h := &History{Store: st, Now: f.Now}
	c := h.Chore()
	if c.Name != "history" || c.Every != HistoryEvery || !c.AtStart {
		t.Errorf("the history chore = %q every %v, at start %v; want history, hourly, at start", c.Name, c.Every, c.AtStart)
	}
	r := newRuns()
	run := c.Run
	c.Run = func(ctx context.Context) error { err := run(ctx); _ = r.run(ctx); return err }
	scheduled(t, f, l, c)
	r.wait(t, "at the start")
	if got := left(); len(got) != 1 || got[0] != "six days" {
		t.Errorf("after the start: %q, want the six days old kept alone", got)
	}
	f.waitMade(t, 1)
	f.advance(day + time.Hour) // the six days old is past seven by the next run
	r.wait(t, "an hour on")
	if got := left(); len(got) != 0 {
		t.Errorf("a day on: %q, want none", got)
	}
	if got := l.all(); len(got) != 0 {
		t.Errorf("logged %q, want nothing", got)
	}
}
