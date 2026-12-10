package worktree

import (
	"fmt"
	"strings"
	"time"
)

// Worktree is one checkout as wisp records it. It knows nothing of tasks.
type Worktree struct {
	ID, Repo, RepoName, Name, Path string    // Repo: github.com/acme/backend; RepoName: backend
	CreatedAt, LastActivity        time.Time // LastActivity is zero when none
	Archived, Adopted, Missing     bool      // Missing: its folder is gone
}

// Qualified is the name that always works: repo/name, or name when the
// repo's name isn't known.
func (w Worktree) Qualified() string {
	if w.RepoName == "" {
		return w.Name
	}
	return w.RepoName + "/" + w.Name
}

const columns = `id, repo, repo_name, name, path, archived, adopted, missing, created_at, COALESCE(last_activity_at, '')`

func scan(row interface{ Scan(...any) error }) (Worktree, error) {
	var w Worktree
	var created, activity string
	if err := row.Scan(&w.ID, &w.Repo, &w.RepoName, &w.Name, &w.Path,
		&w.Archived, &w.Adopted, &w.Missing, &created, &activity); err != nil {
		return Worktree{}, err
	}
	if activity != "" {
		w.LastActivity, _ = time.Parse(time.RFC3339Nano, activity)
	}
	t, err := time.Parse(time.RFC3339Nano, created)
	if err != nil {
		return Worktree{}, fmt.Errorf("worktree %s: bad created_at %q", w.ID, created)
	}
	w.CreatedAt = t
	return w, nil
}

// inIDs gives an "IN (?, ?)" list for ids and its arguments.
func inIDs(ids []string) (string, []any) {
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	return "IN (" + strings.TrimSuffix(strings.Repeat("?, ", len(ids)), ", ") + ")", args
}
