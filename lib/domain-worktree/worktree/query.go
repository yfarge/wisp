package worktree

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"wisp/lib/gateway/sqlite"
)

func query(q sqlite.Tx, where string, args ...any) ([]Worktree, error) {
	rows, err := q.Query("SELECT "+columns+" FROM worktree "+where+" ORDER BY repo_name, name", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Worktree
	for rows.Next() {
		w, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// List returns every worktree, sorted by qualified name.
func List(q sqlite.Tx) ([]Worktree, error) { return query(q, "") }

// ForIDs reads the worktrees with these ids, by id. An unknown id is
// absent from the map.
func ForIDs(q sqlite.Tx, ids []string) (map[string]Worktree, error) {
	out := map[string]Worktree{}
	if len(ids) == 0 {
		return out, nil
	}
	in, args := inIDs(ids)
	ws, err := query(q, "WHERE id "+in, args...)
	if err != nil {
		return nil, err
	}
	for _, w := range ws {
		out[w.ID] = w
	}
	return out, nil
}

// Resolve finds a worktree by its qualified name (backend/X), or by a bare
// name: in currentRepo first, then the only match anywhere. An ambiguous
// bare name is an error that lists the matches.
func Resolve(q sqlite.Tx, name, currentRepo string) (Worktree, error) {
	if repoName, bare, ok := strings.Cut(name, "/"); ok {
		w, err := scan(q.QueryRow("SELECT "+columns+" FROM worktree WHERE repo_name = ? AND name = ?", repoName, bare))
		if errors.Is(err, sql.ErrNoRows) {
			return Worktree{}, fmt.Errorf("worktree '%s' not found", name)
		}
		return w, err
	}
	matches, err := query(q, "WHERE name = ?", name)
	if err != nil {
		return Worktree{}, err
	}
	switch len(matches) {
	case 0:
		return Worktree{}, fmt.Errorf("worktree '%s' not found", name)
	case 1:
		return matches[0], nil
	}
	var names []string
	for _, w := range matches {
		if w.RepoName == currentRepo {
			return w, nil
		}
		names = append(names, w.Qualified())
	}
	return Worktree{}, fmt.Errorf("'%s' is in more than one repo; use one of: %s", name, strings.Join(names, ", "))
}

// Recorded reports whether a worktree of repo is recorded with this name.
func Recorded(q sqlite.Tx, repo, name string) (bool, error) {
	return exists(q, "repo = ? AND name = ?", repo, name)
}

// NameTaken reports whether another worktree than exceptID has this name
// in the same repo, matched by repo or, for a record with no repo, by the
// repo's name. A rename to a taken name would clash.
func NameTaken(q sqlite.Tx, repo, repoName, name, exceptID string) (bool, error) {
	return exists(q, "((repo = ? AND repo != '') OR repo_name = ?) AND name = ? AND id != ?", repo, repoName, name, exceptID)
}

// InRepo reports whether a recorded worktree is of a repo by this name.
func InRepo(q sqlite.Tx, repoName string) (bool, error) {
	return exists(q, "repo_name = ?", repoName)
}

func exists(q sqlite.Tx, where string, args ...any) (bool, error) {
	var found bool
	err := q.QueryRow("SELECT EXISTS (SELECT 1 FROM worktree WHERE "+where+")", args...).Scan(&found)
	return found, err
}

// ByDisplayID is the id of the worktree with this display id, "" when none
// has it.
func ByDisplayID(q sqlite.Tx, displayID string) (id string, err error) {
	err = q.QueryRow("SELECT id FROM worktree WHERE display_id = ?", displayID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}
