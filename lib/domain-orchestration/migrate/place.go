package migrate

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"wisp/lib/common/errs"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/sqlite"
)

// Place is where a task moves, worked out from its records and the
// tasks folder: valid until records, the pivot. A lone worktree of the
// old layout (Lone; Repo is its repo's name) moves From its folder To
// Folder/<repo>, in a new task folder; a task moves From its folder To
// Folder. Steps after the pivot read the task's folder from its records.
type Place struct {
	From, To, Folder string
	Lone             bool
	Repo             string
}

// placeOf is where in's task moves, and its worktrees as recorded, read
// through q: the database, or a local activity's transaction. A task with
// no worktrees has nowhere to move.
func placeOf(c Config, q sqlite.Tx, in Input) (Place, []*task.Worktree, error) {
	ws, err := task.MembersIn(q, in.TaskID)
	if err != nil {
		return Place{}, nil, err
	}
	if len(ws) == 0 {
		return Place{}, nil, errs.New(errs.NotFound, "task %s has no worktrees to move", in.TaskID.DisplayID())
	}
	first := ws[0]
	p := Place{Folder: filepath.Join(c.TasksDir, in.Name)}
	if first.InTask {
		p.From, p.To = first.Folder, p.Folder
	} else {
		p.From, p.To, p.Lone, p.Repo = first.Path, filepath.Join(p.Folder, first.RepoName), true, first.RepoName
	}
	return p, ws, nil
}

// newPath is where a worktree's folder goes.
func (p Place) newPath(w *task.Worktree) string { return task.MovePath(w.Path, p.From, p.To) }

// movedHere reports whether the folder at p.To is the task's own, moved
// there by a run cut short before git or the records followed: each of
// its worktrees found there is the one git knows as the task's
// (worktree.SameWorktree), and at least one is. A worktree's new place it
// can't look at is an error: it can't tell.
func movedHere(p Place, ws []*task.Worktree) (bool, error) {
	found := false
	for _, w := range ws {
		to := p.newPath(w)
		there, err := lexists(to)
		if err != nil {
			return false, err
		}
		if !there {
			continue
		}
		if !worktree.SameWorktree(w.Path, to) {
			return false, nil
		}
		found = true
	}
	return found, nil
}

// lexists reports whether anything is at path, without following a link
// there; an error is one that leaves it unknown.
func lexists(path string) (bool, error) {
	_, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}
