package wispd

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"wisp/lib/client/clienttest"
	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-agent/turn"
	"wisp/lib/domain-platform-events/log"
	"wisp/lib/domain-session/pane"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
	"wisp/lib/wire"
)

// Three hooks wait in spool/new when wispd starts; one of them was applied
// before (its id is in hook_inbox), as when wispd took its post but the
// hook gave up and spooled it. Before wispd serves, the other two apply
// and the spool is empty.
func TestSpooledHooksApplyOnceAtStart(t *testing.T) {
	p := clienttest.Paths(t)
	featID, featPane := qidtest.ID[qid.Task](1), qidtest.ID[qid.Pane](1)
	const socket = "/tmp/tmux-501/wisp-test"
	st, err := sqlite.Open(p.DB)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO task (id, display_id, name, folder, created_at) VALUES (?, ?, 'feat', '/t/feat', ?)`, []any{string(featID), featID.DisplayID(), sqlite.Now()}},
		{`INSERT INTO session (id, key, tmux_name) VALUES (?, ?, 'feat')`, []any{string(featID), string(featID)}},
	} {
		if _, err := st.DB.Exec(q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	if err := pane.Register(st, pane.Pane{ID: featPane, SessionID: featID.Qid(), TmuxPane: "%1", Window: "@1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := agent.Start(st, featPane, featID.Qid(), "claude", agent.SourceStartup, "C"); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	var envs []wire.HookEnvelope
	for i, event := range []string{"Stop", "UserPromptSubmit", "Stop"} {
		e, err := wire.NewEnvelope("claude", event, []byte(`{"session_id":"C"}`), now.Add(time.Duration(i)*time.Millisecond))
		if err != nil {
			t.Fatal(err)
		}
		e.Pane, e.TmuxSocket, e.WsPane = "%1", socket, string(featPane)
		envs = append(envs, e)
	}
	if _, err := st.DB.Exec(`INSERT INTO hook_inbox (id, harness, applied_at) VALUES (?, 'claude', ?)`, envs[0].ID, sqlite.Now()); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	s := openSpool(t, p)
	for _, e := range envs {
		if err := s.Put(e); err != nil {
			t.Fatal(err)
		}
	}

	opts := options(t, p)
	opts.PaneInfo = func(target string) (tmux.Pane, error) {
		return tmux.Pane{ID: "%1", Window: "@1", Session: "feat", WsPane: string(featPane), WsSession: string(featID), Socket: socket}, nil
	}
	var started, ended int
	opts.Ready = func() {
		st, err := sqlite.OpenCurrent(p.DB)
		if err != nil {
			t.Error(err)
			return
		}
		defer st.Close()
		all, err := log.After(st.DB, 0, 100)
		if err != nil {
			t.Error(err)
		}
		for _, e := range all {
			switch e.Type {
			case turn.Started:
				started++
			case turn.Ended:
				ended++
			}
		}
	}
	start(t, opts)
	if started != 1 || ended != 1 {
		t.Errorf("when wispd served, turn.started %d and turn.ended %d, want 1 each: the inboxed Stop applied again or a hook didn't", started, ended)
	}
	for _, dir := range []string{"new", "bad"} {
		left, err := os.ReadDir(filepath.Join(p.Spool, dir))
		if err != nil || len(left) != 0 {
			t.Errorf("spool/%s holds %d files (%v), want none", dir, len(left), err)
		}
	}
}
