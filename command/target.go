package command

import (
	"context"
	"database/sql"
	"errors"
	"os"

	"wisp/lib/common/errs"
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

// refuseOldLayout is the gate for the commands that change things: a
// record from the old layout gets only display and migrate.
func refuseOldLayout(cfg taskconfig.Section, t target) error {
	if t.OldLayout(cfg.TasksDir) {
		return errs.New(errs.Conflict, "%s is in the old layout: run wisp migrate first", t.Name())
	}
	return nil
}

// lookupChange is lookupTarget for a command that changes things: a record
// from the old layout is refused.
func lookupChange(st *sqlite.Store, cfg taskconfig.Section, arg string) (target, error) {
	t, err := lookupTarget(st, cfg, arg)
	if err != nil {
		return target{}, err
	}
	if err := refuseOldLayout(cfg, t); err != nil {
		return target{}, err
	}
	return t, nil
}

// lookupWorktree resolves an argument that names one worktree, as wisp's
// own commands pass it (setup --wait, setup --run); a task with
// one worktree names it too.
func lookupWorktree(st *sqlite.Store, cfg taskconfig.Section, arg string) (*task.Worktree, error) {
	t, err := lookupTarget(st, cfg, arg)
	if err != nil {
		return nil, err
	}
	switch {
	case t.Worktree != nil:
		return t.Worktree, nil
	case len(t.Members) == 1:
		return t.Members[0], nil
	}
	return nil, errs.New(errs.Usage, "%s has more than one worktree; name one, as %s", t.Task.Name, t.Members[0].Address())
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
