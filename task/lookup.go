package task

import (
	"database/sql"
	"errors"
	"fmt"

	"wisp/store"
)

// Task is the container: a name, a folder, one tmux session and a port
// number. Its worktrees are listed by Members.
type Task struct {
	ID     string
	Name   string // the tmux session's name
	Folder string
	Number int // WISP_NUMBER, given at first setup; 0 until then
}

// GetTask reads a task by its id.
func GetTask(st *store.Store, id string) (*Task, error) {
	t := &Task{ID: id}
	err := st.DB.QueryRow("SELECT tmux_name, folder, COALESCE(number, 0) FROM tasks WHERE id = ?", id).
		Scan(&t.Name, &t.Folder, &t.Number)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("no task with id %s: %w", id, err)
	}
	if err != nil {
		return nil, err
	}
	return t, nil
}

// FindTask reads a task by its name, which is its tmux session's name.
func FindTask(st *store.Store, name string) (*Task, error) {
	t := &Task{Name: name}
	err := st.DB.QueryRow("SELECT id, folder, COALESCE(number, 0) FROM tasks WHERE tmux_name = ?", name).
		Scan(&t.ID, &t.Folder, &t.Number)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("no task called %s: %w", name, err)
	}
	if err != nil {
		return nil, err
	}
	return t, nil
}
