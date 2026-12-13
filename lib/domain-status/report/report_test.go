package report

import (
	"path/filepath"
	"testing"

	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-session/pane"
	"wisp/lib/gateway/sqlite"
)

var (
	featID   = qidtest.ID[qid.Task](1)
	featPane = qidtest.ID[qid.Pane](1)
)

// newStore holds task feat, its session (tmux name "feat-s") and one pane
// of it, registered.
func newStore(t *testing.T) *sqlite.Store {
	t.Helper()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "wisp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO task (id, display_id, name, folder, created_at) VALUES (?, ?, 'feat', '/t/feat', ?)`, []any{string(featID), featID.DisplayID(), sqlite.Now()}},
		{`INSERT INTO session (id, key, tmux_name) VALUES (?, ?, 'feat-s')`, []any{string(featID), string(featID)}},
	} {
		if _, err := st.DB.Exec(q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	if err := pane.Register(st, pane.Pane{ID: featPane, SessionID: featID.Qid(), TmuxPane: "%1", Window: "@1"}); err != nil {
		t.Fatal(err)
	}
	return st
}

// PaneOf reads a pane's tags as wispd, the CLI and the hooks all read
// them: a qid or a display id set before migration 16, a session tag that
// names a task only while it's there, the task's name from its session.
// It never re-tags.
func TestPaneOfReadsATmuxPanesTags(t *testing.T) {
	st := newStore(t)
	gone := qidtest.ID[qid.Task](9)
	for _, tc := range []struct {
		name                         string
		wsPane, wsSession            string
		wantPane, wantTask, wantName string
	}{
		{"qids", string(featPane), string(featID), string(featPane), string(featID), "feat-s"},
		{"display ids, set before 16", featPane.DisplayID(), featID.DisplayID(), string(featPane), string(featID), "feat-s"},
		{"no tags", "", "", "", "", ""},
		{"a task that's gone", string(featPane), string(gone), string(featPane), "", ""},
		{"a session tag that isn't a task's", string(featPane), string(featPane), string(featPane), "", ""},
		{"a display id that names no pane", "zzzzzzzz", string(featID), "", string(featID), "feat-s"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, task, name, err := PaneOf(st.DB, tc.wsPane, tc.wsSession)
			if err != nil {
				t.Fatal(err)
			}
			if p != tc.wantPane || task != tc.wantTask || name != tc.wantName {
				t.Errorf("PaneOf = %q, %q, %q; want %q, %q, %q", p, task, name, tc.wantPane, tc.wantTask, tc.wantName)
			}
		})
	}
}
