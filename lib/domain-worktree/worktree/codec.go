package worktree

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/domain-worktree/worktree/internal/db"
	"wisp/lib/gateway/sqlite"
)

// fromRow reads a worktree's row. A NULL last_activity_at, or one that isn't
// a time, reads as the zero time; a NULL added_by reads as the zero
// AddedBy, and a key in it that is null as empty. A bad created_at or
// added_by is an error.
func fromRow(r db.Worktree) (Worktree, error) {
	w := Worktree{
		ID: ID(r.ID), Repo: r.Repo, RepoName: r.RepoName, Name: r.Name, Path: r.Path,
		Archived: r.Archived, Adopted: r.Adopted, Missing: r.Missing,
		LastActivity: sqlite.Time(r.LastActivityAt),
	}
	t, err := sqlite.ParseTime(r.CreatedAt)
	if err != nil {
		return Worktree{}, fmt.Errorf("worktree %s: bad created_at %q", w.ID, r.CreatedAt)
	}
	w.CreatedAt = t
	if r.AddedBy.Valid {
		if err := json.Unmarshal([]byte(r.AddedBy.String), &w.AddedBy); err != nil {
			return Worktree{}, fmt.Errorf("worktree %s: bad added_by %q: %w", w.ID, r.AddedBy.String, err)
		}
	}
	return w, nil
}

func fromRows(rows []db.Worktree) ([]Worktree, error) {
	var out []Worktree
	for _, r := range rows {
		w, err := fromRow(r)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, nil
}

// insertParams is a new worktree's row. LastActivity is not written: a new
// worktree has none until Touch records some.
func insertParams(id ID, w Worktree) db.InsertWorktreeParams {
	return db.InsertWorktreeParams{
		ID: string(id), DisplayID: id.DisplayID(), Repo: w.Repo, RepoName: w.RepoName,
		Name: w.Name, Path: w.Path,
		Archived: w.Archived, Adopted: w.Adopted, Missing: w.Missing,
		CreatedAt: sqlite.Stamp(w.CreatedAt), AddedBy: addedByText(w.AddedBy),
	}
}

// addedByText is added_by's JSON, which leaves out keys with no value;
// NULL for the zero AddedBy, which means not known.
func addedByText(a AddedBy) sql.NullString {
	if a == (AddedBy{}) {
		return sql.NullString{}
	}
	b, _ := json.Marshal(a) // a struct of strings always marshals
	return sqlite.NullText(string(b))
}

// touchParams is the activity time to record on these worktrees.
func touchParams(ids []ID, at time.Time) db.TouchWorktreesParams {
	return db.TouchWorktreesParams{At: sqlite.NullText(sqlite.Stamp(at)), Ids: qid.Strings(ids)}
}
