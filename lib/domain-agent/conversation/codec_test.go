package conversation

import (
	"reflect"
	"sort"
	"testing"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-agent/agent"
	"wisp/lib/domain-agent/conversation/internal/db"
	"wisp/lib/gateway/sqlite"
)

// A conversation row with every column set, and one with every nullable
// column NULL, read back as what was written.
func TestCodecConversationRoundTrips(t *testing.T) {
	f := newFixture(t)
	q := db.New(f.st.DB)
	at := time.Date(2026, 11, 19, 16, 10, 37, 0, time.UTC)
	full := agent.Info{SessionID: "S", TranscriptPath: "/t.jsonl", Title: "Fix it", Recap: "Recap.", RecapAt: at, LastPrompt: "why?", LastReply: "because"}
	a1, a2 := qidtest.ID[qid.Agent](1), qidtest.ID[qid.Agent](2)
	for _, id := range []agent.ID{a1, a2} {
		if _, err := f.st.DB.Exec(`INSERT INTO agent (id, display_id, task_id, harness, started_at) VALUES (?, ?, ?, 'claude', ?)`,
			string(id), id.DisplayID(), string(taskID), sqlite.Now()); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []agent.ID{a1, a2} {
		if err := q.EnsureConversation(background, db.EnsureConversationParams{AgentID: string(id), SessionID: "S", StartedAt: sqlite.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	if err := q.SaveConversation(background, saveParams(a1, "S", full)); err != nil {
		t.Fatal(err)
	}
	if err := q.SetTitleAsked(background, db.SetTitleAskedParams{Title: sqlite.NullText("Pending"), AgentID: string(a1), SessionID: "S"}); err != nil {
		t.Fatal(err)
	}
	if err := q.SetTitleChecked(background, db.SetTitleCheckedParams{Goal: sqlite.NullText("goal"), AgentID: string(a1), SessionID: "S"}); err != nil {
		t.Fatal(err)
	}
	if err := q.SaveConversation(background, saveParams(a2, "S", agent.Info{})); err != nil {
		t.Fatal(err)
	}

	type columns struct{ transcript, name, recap, recapAt, prompt, reply string }
	read := func(id agent.ID) (c columns, nulls int) {
		var tr, nm, rc, ra, lp, lr *string
		if err := f.st.DB.QueryRow(`SELECT transcript_path, name, recap, recap_at, last_prompt, last_reply FROM conversation WHERE agent_id = ?`,
			string(id)).Scan(&tr, &nm, &rc, &ra, &lp, &lr); err != nil {
			t.Fatal(err)
		}
		for _, p := range []struct {
			v   *string
			dst *string
		}{{tr, &c.transcript}, {nm, &c.name}, {rc, &c.recap}, {ra, &c.recapAt}, {lp, &c.prompt}, {lr, &c.reply}} {
			if p.v == nil {
				nulls++
			} else {
				*p.dst = *p.v
			}
		}
		return c, nulls
	}
	if got, nulls := read(a1); nulls != 0 || got != (columns{"/t.jsonl", "Fix it", "Recap.", sqlite.Stamp(at), "why?", "because"}) {
		t.Errorf("full row stored %+v with %d NULLs", got, nulls)
	}
	if got, nulls := read(a2); nulls != 6 {
		t.Errorf("empty Info stored %+v with %d NULLs, want all 6 NULL", got, nulls)
	}

	for _, c := range []struct {
		name string
		id   agent.ID
		want Titles
	}{
		{"every column set", a1, Titles{Pending: "Pending", Shown: "Fix it", Checked: true, CheckedGoal: "goal"}},
		{"every nullable column NULL", a2, Titles{}},
	} {
		row, err := q.TitlesOf(background, db.TitlesOfParams{AgentID: string(c.id), SessionID: "S"})
		if err != nil {
			t.Fatal(err)
		}
		if got := titlesFromRow(row); got != c.want {
			t.Errorf("%s: titles read back %+v, want %+v", c.name, got, c.want)
		}
	}
}

// TranscriptsOf gives the distinct transcript paths of every agent in the
// task, and none from another task, an unset path or an empty one.
func TestTranscriptsOfATask(t *testing.T) {
	f := newFixture(t)
	other := qidtest.ID[qid.Task](2)
	if _, err := f.st.DB.Exec(`INSERT INTO task (id, display_id, name, folder, created_at) VALUES (?, ?, 'other', '/o', ?)`,
		string(other), other.DisplayID(), sqlite.Now()); err != nil {
		t.Fatal(err)
	}
	add := func(n uint64, task string, convs map[string]string) {
		id := qidtest.ID[qid.Agent](n)
		if _, err := f.st.DB.Exec(`INSERT INTO agent (id, display_id, task_id, harness, started_at) VALUES (?, ?, ?, 'claude', ?)`,
			string(id), id.DisplayID(), task, sqlite.Now()); err != nil {
			t.Fatal(err)
		}
		for session, path := range convs {
			if _, err := f.st.DB.Exec(`INSERT INTO conversation (agent_id, session_id, transcript_path, started_at) VALUES (?, ?, NULLIF(?, '-'), ?)`,
				string(id), session, path, sqlite.Now()); err != nil {
				t.Fatal(err)
			}
		}
	}
	add(1, string(taskID), map[string]string{"a": "/t/1.jsonl", "b": "/t/shared.jsonl", "c": "-"})
	add(2, string(taskID), map[string]string{"d": "/t/2.jsonl", "e": "/t/shared.jsonl", "f": ""})
	add(3, string(other), map[string]string{"g": "/t/other.jsonl"})

	got, err := TranscriptsOf(f.st.DB, taskID)
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(got)
	want := []string{"/t/1.jsonl", "/t/2.jsonl", "/t/shared.jsonl"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("TranscriptsOf = %v, want %v", got, want)
	}
	if none, err := TranscriptsOf(f.st.DB, qid.Qid(qidtest.ID[qid.Task](9))); err != nil || len(none) != 0 {
		t.Errorf("TranscriptsOf an empty task = %v, %v; want none", none, err)
	}
}
