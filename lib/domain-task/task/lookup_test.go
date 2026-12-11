package task_test

import (
	"database/sql"
	"errors"
	"testing"

	"wisp/lib/domain-task/task"
	"wisp/lib/gateway/sqlite"
)

func TestGetAndFindTask(t *testing.T) {
	st := testStore(t)
	w := mustAddOldLayout(t, st, newWorktree("backend", "feat"))
	if _, err := st.DB.Exec("INSERT INTO port_block (task_id, number, assigned_at) VALUES (?, 7, ?)", w.TaskID, sqlite.Now()); err != nil {
		t.Fatal(err)
	}

	want := task.Task{ID: w.TaskID, Name: "backend/feat", Folder: w.Path, Number: 7}
	got, err := task.GetTask(st, w.TaskID)
	if err != nil || *got != want {
		t.Errorf("GetTask = %+v, %v; want %+v", got, err, want)
	}
	got, err = task.FindTask(st, "backend/feat")
	if err != nil || *got != want {
		t.Errorf("FindTask = %+v, %v; want %+v", got, err, want)
	}
}

func TestTaskNumberIsZeroUntilSetup(t *testing.T) {
	st := testStore(t)
	w := mustAddOldLayout(t, st, newWorktree("backend", "feat"))
	got, err := task.GetTask(st, w.TaskID)
	if err != nil || got.Number != 0 {
		t.Errorf("GetTask = %+v, %v; want number 0", got, err)
	}
}

func TestFindAndGetTaskWhenThereIsNone(t *testing.T) {
	st := testStore(t)
	_, err := task.FindTask(st, "nope")
	if !errors.Is(err, sql.ErrNoRows) || err.Error() != "no task called nope: sql: no rows in result set" {
		t.Errorf("FindTask error = %v", err)
	}
	if _, err := task.GetTask(st, "nope"); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("GetTask error = %v", err)
	}
}

// An empty id or name names no task: neither reads some other task.
func TestGetAndFindTaskOfNothingIsNone(t *testing.T) {
	st := testStore(t)
	mustAddOldLayout(t, st, newWorktree("backend", "feat"))
	if got, err := task.GetTask(st, ""); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("GetTask(\"\") = %+v, %v; want no rows", got, err)
	}
	if got, err := task.FindTask(st, ""); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("FindTask(\"\") = %+v, %v; want no rows", got, err)
	}
}

// task.ByDisplayID finds a task by its display id, which a tmux tag set
// before migration 16 holds, and gives "" for none.
func TestResolveByDisplayID(t *testing.T) {
	st := testStore(t)
	mustAddOldLayout(t, st, newWorktree("backend", "other"))
	w := mustAddOldLayout(t, st, newWorktree("backend", "feat"))
	var got task.ID
	got, err := task.ByDisplayID(st.DB, w.TaskID.DisplayID())
	if err != nil || got != w.TaskID {
		t.Errorf("ByDisplayID(%s) = %q, %v; want %s", w.TaskID.DisplayID(), got, err, w.TaskID)
	}
	if got, err := task.ByDisplayID(st.DB, "zzzzzzzz"); err != nil || got != "" {
		t.Errorf("ByDisplayID of no task = %q, %v; want none", got, err)
	}
}
