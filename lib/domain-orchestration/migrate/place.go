package migrate

import (
	"path/filepath"

	"wisp/lib/common/errs"
	"wisp/lib/common/paths"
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
	p := Place{Folder: filepath.Join(c.Task.TasksDir, in.Name)}
	if first.InTask {
		p.From, p.To = first.Folder, p.Folder
	} else {
		p.From, p.To, p.Lone, p.Repo = first.Path, filepath.Join(p.Folder, first.RepoName), true, first.RepoName
	}
	return p, ws, nil
}

// newPath is where a worktree's folder goes.
func (p Place) newPath(w *task.Worktree) string { return paths.Moved(w.Path, p.From, p.To) }

// moves are ws' git worktrees, each from its folder to its new place.
func (p Place) moves(ws []*task.Worktree) []worktree.Move {
	moves := make([]worktree.Move, 0, len(ws))
	for _, w := range ws {
		moves = append(moves, worktree.Move{From: w.Path, To: p.newPath(w)})
	}
	return moves
}
