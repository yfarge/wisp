package conversation

import (
	"path/filepath"
	"testing"
	"time"

	"wisp/domain-agent/agent"
	"wisp/gateway/sqlite"
)

type fixture struct {
	st *sqlite.Store
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "ws.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if _, err := st.DB.Exec(`INSERT INTO tasks (id, tmux_name, folder) VALUES ('t1', 'feat', ?)`, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	return &fixture{st: st}
}

func (f *fixture) register(t *testing.T, id, tmuxPane, window string) {
	t.Helper()
	if _, err := f.st.DB.Exec(`INSERT INTO panes (id, task_id, tmux_pane, window) VALUES (?, 't1', ?, ?)`,
		id, tmuxPane, window); err != nil {
		t.Fatal(err)
	}
}

func TestSaveTranscriptReplacesTheExchangeAndRecap(t *testing.T) {
	f := newFixture(t)
	f.register(t, "p1", "%1", "@1")
	if err := agent.Save(f.st, "p1", agent.Info{Title: "Fix it", Recap: "Old recap.", RecapAt: time.Now(), LastPrompt: "a", LastReply: "b"}); err != nil {
		t.Fatal(err)
	}
	if err := SaveTranscript(f.st, "p1", agent.Info{LastPrompt: "c", LastReply: "d"}); err != nil {
		t.Fatal(err)
	}
	got, _ := agent.Get(f.st, "p1")
	if got.Title != "Fix it" || got.Recap != "" || !got.RecapAt.IsZero() || got.LastPrompt != "c" || got.LastReply != "d" {
		t.Errorf("agent = %+v", got)
	}
}

func TestANewConversationForgetsWhatWasKnownOfTheOldOne(t *testing.T) {
	f := newFixture(t)
	f.register(t, "p1", "%1", "@1")
	if err := agent.Save(f.st, "p1", agent.Info{SessionID: "A", Title: "Fix webhooks", Recap: "Recap.", RecapAt: time.Now(), LastPrompt: "a", LastReply: "b"}); err != nil {
		t.Fatal(err)
	}

	// SessionStart again for A (claude --resume A): nothing is lost.
	if err := New(f.st, "p1", agent.Info{SessionID: "A", TranscriptPath: "/a.jsonl"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := agent.Get(f.st, "p1"); got.Title != "Fix webhooks" || got.LastPrompt != "a" {
		t.Errorf("the same conversation lost its details: %+v", got)
	}
	// /clear, /resume or a new claude: B is another conversation.
	if err := New(f.st, "p1", agent.Info{SessionID: "B", TranscriptPath: "/b.jsonl"}); err != nil {
		t.Fatal(err)
	}
	want := agent.Info{SessionID: "B", TranscriptPath: "/b.jsonl"}
	if got, _ := agent.Get(f.st, "p1"); got != want {
		t.Errorf("agent = %+v\nwant    %+v", got, want)
	}
}

func TestANewConversationWithNoTranscriptYetForgetsTheOldPath(t *testing.T) {
	f := newFixture(t)
	f.register(t, "p1", "%1", "@1")
	if err := agent.Save(f.st, "p1", agent.Info{SessionID: "A", TranscriptPath: "/a.jsonl", Title: "Fix webhooks"}); err != nil {
		t.Fatal(err)
	}
	if err := New(f.st, "p1", agent.Info{SessionID: "B"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := agent.Get(f.st, "p1"); got != (agent.Info{SessionID: "B"}) {
		t.Errorf("agent = %+v, want only B's id", got)
	}
}
