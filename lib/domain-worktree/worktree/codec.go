package worktree

import (
	"fmt"
	"time"

	"wisp/lib/domain-worktree/worktree/internal/db"
)

// fromRow reads a worktree's row. A NULL last_activity_at, or one that isn't
// a time, reads as the zero time; a bad created_at is an error.
func fromRow(r db.Worktree) (Worktree, error) {
	w := Worktree{
		ID: ID(r.ID), Repo: r.Repo, RepoName: r.RepoName, Name: r.Name, Path: r.Path,
		Archived: r.Archived != 0, Adopted: r.Adopted != 0, Missing: r.Missing != 0,
	}
	if r.LastActivityAt.Valid && r.LastActivityAt.String != "" {
		w.LastActivity, _ = time.Parse(time.RFC3339Nano, r.LastActivityAt.String)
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

func flag(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

func idStrings(ids []ID) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = string(id)
	}
	return out
}
