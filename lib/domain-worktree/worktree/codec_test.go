package worktree

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/common/qid/qidtest"
	"wisp/lib/domain-worktree/worktree/internal/db"
)

func TestCodecReadsNullsAsBefore(t *testing.T) {
	st := testStore(t)
	w := mustInsert(t, st, newWorktree("backend", "a"))
	if _, err := st.DB.Exec("UPDATE worktree SET archived = 1 WHERE id = ?", string(w.ID)); err != nil {
		t.Fatal(err)
	}

	got := mustResolve(t, st, "backend/a")
	if !got.LastActivity.IsZero() || !got.Archived {
		t.Errorf("NULL last_activity_at, archived 1 read as LastActivity %v, Archived %v; want zero, true", got.LastActivity, got.Archived)
	}

	at := time.Date(2026, 3, 13, 9, 30, 0, 123456789, time.UTC)
	if err := Touch(st.DB, []ID{w.ID}, at); err != nil {
		t.Fatal(err)
	}
	if got := mustResolve(t, st, "backend/a"); !got.LastActivity.Equal(at) {
		t.Errorf("LastActivity after Touch = %v, want %v", got.LastActivity, at)
	}
}

func TestCodecRefusesABadCreatedAt(t *testing.T) {
	_, err := fromRow(db.Worktree{ID: "qid::worktree:x", CreatedAt: "yesterday"})
	if err == nil {
		t.Error("fromRow with created_at \"yesterday\" = nil error, want one")
	}
}

func TestCodecWorktreeRoundTrips(t *testing.T) {
	st := testStore(t)
	for i, flags := range [][3]bool{{false, false, false}, {true, false, false}, {false, true, false}, {false, false, true}, {true, true, true}} {
		id := qidtest.ID[qid.Worktree](uint64(i + 1))
		w := Worktree{
			ID: id, Repo: "github.com/acme/backend", RepoName: "backend", Name: "n" + string(rune('a'+i)),
			Path: "/tmp/worktrees/backend/n", CreatedAt: time.Date(2026, 3, 12, 10, 0, 0, 123456789, time.UTC),
			Archived: flags[0], Adopted: flags[1], Missing: flags[2],
		}
		if err := db.New(st.DB).InsertWorktree(background, insertParams(id, w)); err != nil {
			t.Fatal(err)
		}
		rows, err := db.New(st.DB).WorktreesByID(background, []string{string(id)})
		if err != nil || len(rows) != 1 {
			t.Fatalf("WorktreesByID(%s) = %v, %v", id, rows, err)
		}
		got, err := fromRow(rows[0])
		if err != nil {
			t.Fatal(err)
		}
		if got != w {
			t.Errorf("round trip of %+v = %+v", w, got)
		}
	}
}

func TestCodecReadsAddedBy(t *testing.T) {
	st := testStore(t)
	w := mustInsert(t, st, newWorktree("backend", "a"))
	agent := AddedBy{Kind: "agent", TaskID: "qid::task:t", Pane: "qid::pane:p", AgentID: "qid::agent:a"}
	for _, c := range []struct {
		name string
		row  any // added_by as written; nil is NULL
		want AddedBy
	}{
		{"NULL", nil, AddedBy{}},
		{"the user", `{"kind":"user"}`, AddedBy{Kind: "user"}},
		{"a null key", `{"kind":"agent","task_id":null,"pane":"qid::pane:p"}`, AddedBy{Kind: "agent", Pane: "qid::pane:p"}},
		{"every key", `{"kind":"agent","task_id":"qid::task:t","pane":"qid::pane:p","agent_id":"qid::agent:a"}`, agent},
	} {
		if _, err := st.DB.Exec("UPDATE worktree SET added_by = ? WHERE id = ?", c.row, string(w.ID)); err != nil {
			t.Fatal(err)
		}
		if got := mustResolve(t, st, "backend/a").AddedBy; got != c.want {
			t.Errorf("%s: AddedBy = %+v, want %+v", c.name, got, c.want)
		}
	}

	for i, c := range []struct {
		by   AddedBy
		want any // added_by as stored; nil is NULL
	}{
		{AddedBy{}, nil},
		{AddedBy{Kind: "user"}, `{"kind":"user"}`},
		{AddedBy{Kind: "agent", TaskID: "qid::task:t"}, `{"kind":"agent","task_id":"qid::task:t"}`},
		{agent, `{"kind":"agent","task_id":"qid::task:t","pane":"qid::pane:p","agent_id":"qid::agent:a"}`},
	} {
		in := newWorktree("frontend", "w"+string(rune('a'+i)))
		in.AddedBy = c.by
		mustInsert(t, st, in)
		var stored any
		if err := st.DB.QueryRow("SELECT added_by FROM worktree WHERE id = ?", string(in.ID)).Scan(&stored); err != nil {
			t.Fatal(err)
		}
		if b, ok := stored.([]byte); ok {
			stored = string(b)
		}
		if stored != c.want {
			t.Errorf("Insert with AddedBy %+v stored %v, want %v", c.by, stored, c.want)
		}
		if got := mustResolve(t, st, in.Qualified()); got != *in {
			t.Errorf("Insert with AddedBy %+v read back %+v, want %+v", c.by, got, *in)
		}
	}
}

// An added_by that isn't JSON is an error that names the worktree and
// keeps the parser's error.
func TestCodecRefusesABadAddedBy(t *testing.T) {
	st := testStore(t)
	w := mustInsert(t, st, newWorktree("backend", "a"))
	if _, err := st.DB.Exec("UPDATE worktree SET added_by = '{bad' WHERE id = ?", string(w.ID)); err != nil {
		t.Fatal(err)
	}
	_, err := Resolve(st.DB, "backend/a", "")
	var syntax *json.SyntaxError
	if !errors.As(err, &syntax) || !strings.Contains(err.Error(), "worktree "+string(w.ID)+": bad added_by") {
		t.Errorf("Resolve with a bad added_by = %v; want a bad added_by error for %s that wraps the JSON error", err, w.ID)
	}
}
