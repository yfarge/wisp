// Package tasktest is for tests only: it records worktrees in tasks, as
// wisp add and wisp import do but without the task's session, for the tests
// of task and of other packages.
package tasktest

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"wisp/lib/common/actor"
	"wisp/lib/common/qid"
	"wisp/lib/domain-task/members"
	"wisp/lib/domain-task/task"
	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/sqlite"
)

// Add records w in the task named by its name, with folder as the task's
// folder, as wisp add's records step does, as you: the task when it's new,
// the worktree and its member row, in one transaction (task.CreateRecords).
// It fills in w.ID, TaskID, TaskName, Folder, InTask and AddedBy.
func Add(st *sqlite.Store, w *task.Worktree, folder string) error {
	r := task.NewRecords{Name: w.Name, Folder: folder, CreatedAt: w.CreatedAt}
	switch t, err := task.FindTask(st, w.Name); {
	case errors.Is(err, sql.ErrNoRows):
		r.TaskID = qid.NewOf[qid.Task](w.CreatedAt)
	case err != nil:
		return err
	default:
		r.TaskID, r.Checked = t.ID, t.ID
	}
	row := w.WorktreeRow()
	row.ID = worktree.NewID(w.CreatedAt)
	r.Worktrees = []worktree.Worktree{row}
	if _, err := createRecords(st, r); err != nil {
		return err
	}
	w.ID, w.AddedBy = row.ID, worktree.AddedBy{Kind: actor.User}
	w.TaskID, w.TaskName, w.Folder, w.InTask = r.TaskID, w.Name, folder, true
	return nil
}

// MakeTask makes the task name, with folder as its folder and parent as
// its parent ("" for none), and no worktree, as wisp add's records step
// makes a new task, as you (task.CreateRecords). A task with no worktree
// reads as not a task, so Add can't add to it.
func MakeTask(st *sqlite.Store, name, folder string, at time.Time, parent task.ID) (task.ID, error) {
	id := qid.NewOf[qid.Task](at)
	_, err := createRecords(st, task.NewRecords{TaskID: id, Name: name, Folder: folder, Parent: parent, CreatedAt: at})
	return id, err
}

// MustMakeTask is MakeTask, failing the test on an error.
func MustMakeTask(t testing.TB, st *sqlite.Store, name, folder string, at time.Time, parent task.ID) task.ID {
	t.Helper()
	id, err := MakeTask(st, name, folder, at, parent)
	if err != nil {
		t.Fatalf("making task %s: %v", name, err)
	}
	return id
}

// createRecords is task.CreateRecords as you, in a transaction of its own.
func createRecords(st *sqlite.Store, r task.NewRecords) (bool, error) {
	tx, err := st.DB.Begin()
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	made, err := task.CreateRecords(actor.With(context.Background(), actor.Actor{Kind: actor.User}), tx, r)
	if err != nil {
		return false, err
	}
	return made, tx.Commit()
}

// AddOldLayout records w as a task of its own, as wisp import does: the
// task named repo/name with w's path as its folder (task.Create), the
// worktree and its member row, in one transaction. It fills in w.ID,
// TaskID, TaskName and Folder.
func AddOldLayout(st *sqlite.Store, w *task.Worktree) error {
	tx, err := st.DB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // a no-op once committed
	taskID, err := task.Create(tx, w.Qualified(), w.Path, w.CreatedAt)
	if err != nil {
		return err
	}
	row := w.WorktreeRow()
	if err := worktree.Insert(tx, &row); err != nil {
		return err
	}
	if err := members.Add(tx, taskID, row.ID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	w.ID, w.TaskID, w.TaskName, w.Folder = row.ID, taskID, w.Qualified(), w.Path
	return nil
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
