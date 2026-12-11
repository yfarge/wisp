package worktree

import (
	"testing"
	"time"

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
