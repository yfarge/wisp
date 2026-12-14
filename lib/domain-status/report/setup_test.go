package report

import (
	"context"
	"testing"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-platform-events/consumer"
	"wisp/lib/domain-setup/runs"
	"wisp/lib/domain-status/status"
	"wisp/lib/gateway/sqlite"
)

// addWorktree adds feat's backend worktree, which the setup runs are of.
func addWorktree(t *testing.T, st *sqlite.Store) *runs.Target {
	t.Helper()
	wt := qidtest.ID[qid.Worktree](1)
	if _, err := st.DB.Exec(`INSERT INTO worktree (id, display_id, repo, repo_name, name, path, created_at)
		VALUES (?, ?, 'github.com/acme/backend', 'backend', 'feat', ?, ?)`, wt, wt.DisplayID(), t.TempDir(), sqlite.Now()); err != nil {
		t.Fatal(err)
	}
	return &runs.Target{ID: wt, TaskID: featID.Qid(), Label: "feat/backend", Path: t.TempDir()}
}

// setupRunIn begins a setup run of w, clearing the earlier runs'
// statuses, records it in featPane and sets the window working at at, as
// wispd does.
func setupRunIn(t *testing.T, st *sqlite.Store, w *runs.Target, at time.Time) runs.ID {
	t.Helper()
	id, err := runs.Begin(st, w)
	if err != nil {
		t.Fatal(err)
	}
	if err := status.ClearEarlierRuns(st, id.Qid()); err != nil {
		t.Fatal(err)
	}
	if err := runs.Started(st.DB, id, featPane, []string{"false"}); err != nil {
		t.Fatal(err)
	}
	if _, err := status.Set(st, status.Change{PaneID: featPane, SessionID: featID.Qid(), TmuxPane: "%1", Window: "@1", Agent: "setup",
		Status: status.Working, Source: status.SourceSetup, SetupRunID: id.Qid(), At: at}); err != nil {
		t.Fatal(err)
	}
	return id
}

// finish records run id's end with code at at, as wispd does, and hands
// the events it raised to the setup consumers.
func finish(t *testing.T, st *sqlite.Store, id runs.ID, code int, at time.Time, icons *[]string) {
	t.Helper()
	if _, err := runs.Finished(st.DB, id, code, at, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	cs := SetupConsumers(st, func(window, icon string) error {
		*icons = append(*icons, window+" "+icon)
		return nil
	}, t.Logf)
	disp := consumer.NewDispatcher(st, cs, time.Now, t.Logf)
	disp.Pass(context.Background())
	if f := disp.Failing(); len(f) != 0 {
		t.Fatalf("failing consumers: %+v", f)
	}
}

// A failed setup run raises setup.failed, and its window needs you, with
// a note owed: it's the run's status, as of the run's end. A run's end
// after a newer run began in the window, or after the window was closed,
// changes nothing.
func TestAFailedSetupRaisesSetupFailedAndNeedsYou(t *testing.T) {
	st := newStore(t)
	// The consumers start at the log's end: place them before any event.
	finishNothing := func() {
		disp := consumer.NewDispatcher(st, SetupConsumers(st, func(string, string) error { return nil }, t.Logf), time.Now, t.Logf)
		disp.Pass(context.Background())
	}
	finishNothing()
	at := time.Now().Add(-time.Minute)
	sec := func(n int) time.Time { return at.Add(time.Duration(n) * time.Second) }

	w := addWorktree(t, st)
	id := setupRunIn(t, st, w, sec(-1))
	var icons []string
	finish(t, st, id, 3, at, &icons)
	p, err := status.Get(st, featPane)
	if err != nil || p == nil {
		t.Fatalf("Get = %v, %v", p, err)
	}
	if p.Status != status.NeedsYou || p.Reason != status.ReasonSetupFailed || p.SetupRunID != id.Qid() || !p.StatusSince.Equal(at) {
		t.Errorf("the window = %+v, want needs you (setup failed) for run %s since %v", p, id, at)
	}
	if len(icons) != 1 || icons[0] != "@1 "+status.Icon(status.NeedsYou, status.ReasonSetupFailed) {
		t.Errorf("icons set = %q, want @1's needs you", icons)
	}
	var notify bool
	if err := st.DB.QueryRow(`SELECT json_extract(payload, '$.notify') FROM event WHERE type = ? ORDER BY seq DESC LIMIT 1`, status.Changed).Scan(&notify); err != nil || !notify {
		t.Errorf("the status.changed notify = %v, %v; want a note owed", notify, err)
	}

	// The window was closed (its status cleared) after the run ended, and
	// before the consumer saw the end.
	closed := setupRunIn(t, st, w, sec(1))
	if _, err := status.Set(st, status.Change{PaneID: featPane, SessionID: featID.Qid(), TmuxPane: "%1", Window: "@1", Agent: "setup",
		Status: status.None, Source: status.SourceSetup, SetupRunID: closed.Qid(), At: sec(3)}); err != nil {
		t.Fatal(err)
	}
	finish(t, st, closed, 1, sec(2), &icons)
	if p, _ := status.Get(st, featPane); p != nil && p.Status != status.None {
		t.Errorf("after close, the end's needs you came back: %+v", p)
	}

	// A newer run began in the window before the consumer saw the end.
	old := setupRunIn(t, st, w, sec(4))
	setupRunIn(t, st, w, sec(5))
	finish(t, st, old, 1, sec(6), &icons)
	if p, _ := status.Get(st, featPane); p == nil || p.Status != status.Working {
		t.Errorf("an older run's end set the window to %+v", p)
	}

	// Only setup.failed is read; a run that succeeded raises nothing.
	var types []string
	for _, c := range SetupConsumers(st, nil, nil) {
		types = append(types, c.Types...)
	}
	for _, typ := range types {
		if typ != runs.SetupFailed {
			t.Errorf("a setup consumer reads %q", typ)
		}
	}
}
