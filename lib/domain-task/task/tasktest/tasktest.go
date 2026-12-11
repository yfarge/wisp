// Package tasktest is for tests only: it records worktrees in tasks, as
// wisp add and wisp import do but without the task's session, for the tests
// of task and of other packages.
package tasktest

import (
	"testing"

	"wisp/lib/domain-task/members"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/sqlite"
)

// Add records w in the task named by its name, with folder as the task's
// folder, as wisp add does: the task when it's new (task.CreateInTask), the
// worktree (worktree.Insert) and its member row (members.Add), in one
// transaction. It fills in w.ID, TaskID, TaskName, Folder and InTask.
func Add(st *sqlite.Store, w *task.Worktree, folder string) error {
	return inTx(st, w, func(tx sqlite.Tx) (string, error) {
		taskID, _, err := task.CreateInTask(tx, w.Name, folder, w.CreatedAt)
		return taskID, err
	}, func(taskID string) {
		w.TaskID, w.TaskName, w.Folder, w.InTask = taskID, w.Name, folder, true
	})
}

// AddOldLayout records w as a task of its own, as wisp import does: the
// task named repo/name with w's path as its folder (task.Create), the
// worktree and its member row, in one transaction. It fills in w.ID,
// TaskID, TaskName and Folder.
func AddOldLayout(st *sqlite.Store, w *task.Worktree) error {
	return inTx(st, w, func(tx sqlite.Tx) (string, error) {
		return task.Create(tx, w.Qualified(), w.Path, w.CreatedAt)
	}, func(taskID string) {
		w.TaskID, w.TaskName, w.Folder = taskID, w.Qualified(), w.Path
	})
}

// MustAdd is Add, failing the test on an error.
func MustAdd(t testing.TB, st *sqlite.Store, w *task.Worktree, folder string) *task.Worktree {
	t.Helper()
	if err := Add(st, w, folder); err != nil {
		t.Fatalf("adding %s: %v", w.Qualified(), err)
	}
	return w
}

// MustAddOldLayout is AddOldLayout, failing the test on an error.
func MustAddOldLayout(t testing.TB, st *sqlite.Store, w *task.Worktree) *task.Worktree {
	t.Helper()
	if err := AddOldLayout(st, w); err != nil {
		t.Fatalf("adding %s: %v", w.Qualified(), err)
	}
	return w
}

// inTx makes the task with makeTask, then records w and its member row,
// in one transaction. Once it commits, it fills in w.ID and calls filled
// with the task's id.
func inTx(st *sqlite.Store, w *task.Worktree, makeTask func(sqlite.Tx) (string, error), filled func(taskID string)) error {
	tx, err := st.DB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	taskID, err := makeTask(tx)
	if err != nil {
		return err
	}
	row := w.WorktreeRow()
	if err := worktree.Insert(tx, &row); err != nil {
		return err
	}
	if err := members.Add(tx, taskID, string(row.ID)); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	w.ID = string(row.ID)
	filled(taskID)
	return nil
}
