package api_test

import (
	"net/http"
	"testing"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-session/pane"
	"wisp/lib/domain-status/status"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/wire"
)

// waiting gives feat-x's session (tmux name feat-x) pane %3, which needs
// you, and other's (tmux name other) pane %4, done.
func waiting(t *testing.T) func(st *sqlite.Store) {
	return func(st *sqlite.Store) {
		for i, w := range []struct {
			task, tmuxPane string
			s              status.Status
			at             time.Time
		}{
			{"feat-x", "%3", status.NeedsYou, now.Add(-2 * time.Minute)},
			{"other", "%4", status.Done, now.Add(-time.Minute)},
		} {
			var id string
			if err := st.DB.QueryRow(`SELECT id FROM task WHERE name = ?`, w.task).Scan(&id); err != nil {
				t.Fatal(err)
			}
			if _, err := st.DB.Exec(`INSERT OR IGNORE INTO session (id, key, tmux_name) VALUES (?, ?, ?)`, id, id, w.task); err != nil {
				t.Fatal(err)
			}
			pid := qidtest.ID[qid.Pane](uint64(i + 1))
			if err := pane.Register(st, pane.Pane{ID: pid, SessionID: qid.Qid(id), TmuxPane: w.tmuxPane, Window: "@1"}); err != nil {
				t.Fatal(err)
			}
			if _, err := agent.Start(st, pid, qid.Qid(id), "omp", agent.SourceStartup, ""); err != nil {
				t.Fatal(err)
			}
			if _, err := status.Set(st, status.Change{PaneID: pid, Status: w.s, Agent: "omp", Source: status.SourceHook, At: w.at}); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// GET /v1/queue is what the status line prints and what wisp jump goes
// to: the sessions waiting on you, needs you first, then done, each
// oldest first. It only reads.
func TestQueueListsTheSessionsWaitingOnYou(t *testing.T) {
	d := fixture(t, waiting(t))
	var q wire.Queue
	if err := d.get(t, d.home, wire.PathQueue, &q); err != nil {
		t.Fatal(err)
	}
	want := []wire.QueueItem{
		{Pane: "%3", Task: "feat-x", Status: "needs_you", Since: now.Add(-2 * time.Minute)},
		{Pane: "%4", Task: "other", Status: "done", Since: now.Add(-time.Minute)},
	}
	if len(q.Waiting) != 2 || q.Waiting[0] != want[0] || q.Waiting[1] != want[1] {
		t.Errorf("Waiting = %+v, want %+v", q.Waiting, want)
	}
	if want := status.Line([]status.Entry{{Session: "feat-x", Status: status.NeedsYou, Count: 1}, {Session: "other", Status: status.Done, Count: 1}}); q.Line != want || q.Line == "" {
		t.Errorf("Line = %q, want %q", q.Line, want)
	}
	if code, _ := d.status(t, wire.PathQueue); code != http.StatusOK {
		t.Errorf("status = %d", code)
	}
}
