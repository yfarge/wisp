package worktree

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"wisp/lib/common/qid"
	"wisp/lib/domain-worktree/worktree/internal/db"
	"wisp/lib/gateway/sqlite"
)

// Public functions take no context yet; stage 7 threads one through.
var background = context.Background()

// List returns every worktree, sorted by qualified name.
func List(q sqlite.Tx) ([]Worktree, error) {
	rows, err := db.New(q).ListWorktrees(background)
	if err != nil {
		return nil, err
	}
	return fromRows(rows)
}

// ForIDs reads the worktrees with these ids, by id. An unknown id is
// absent from the map.
func ForIDs(q sqlite.Tx, ids []ID) (map[ID]Worktree, error) {
	out := map[ID]Worktree{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := db.New(q).WorktreesByID(background, qid.Strings(ids))
	if err != nil {
		return nil, err
	}
	ws, err := fromRows(rows)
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
	queries := db.New(q)
	if repoName, bare, ok := strings.Cut(name, "/"); ok {
		r, err := queries.WorktreeInRepoNamed(background, db.WorktreeInRepoNamedParams{RepoName: repoName, Name: bare})
		if errors.Is(err, sql.ErrNoRows) {
			return Worktree{}, fmt.Errorf("worktree '%s' not found", name)
		}
		if err != nil {
			return Worktree{}, err
		}
		return fromRow(r)
	}
	rows, err := queries.WorktreesNamed(background, name)
	if err != nil {
		return Worktree{}, err
	}
	matches, err := fromRows(rows)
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
	return db.New(q).WorktreeRecorded(background, db.WorktreeRecordedParams{Repo: repo, Name: name})
}

// NameTaken reports whether another worktree than exceptID has this name
// in the same repo, matched by repo or, for a record with no repo, by the
// repo's name. A rename to a taken name would clash.
func NameTaken(q sqlite.Tx, repo, repoName, name string, exceptID ID) (bool, error) {
	return db.New(q).WorktreeNameTaken(background, db.WorktreeNameTakenParams{
		Repo: repo, RepoName: repoName, Name: name, ExceptID: string(exceptID),
	})
}

// InRepo reports whether a recorded worktree is of a repo by this name.
func InRepo(q sqlite.Tx, repoName string) (bool, error) {
	return db.New(q).RepoRecorded(background, repoName)
}

// ByDisplayID is the id of the worktree with this display id, "" when none
// has it.
func ByDisplayID(q sqlite.Tx, displayID string) (ID, error) {
	id, err := db.New(q).WorktreeIDByDisplayID(background, displayID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return ID(id), err
}
