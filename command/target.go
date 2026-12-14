package command

import (
	"database/sql"
	"errors"

	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/sqlite"
)

// findTask is the task of this name, or nil when there's none.
func findTask(st *sqlite.Store, name string) (*task.Task, error) {
	t, err := task.FindTask(st, name)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return t, err
}

// isRepoName reports whether a recorded worktree is of a repo by this name.
func isRepoName(st *sqlite.Store, name string) (bool, error) {
	return worktree.InRepo(st.DB, name)
}
