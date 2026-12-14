package command

import (
	"context"
	"database/sql"
	"errors"
	"os"

	taskconfig "wisp/lib/domain-task/config"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/sqlite"
	"wisp/lib/gateway/tmux"
)

// target is what a command's argument names: a whole task, or one
// worktree in it (task.Target).
type target = task.Target

// lookupTarget resolves a command's argument (task.Resolve), in one
// read-only transaction. With none, it's the task you're in: by the
// current folder, else by the tmux session you're in.
func lookupTarget(st *sqlite.Store, cfg taskconfig.Section, arg string) (target, error) {
	cwd, _ := os.Getwd()
	session := ""
	if arg == "" {
		session = tmux.CurrentSession()
	}
	tx, err := st.DB.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return target{}, err
	}
	defer func() { _ = tx.Rollback() }() // nothing was written
	return task.Resolve(tx, cfg.TasksDir, arg, cwd, session)
}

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
