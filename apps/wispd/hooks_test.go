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

// A Bash call that began while wispd was down is in flight once wispd
// serves: the router spooled its PreToolUse, which wispd applies before
// it listens (Decision 37, 7b-5 F16). The ask the router answered with is
// no approval: the call counts as approved only once a PermissionRequest
// that matches it comes. wispd, starting, can't be sure it heard every
// call while it was down, so it also marks each open agent unsure
// (turn.UnsureAll): a call in flight no prompt approves, until the
// agent's Stop.
func TestSpooledPreToolUseIsAppliedBeforeWispdServes(t *testing.T) {
	for _, prompted := range []bool{false, true} {
		t.Run(map[bool]string{false: "no prompt", true: "a prompt"}[prompted], func(t *testing.T) {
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
			id, err := agent.Start(st, featPane, featID.Qid(), "claude", agent.SourceStartup, "C")
			if err != nil {
				t.Fatal(err)
			}
			if err := st.Close(); err != nil {
				t.Fatal(err)
			}
			now := time.Now()
			pre, err := wire.NewEnvelope(wire.HarnessRouter, "PreToolUse",
				[]byte(`{"tool_name":"Bash","tool_use_id":"toolu_01A","session_id":"C","cwd":"/t/feat","tool_input":{"timeout":120000},"fingerprint":"fp-make"}`), now)
			if err != nil {
				t.Fatal(err)
			}
			envs := []wire.HookEnvelope{pre}
			if prompted {
				pr, err := wire.NewEnvelope("claude", "PermissionRequest", []byte(`{"session_id":"C","cwd":"/t/feat","tool_name":"Bash","fingerprint":"fp-make"}`), now.Add(time.Millisecond))
				if err != nil {
					t.Fatal(err)
				}
				envs = append(envs, pr)
			}
			s := openSpool(t, p)
			for _, e := range envs {
				e.Pane, e.TmuxSocket, e.WsPane = "%1", socket, string(featPane)
				if err := s.Put(e); err != nil {
					t.Fatal(err)
				}
			}

			opts := options(t, p)
			opts.PaneInfo = func(target string) (tmux.Pane, error) {
				return tmux.Pane{ID: "%1", Window: "@1", Session: "feat", WsPane: string(featPane), WsSession: string(featID), Socket: socket}, nil
			}
			var got turn.InFlight
			var approved, marks int
			opts.Ready = func() {
				st, err := sqlite.OpenCurrent(p.DB)
				if err != nil {
					t.Error(err)
					return
				}
				defer st.Close()
				if got, err = turn.CallsInFlight(st.DB, string(id), time.Now()); err != nil {
					t.Error(err)
				}
				if err := st.DB.QueryRow(`SELECT approved FROM tool_call WHERE tool_use_id = 'toolu_01A'`).Scan(&approved); err != nil {
					t.Error(err)
				}
				if err := st.DB.QueryRow(`SELECT COUNT(*) FROM tool_call WHERE agent_id = ? AND session_id = ''`, string(id)).Scan(&marks); err != nil {
					t.Error(err)
				}
			}
			start(t, opts)
			got.Since = time.Time{}
			if want := (turn.InFlight{Seen: true, Calls: 2}); got != want {
				t.Errorf("when wispd served, the agent's calls in flight = %+v, want %+v: the spooled call and wispd's mark", got, want)
			}
			if approved != map[bool]int{false: 0, true: 1}[prompted] || marks != 1 {
				t.Errorf("the spooled call approved = %d, marks = %d; want %v and one mark", approved, marks, prompted)
			}
		})
	}
}
