package task

import (
	"database/sql"
	"errors"
	"fmt"

	"wisp/lib/gateway/sqlite"
)

// Task is the container: a name, a folder, one tmux session and a port
// number. Its worktrees are listed by Members.
type Task struct {
	ID     string
	Name   string // its tmux session has the same name
	Folder string
	Number int    // WISP_NUMBER, from port_block; 0 until the first setup
	About  string // the one-line outcome; empty until set
}

// GetTask reads a task by its id. The number is read from ports' table,
// port_block, until the composer (stage 5).
func GetTask(st *sqlite.Store, id string) (*Task, error) {
	t := &Task{ID: id}
	err := st.DB.QueryRow("SELECT name, folder, COALESCE((SELECT number FROM port_block WHERE task_id = task.id), 0), COALESCE(about, '') FROM task WHERE id = ?", id).
		Scan(&t.Name, &t.Folder, &t.Number, &t.About)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("no task with id %s: %w", id, err)
	}
	if err != nil {
		return nil, err
	}
	return t, nil
}

// FindTask reads a task by its name, which its tmux session is named after.
// The number is read from ports' table, port_block, until the composer
// (stage 5).
func FindTask(st *sqlite.Store, name string) (*Task, error) {
	t := &Task{Name: name}
	err := st.DB.QueryRow("SELECT id, folder, COALESCE((SELECT number FROM port_block WHERE task_id = task.id), 0), COALESCE(about, '') FROM task WHERE name = ?", name).
		Scan(&t.ID, &t.Folder, &t.Number, &t.About)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("no task called %s: %w", name, err)
	}
	if err != nil {
		return nil, err
	}
	return t, nil
}

// SetAbout sets a task's outcome line; empty clears it.
func SetAbout(st *sqlite.Store, taskID, about string) error {
	_, err := st.DB.Exec("UPDATE task SET about = ? WHERE id = ?", sql.NullString{String: about, Valid: about != ""}, taskID)
	return err
}

// Abouts reads every task's outcome line, by task id; tasks with none are
// left out.
func Abouts(st *sqlite.Store) (map[string]string, error) {
	rows, err := st.DB.Query("SELECT id, about FROM task WHERE about IS NOT NULL AND about != ''")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, about string
		if err := rows.Scan(&id, &about); err != nil {
			return nil, err
		}
		out[id] = about
	}
	return out, rows.Err()
}

// ByDisplayID is the id of the task with this display id, "" when none has
// it. A tmux tag set before migration 16 holds a display id.
func ByDisplayID(q sqlite.Tx, displayID string) (id string, err error) {
	err = q.QueryRow("SELECT id FROM task WHERE display_id = ?", displayID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}
