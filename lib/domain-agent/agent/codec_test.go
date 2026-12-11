package agent

import (
	"database/sql"
	"reflect"
	"testing"
	"time"
	"wisp/lib/domain-session/pane"

	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-agent/agent/internal/db"
	"wisp/lib/gateway/sqlite"
)

// An agent row with every column set, one with a sparse resume record
// (NULL cwd and owner start), and one that never recorded a resume command
// (every resume column NULL) read back as what was written.
func TestCodecAgentRoundTrips(t *testing.T) {
	f := newFixture(t)
	q := db.New(f.st.DB)
	p1, p2, p3 := paneOf(t, "p1"), paneOf(t, "p2"), paneOf(t, "p3")
	f.register(t, p1, "%1", "@1")
	f.register(t, p2, "%2", "@1")
	f.register(t, p3, "", "@1")
	cases := []struct {
		name  string
		id    ID
		pane  pane.ID
		write *Resume // nil: no resume command recorded
		state string  // restore_state, set after the resume record
		want  Resume
	}{
		{"every column set", qidtest.ID[qid.Agent](1), p1,
			&Resume{Command: []string{"claude", "--resume", "S"}, Cwd: "/wt/sub", OwnerPID: 4242, OwnerStarted: "Thu Dec 10 20:00:00 2026"},
			RestoreTried,
			Resume{PaneID: p1, SessionID: f.taskID, TmuxPane: "%1", Command: []string{"claude", "--resume", "S"}, Cwd: "/wt/sub",
				OwnerPID: 4242, OwnerStarted: "Thu Dec 10 20:00:00 2026", RestoreState: RestoreTried}},
		{"sparse resume record", qidtest.ID[qid.Agent](2), p2,
			&Resume{Command: []string{"claude"}}, "",
			Resume{PaneID: p2, SessionID: f.taskID, TmuxPane: "%2", Command: []string{"claude"}}},
		{"no resume record", qidtest.ID[qid.Agent](3), p3, nil, "",
			Resume{PaneID: p3, SessionID: f.taskID}},
	}
	for _, c := range cases {
		if err := q.InsertAgent(background, insertParams(c.id, f.taskID, c.pane, "claude", time.Now())); err != nil {
			t.Fatalf("%s: insert: %v", c.name, err)
		}
		if c.write != nil {
			p, err := resumeParams(c.id, *c.write)
			if err != nil {
				t.Fatal(err)
			}
			if err := q.SetResume(background, p); err != nil {
				t.Fatalf("%s: SetResume: %v", c.name, err)
			}
		}
		if c.state != "" {
			if _, err := f.st.DB.Exec(`UPDATE agent SET restore_state = ? WHERE id = ?`, c.state, string(c.id)); err != nil {
				t.Fatal(err)
			}
		}
		rows, err := q.ResumeOfPane(background, string(c.pane))
		if err != nil || len(rows) != 1 {
			t.Fatalf("%s: ResumeOfPane = %v, %v; want one row", c.name, rows, err)
		}
		if got := fromResumeRow(rows[0]); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: read back %+v\nwant %+v", c.name, got, c.want)
		}
	}
	// A column left empty is NULL, not "".
	var cwd, started, state, command *string
	if err := f.st.DB.QueryRow(`SELECT resume_cwd, owner_started, restore_state, resume_command FROM agent WHERE id = ?`,
		string(cases[1].id)).Scan(&cwd, &started, &state, &command); err != nil {
		t.Fatal(err)
	}
	if cwd != nil || started != nil || state != nil || command == nil {
		t.Errorf("sparse record stored cwd %v, owner start %v, restore state %v, command %v; want NULL, NULL, NULL, set", cwd, started, state, command)
	}
	if err := f.st.DB.QueryRow(`SELECT resume_cwd, owner_started, restore_state, resume_command FROM agent WHERE id = ?`,
		string(cases[2].id)).Scan(&cwd, &started, &state, &command); err != nil {
		t.Fatal(err)
	}
	if cwd != nil || started != nil || state != nil || command != nil {
		t.Errorf("an agent with no record stored %v %v %v %v; want all NULL", cwd, started, state, command)
	}
	// owner_pid is the pid as written, 0 included (as before sqlc), and NULL
	// for an agent with no record.
	for i, want := range []sql.NullInt64{{Int64: 4242, Valid: true}, {Int64: 0, Valid: true}, {}} {
		var pid sql.NullInt64
		if err := f.st.DB.QueryRow(`SELECT owner_pid FROM agent WHERE id = ?`, string(cases[i].id)).Scan(&pid); err != nil {
			t.Fatal(err)
		}
		if pid != want {
			t.Errorf("%s: stored owner_pid %+v, want %+v", cases[i].name, pid, want)
		}
	}
}

// A conversation row with every column set, and one with every nullable
// column NULL, read back as the Info they hold.
func TestCodecConversationInfoRoundTrips(t *testing.T) {
	f := newFixture(t)
	q := db.New(f.st.DB)
	p1, p2 := paneOf(t, "p1"), paneOf(t, "p2")
	f.register(t, p1, "%1", "@1")
	f.register(t, p2, "%2", "@1")
	at := time.Date(2026, 11, 19, 16, 10, 37, 0, time.UTC)
	a1 := f.start(t, p1, SourceStartup, "S")
	a2 := f.start(t, p2, SourceStartup, "N")
	if _, err := f.st.DB.Exec(`INSERT INTO conversation (agent_id, session_id, transcript_path, name, name_pending, name_set,
		name_checked_goal, last_prompt, last_reply, recap, recap_at, started_at) VALUES (?, 'S', '/t.jsonl', 'Fix it', 'Pending',
		'Set', 'goal', 'why?', 'because', 'Recap.', ?, ?)`, a1, sqlite.Stamp(at), sqlite.Now()); err != nil {
		t.Fatal(err)
	}
	f.converse(t, a2, "N", "")
	for _, c := range []struct {
		name string
		pane pane.ID
		want Info
	}{
		{"every column set", p1, Info{SessionID: "S", TranscriptPath: "/t.jsonl", Title: "Fix it", Recap: "Recap.", RecapAt: at,
			LastPrompt: "why?", LastReply: "because"}},
		{"every nullable column NULL", p2, Info{SessionID: "N"}},
	} {
		row, err := q.ConversationOfPane(background, sqlite.Value(string(c.pane)))
		if err != nil {
			t.Fatal(err)
		}
		if got := infoFromRow(row); got != c.want {
			t.Errorf("%s: read back %+v\nwant %+v", c.name, got, c.want)
		}
	}
}
