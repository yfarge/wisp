package conversation

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"
	"wisp/lib/domain-session/pane"

	"wisp/lib/common/errs"
	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-agent/agent"
	"wisp/lib/gateway/sqlite"
)

var (
	taskID = qidtest.ID[qid.Task](1).Qid()
	paneP1 = qidtest.ID[qid.Pane](1)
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
	if _, err := st.DB.Exec(`INSERT INTO task (id, display_id, name, folder, created_at) VALUES (?, ?, 'feat', ?, ?)`,
		string(taskID), taskID.DisplayID(), t.TempDir(), sqlite.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`INSERT INTO session (id, key, tmux_name) VALUES (?, ?, 'feat')`, string(taskID), string(taskID)); err != nil {
		t.Fatal(err)
	}
	return &fixture{st: st}
}

// register records a pane with an agent in it.
func (f *fixture) register(t *testing.T, id pane.ID, tmuxPane, window string) {
	t.Helper()
	if _, err := f.st.DB.Exec(`INSERT INTO pane (id, display_id, session_id, tmux_pane, window, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		string(id), id.DisplayID(), string(taskID), tmuxPane, window, sqlite.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := agent.Start(f.st, id, taskID, "claude", agent.SourceStartup, ""); err != nil {
		t.Fatal(err)
	}
}

func TestNewKeepsWhatIsKnownOfTheSameConversation(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneP1, "%1", "@1")
	at := time.Date(2026, 11, 19, 16, 10, 37, 0, time.UTC)
	if err := New(f.st, paneP1, agent.Info{SessionID: "s1", TranscriptPath: "/t.jsonl", Title: "Fix it", Recap: "Recap.", RecapAt: at}); err != nil {
		t.Fatal(err)
	}
	// A later report without a title or recap keeps the old ones.
	if err := New(f.st, paneP1, agent.Info{SessionID: "s1", LastPrompt: "why?", LastReply: "because"}); err != nil {
		t.Fatal(err)
	}
	got, err := agent.Get(f.st, paneP1)
	if err != nil {
		t.Fatal(err)
	}
	want := agent.Info{SessionID: "s1", TranscriptPath: "/t.jsonl", Title: "Fix it", Recap: "Recap.", RecapAt: at, LastPrompt: "why?", LastReply: "because"}
	if got != want {
		t.Errorf("agent = %+v\nwant    %+v", got, want)
	}
}

func TestSaveTranscriptReplacesTheExchangeAndRecap(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneP1, "%1", "@1")
	if err := New(f.st, paneP1, agent.Info{SessionID: "A", Title: "Fix it", Recap: "Old recap.", RecapAt: time.Now(), LastPrompt: "a", LastReply: "b"}); err != nil {
		t.Fatal(err)
	}
	if err := SaveTranscript(f.st, paneP1, agent.Info{LastPrompt: "c", LastReply: "d"}); err != nil {
		t.Fatal(err)
	}
	got, _ := agent.Get(f.st, paneP1)
	if got.SessionID != "A" || got.Title != "Fix it" || got.Recap != "" || !got.RecapAt.IsZero() || got.LastPrompt != "c" || got.LastReply != "d" {
		t.Errorf("agent = %+v", got)
	}
}

func TestANewConversationForgetsWhatWasKnownOfTheOldOne(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneP1, "%1", "@1")
	if err := New(f.st, paneP1, agent.Info{SessionID: "A", Title: "Fix webhooks", Recap: "Recap.", RecapAt: time.Now(), LastPrompt: "a", LastReply: "b"}); err != nil {
		t.Fatal(err)
	}

	// SessionStart again for A (claude --resume A): nothing is lost.
	if err := New(f.st, paneP1, agent.Info{SessionID: "A", TranscriptPath: "/a.jsonl"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := agent.Get(f.st, paneP1); got.Title != "Fix webhooks" || got.LastPrompt != "a" {
		t.Errorf("the same conversation lost its details: %+v", got)
	}
	// /clear, /resume or a new claude: B is another conversation.
	if err := New(f.st, paneP1, agent.Info{SessionID: "B", TranscriptPath: "/b.jsonl"}); err != nil {
		t.Fatal(err)
	}
	want := agent.Info{SessionID: "B", TranscriptPath: "/b.jsonl"}
	if got, _ := agent.Get(f.st, paneP1); got != want {
		t.Errorf("agent = %+v\nwant    %+v", got, want)
	}
	// Back to A (/resume A): it's the current conversation again, read
	// afresh from its transcript.
	if err := New(f.st, paneP1, agent.Info{SessionID: "A", TranscriptPath: "/a.jsonl"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := agent.Get(f.st, paneP1); got != (agent.Info{SessionID: "A", TranscriptPath: "/a.jsonl"}) {
		t.Errorf("back in A: %+v", got)
	}
	var n int
	if err := f.st.DB.QueryRow(`SELECT COUNT(*) FROM conversation`).Scan(&n); err != nil || n != 2 {
		t.Errorf("conversations = %d (%v), want A and B", n, err)
	}
}

func TestANewConversationWithNoTranscriptYetForgetsTheOldPath(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneP1, "%1", "@1")
	if err := New(f.st, paneP1, agent.Info{SessionID: "A", TranscriptPath: "/a.jsonl", Title: "Fix webhooks"}); err != nil {
		t.Fatal(err)
	}
	if err := New(f.st, paneP1, agent.Info{SessionID: "B"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := agent.Get(f.st, paneP1); got != (agent.Info{SessionID: "B"}) {
		t.Errorf("agent = %+v, want only B's id", got)
	}
}

// A conversation belongs to its agent: a fresh start in the pane begins
// with no conversation, and the old agent keeps its own.
func TestConversationsBelongToTheirAgent(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneP1, "%1", "@1")
	old, _, _ := agent.Current(f.st, paneP1)
	if err := New(f.st, paneP1, agent.Info{SessionID: "A", Title: "Fix webhooks"}); err != nil {
		t.Fatal(err)
	}
	if _, err := agent.Start(f.st, paneP1, taskID, "claude", agent.SourceStartup, "B"); err != nil {
		t.Fatal(err)
	}
	if got, _ := agent.Get(f.st, paneP1); got != (agent.Info{}) {
		t.Errorf("the new agent's conversation = %+v, want none yet", got)
	}
	var owner agent.ID
	if err := f.st.DB.QueryRow(`SELECT agent_id FROM conversation WHERE session_id = 'A'`).Scan(&owner); err != nil || owner != old {
		t.Errorf("A belongs to %q (%v), want the old agent %s", owner, err, old)
	}
}

func TestGetTitlesUsesTheGivenGoal(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneP1, "%1", "@1")
	if err := New(f.st, paneP1, agent.Info{SessionID: "A", Title: "Wayfinder map"}); err != nil {
		t.Fatal(err)
	}
	if err := AskTitle(f.st, paneP1, "Notification layout"); err != nil {
		t.Fatal(err)
	}
	if err := TitleChecked(f.st, paneP1, "Old goal"); err != nil {
		t.Fatal(err)
	}
	got, err := GetTitles(f.st, paneP1, "Fix export timeouts · PR open")
	if err != nil {
		t.Fatal(err)
	}
	want := Titles{Pending: "Notification layout", Shown: "Wayfinder map", Goal: "Fix export timeouts", Checked: true, CheckedGoal: "Old goal"}
	if got != want {
		t.Errorf("titles = %+v\nwant     %+v", got, want)
	}

	if err := TitleSet(f.st, paneP1, "Notification layout"); err != nil {
		t.Fatal(err)
	}
	if got, _ := GetTitles(f.st, paneP1, ""); got.Pending != "" || got.Shown != "Notification layout" || got.Goal != "" {
		t.Errorf("after TitleSet: %+v", got)
	}
	// TitleSet records the name as set and clears the ask.
	var name, nameSet, namePending sql.NullString
	if err := f.st.DB.QueryRow(`SELECT name, name_set, name_pending FROM conversation WHERE session_id = 'A'`).
		Scan(&name, &nameSet, &namePending); err != nil {
		t.Fatal(err)
	}
	if name != sqlite.Value("Notification layout") || nameSet != sqlite.Value("Notification layout") || namePending.Valid {
		t.Errorf("after TitleSet: name %+v, name_set %+v, name_pending %+v; want the title in name and name_set, name_pending NULL",
			name, nameSet, namePending)
	}
}

func TestAskTitleNeedsAConversation(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneP1, "%1", "@1")
	if err := AskTitle(f.st, paneP1, "Mine"); !errors.Is(err, ErrNoConversation) {
		t.Errorf("AskTitle with no conversation: %v, want ErrNoConversation", err)
	}
}

func TestNoConversationIsNotFound(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneP1, "%1", "@1")
	err := AskTitle(f.st, paneP1, "Mine")
	if !errors.Is(err, ErrNoConversation) {
		t.Fatalf("AskTitle with no conversation: %v, want ErrNoConversation", err)
	}
	if got := errs.CodeOf(err); got != errs.NotFound {
		t.Errorf("CodeOf = %q, want not_found", got)
	}
	if want := "this pane's agent has no conversation to name"; err.Error() != want {
		t.Errorf("text = %q, want %q", err.Error(), want)
	}
}

// With no ids, sqlc's query asks for IN (NULL), which matches no
// conversation.
func TestLatestWithNoIdsIsEmpty(t *testing.T) {
	f := newFixture(t)
	f.register(t, paneP1, "%1", "@1")
	id, _, err := agent.Current(f.st, paneP1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.DB.Exec(`INSERT INTO conversation (agent_id, session_id, name, started_at) VALUES (?, 's1', 'One', ?)`,
		string(id), sqlite.Now()); err != nil {
		t.Fatal(err)
	}
	got, err := Latest(f.st.DB, nil)
	if err != nil || got == nil || len(got) != 0 {
		t.Errorf("Latest(nil) = %+v, %v; want an empty map and no error", got, err)
	}
}

// Latest gives each agent named its newest conversation by started_at, even
// when an older one was recorded after it; an agent with none is left out.
func TestLatestConversationPerAgent(t *testing.T) {
	f := newFixture(t)
	panes := []pane.ID{qidtest.ID[qid.Pane](1), qidtest.ID[qid.Pane](2), qidtest.ID[qid.Pane](3)}
	var ids []agent.ID
	for i, p := range panes {
		f.register(t, p, "%"+string(rune('1'+i)), "@1")
		id, _, err := agent.Current(f.st, p)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	a, b, c := ids[0], ids[1], ids[2]
	for _, r := range []struct {
		agent             agent.ID
		session, name, at string
	}{
		{a, "newer", "Newer", "2026-01-02T00:00:00.000000000Z"},
		{a, "older", "Older", "2026-01-01T00:00:00.000000000Z"},
		{b, "only", "Only", "2026-01-01T00:00:00.000000000Z"},
	} {
		if _, err := f.st.DB.Exec(`INSERT INTO conversation (agent_id, session_id, name, started_at) VALUES (?, ?, ?, ?)`,
			string(r.agent), r.session, r.name, r.at); err != nil {
			t.Fatal(err)
		}
	}

	got, err := Latest(f.st.DB, []agent.ID{a, b, c})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("Latest = %+v, want a and b only", got)
	}
	if got[a].SessionID != "newer" || got[a].Title != "Newer" {
		t.Errorf("a's latest = %+v, want the newer conversation", got[a])
	}
	if got[b].SessionID != "only" || got[b].Title != "Only" {
		t.Errorf("b's latest = %+v, want its only conversation", got[b])
	}
	if _, ok := got[c]; ok {
		t.Errorf("c has no conversation, but Latest gave %+v", got[c])
	}
}
