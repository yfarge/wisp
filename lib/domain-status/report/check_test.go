package report

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"wisp/lib/common/proc"
	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-status/status"
	"wisp/lib/gateway/claude"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

// feat1 is featPane's tmux pane as the check lists it: %1, running pid 100.
var feat1 = tmux.Pane{ID: "%1", PID: 100, Window: "@1", Session: "feat-s", WsPane: string(featPane), WsSession: string(featID)}

// applyHook applies a Claude hook in %1 in one transaction.
func applyHook(t *testing.T, st *sqlite.Store, h Hook) Result {
	t.Helper()
	tx, err := st.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	res, err := ApplyHook(tx, feat1, h, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return res
}

// open is %1's open agent, "" for none.
func open(t *testing.T, st *sqlite.Store) agent.ID {
	t.Helper()
	tx, err := st.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	id, ok, err := agent.CurrentIn(tx, featPane)
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		return ""
	}
	return id
}

// Resumed from a folder other than the one the conversation started in,
// Claude names a transcript that doesn't exist: the one it has is recorded,
// and read for the title.
func TestAResumeRecordsTheTranscriptThatExists(t *testing.T) {
	st := newStore(t)
	projects := t.TempDir()
	real := filepath.Join(projects, "-tasks-feat", "A.jsonl")
	if err := os.MkdirAll(filepath.Dir(real), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(real, []byte(`{"type":"ai-title","aiTitle":"Fix webhooks"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	named := filepath.Join(projects, "-tasks-feat-backend", "A.jsonl")

	res := applyHook(t, st, Hook{Event: "SessionStart", Input: claude.Input{Source: "resume", SessionID: "A", TranscriptPath: named}, At: time.Now()})
	After(st, res, func(string, string) error { return nil }, nil)

	info, err := agent.Get(st, featPane)
	if err != nil {
		t.Fatal(err)
	}
	if info.TranscriptPath != real || info.Title != "Fix webhooks" {
		t.Errorf("recorded %q titled %q, want %q titled Fix webhooks", info.TranscriptPath, info.Title, real)
	}
}

// The check lists Claude at readAt and finds none in %1: Claude quit, and
// it clears the pane's status and ends its agent, writing after the
// listing. A new Claude whose SessionStart ran after the listing, but
// reaches wispd after the check's write, starts its agent: neither the
// check's clear nor the end it stamps makes the start look late.
func TestTheChecksClearDoesntMakeALaterSessionStartLate(t *testing.T) {
	st := newStore(t)
	t0 := time.Now().Add(-time.Minute)
	old := applyHook(t, st, Hook{Event: "SessionStart", Input: claude.Input{Source: "startup", SessionID: "A"}, At: t0}).Started
	applyHook(t, st, Hook{Event: "UserPromptSubmit", Input: claude.Input{SessionID: "A"}, At: t0.Add(time.Second)})

	Check{Panes: []tmux.Pane{feat1}, AgentsOK: true, ReadAt: t0.Add(2 * time.Second)}.Run(st, time.Now())
	if got := open(t, st); got != "" {
		t.Fatalf("after the check, %%1's agent = %s, want none: Claude quit", got)
	}

	started := applyHook(t, st, Hook{Event: "SessionStart", Input: claude.Input{Source: "startup", SessionID: "B"}, At: t0.Add(3 * time.Second)}).Started
	if started == "" || started == old {
		t.Fatalf("the SessionStart that ran after the listing started %q, want a new agent", started)
	}
	if got := open(t, st); got != started {
		t.Errorf("%%1's agent = %s, want the new one, %s", got, started)
	}
}

// The check learns a conversation Claude is in, from a listing at readAt,
// and writes it after. A /resume whose SessionStart ran after the listing,
// but reaches wispd after the check's write, isn't stale: its resume
// command is recorded.
func TestTheChecksConversationDoesntMakeALaterResumeStale(t *testing.T) {
	st := newStore(t)
	t0 := time.Now().Add(-time.Minute)
	applyHook(t, st, Hook{Event: "SessionStart", Input: claude.Input{Source: "startup", SessionID: "A"}, At: t0})

	claudeB := claude.Agent{PID: 500, Kind: "interactive", Status: "idle", SessionID: "B", Cwd: t.TempDir()}
	Check{
		Panes:  []tmux.Pane{feat1},
		Agents: []claude.Agent{claudeB}, AgentsOK: true, ReadAt: t0.Add(2 * time.Second),
		Procs: []proc.Proc{{PID: 500, PPID: 100}}, // no command line: the check records no resume
	}.Run(st, time.Now())

	applyHook(t, st, Hook{Event: "SessionStart", Input: claude.Input{Source: "resume", SessionID: "B"}, At: t0.Add(3 * time.Second),
		Owner: &Owner{PID: 500, Args: []string{"claude", "--resume", "B"}}})
	a, err := agent.Get(st, featPane)
	if err != nil {
		t.Fatal(err)
	}
	if a.SessionID != "B" {
		t.Fatalf("conversation = %q, want B", a.SessionID)
	}
	var cmd string
	if err := st.DB.QueryRow(`SELECT COALESCE(resume_command, '') FROM agent WHERE pane_id = ? AND ended_at IS NULL`, string(featPane)).Scan(&cmd); err != nil {
		t.Fatal(err)
	}
	if cmd != `["claude","--resume","B"]` {
		t.Errorf("resume command = %q, want the /resume's: it isn't stale", cmd)
	}
}

// A Claude the check finds in a pane of a wisp session that wisp never
// tagged gets its status at once: the check tags the pane before it
// corrects it, as a hook's report does (7b.20 M1).
func TestTheCheckTagsAnUntaggedPaneItCorrects(t *testing.T) {
	st := newStore(t)
	untagged := feat1
	untagged.WsPane = ""
	var claimed []string
	waiting := claude.Agent{PID: 500, Kind: "interactive", Status: "busy", WaitingFor: "sandbox request", SessionID: "A", Cwd: t.TempDir()}
	Check{
		Panes:  []tmux.Pane{untagged},
		Agents: []claude.Agent{waiting}, AgentsOK: true, ReadAt: time.Now(),
		Procs: []proc.Proc{{PID: 500, PPID: 100}},
		Tag: func(tmuxPane, id string) (string, error) {
			claimed = append(claimed, tmuxPane)
			return string(featPane), nil
		},
	}.Run(st, time.Now())
	if len(claimed) != 1 || claimed[0] != "%1" {
		t.Errorf("tagged %q, want %%1 once", claimed)
	}
	p, err := status.Get(st, featPane)
	if err != nil || p == nil || p.Status != status.NeedsYou {
		t.Errorf("status = %+v, %v; want needs you on the first pass", p, err)
	}
}

// What the check writes from a listing is as of the listing (ReadAt): a
// SessionEnd that ran after Claude was listed, and reached wispd before
// the check's write, isn't undone. Neither the correction nor LearnAgent
// starts an agent in the pane (7b.20 M7).
func TestTheCheckStartsNoAgentAfterAQuitItDidntSee(t *testing.T) {
	for _, c := range []struct {
		name string
		a    claude.Agent
	}{
		{"a correction", claude.Agent{PID: 500, Kind: "interactive", Status: "busy", WaitingFor: "sandbox request", SessionID: "A"}},
		{"learning the agent", claude.Agent{PID: 500, Kind: "interactive", Status: "idle", SessionID: "A"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			st := newStore(t)
			t0 := time.Now().Add(-time.Minute)
			applyHook(t, st, Hook{Event: "SessionStart", Input: claude.Input{Source: "startup", SessionID: "A"}, At: t0})
			applyHook(t, st, Hook{Event: "SessionEnd", Input: claude.Input{SessionID: "A"}, At: t0.Add(3 * time.Second)})
			c.a.Cwd = t.TempDir()
			Check{
				Panes:  []tmux.Pane{feat1},
				Agents: []claude.Agent{c.a}, AgentsOK: true, ReadAt: t0.Add(2 * time.Second),
				Procs: []proc.Proc{{PID: 500, PPID: 100}},
			}.Run(st, time.Now())
			if got := open(t, st); got != "" {
				t.Errorf("%%1's agent = %s, want none: Claude quit after it was listed", got)
			}
		})
	}
}

// `claude agents` answering an empty list while a Claude runs under a wisp
// pane (in wispd's environment, say, with another config folder) can't be
// told from every Claude quitting at once. That list is unusable: the
// check clears no pane and ends no agent that pass. An empty list with no
// Claude under a wisp pane clears as before.
func TestAnEmptyAgentsListWithAClaudeInAPaneClearsNothing(t *testing.T) {
	for _, c := range []struct {
		name    string
		procs   []proc.Proc
		cleared bool
	}{
		{"a Claude still in a pane", []proc.Proc{{PID: 500, PPID: 100, Args: "claude --resume A"}}, false},
		{"a Claude after an interpreter", []proc.Proc{{PID: 500, PPID: 100, Args: "node /usr/local/bin/claude"}}, false},
		{"no Claude process", []proc.Proc{{PID: 500, PPID: 100, Args: "vim a.go"}}, true},
		{"a Claude outside wisp's panes", []proc.Proc{{PID: 500, PPID: 42, Args: "claude"}}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			st := newStore(t)
			t0 := time.Now().Add(-time.Minute)
			started := applyHook(t, st, Hook{Event: "SessionStart", Input: claude.Input{Source: "startup", SessionID: "A"}, At: t0}).Started
			applyHook(t, st, Hook{Event: "UserPromptSubmit", Input: claude.Input{SessionID: "A"}, At: t0.Add(time.Second)})

			ch := Check{Panes: []tmux.Pane{feat1}, Agents: []claude.Agent{}, AgentsOK: true, ReadAt: t0.Add(2 * time.Second), Procs: c.procs}
			ch.Run(st, time.Now())
			p, err := status.Get(st, featPane)
			if err != nil {
				t.Fatal(err)
			}
			if c.cleared {
				if got := open(t, st); got != "" || (p != nil && p.Status != status.None) {
					t.Errorf("agent %q, status %+v; want both cleared: Claude quit", got, p)
				}
				if err := ch.MissedClaude(); err != nil {
					t.Errorf("MissedClaude = %v, want nil", err)
				}
				return
			}
			if got := open(t, st); got != started {
				t.Errorf("%%1's agent = %q, want %s still open", got, started)
			}
			if p == nil || p.Status != status.Working {
				t.Errorf("status = %+v, want working still", p)
			}
			if err := ch.MissedClaude(); err == nil {
				t.Error("MissedClaude = nil, want the reason the list is unusable")
			}
		})
	}
}

// The check no longer prunes the status history: wispd's history chore
// does, hourly (7b-5 F11).
func TestTheCheckLeavesTheHistoryToItsChore(t *testing.T) {
	st := newStore(t)
	now := time.Now()
	if _, err := st.DB.Exec(`INSERT INTO status_history (pane_id, at, to_status, origin) VALUES (?, ?, 'working', 'hook')`,
		string(featPane), sqlite.Stamp(now.Add(-100*24*time.Hour))); err != nil {
		t.Fatal(err)
	}
	Check{Panes: []tmux.Pane{feat1}, AgentsOK: true, ReadAt: now}.Run(st, now)
	var n int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM status_history WHERE at < ?`, sqlite.Stamp(now.Add(-99*24*time.Hour))).Scan(&n); err != nil || n != 1 {
		t.Errorf("history 100 days old after the check: %d, %v; want it left", n, err)
	}
}
