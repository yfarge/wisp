package task

import (
	"database/sql"
	"errors"
	"testing"
)

func TestGetAndFindTask(t *testing.T) {
	st := testStore(t)
	w := mustCreate(t, st, newWorkspace("backend", "feat"))
	if _, err := st.DB.Exec("UPDATE tasks SET number = 7 WHERE id = ?", w.TaskID); err != nil {
		t.Fatal(err)
	}

	want := Task{ID: w.TaskID, Name: "backend/feat", Folder: w.Path, Number: 7}
	got, err := GetTask(st, w.TaskID)
	if err != nil || *got != want {
		t.Errorf("GetTask = %+v, %v; want %+v", got, err, want)
	}
	got, err = FindTask(st, "backend/feat")
	if err != nil || *got != want {
		t.Errorf("FindTask = %+v, %v; want %+v", got, err, want)
	}
}

func TestTaskNumberIsZeroUntilSetup(t *testing.T) {
	st := testStore(t)
	w := mustCreate(t, st, newWorkspace("backend", "feat"))
	got, err := GetTask(st, w.TaskID)
	if err != nil || got.Number != 0 {
		t.Errorf("GetTask = %+v, %v; want number 0", got, err)
	}
}

func TestFindAndGetTaskWhenThereIsNone(t *testing.T) {
	st := testStore(t)
	_, err := FindTask(st, "nope")
	if !errors.Is(err, sql.ErrNoRows) || err.Error() != "no task called nope: sql: no rows in result set" {
		t.Errorf("FindTask error = %v", err)
	}
	if _, err := GetTask(st, "nope"); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("GetTask error = %v", err)
	}
}
