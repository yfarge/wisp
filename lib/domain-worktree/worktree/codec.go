package worktree

import (
	"fmt"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/domain-worktree/worktree/internal/db"
	"wisp/lib/gateway/sqlite"
)

// fromRow reads a worktree's row. A NULL last_activity_at, or one that isn't
// a time, reads as the zero time; a bad created_at is an error.
func fromRow(r db.Worktree) (Worktree, error) {
	w := Worktree{
		ID: ID(r.ID), Repo: r.Repo, RepoName: r.RepoName, Name: r.Name, Path: r.Path,
		Archived: r.Archived, Adopted: r.Adopted, Missing: r.Missing,
		LastActivity: sqlite.Time(r.LastActivityAt),
	}
	t, err := time.Parse(time.RFC3339Nano, r.CreatedAt)
	if err != nil {
		return Worktree{}, fmt.Errorf("worktree %s: bad created_at %q", w.ID, r.CreatedAt)
	}
	w.CreatedAt = t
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
		CreatedAt: sqlite.Stamp(w.CreatedAt),
	}
}

// touchParams is the activity time to record on these worktrees.
func touchParams(ids []ID, at time.Time) db.TouchWorktreesParams {
	return db.TouchWorktreesParams{At: sqlite.NullText(sqlite.Stamp(at)), Ids: qid.Strings(ids)}
}
