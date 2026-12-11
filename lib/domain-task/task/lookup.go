package task

import (
	"database/sql"
	"errors"
	"fmt"

	"wisp/lib/domain-task/task/internal/db"
	"wisp/lib/gateway/sqlite"
)

// Task is the container: a name, a folder, one tmux session and a port
// number. Its worktrees are listed by Members.
type Task struct {
	ID     ID
	Name   string // its tmux session has the same name
	Folder string
	Number int    // WISP_NUMBER, from port_block; 0 until the first setup
	About  string // the one-line outcome; empty until set
}

// GetTask reads a task by its id. The number is read from ports' table,
// port_block, until the composer (stage 5).
func GetTask(st *sqlite.Store, id ID) (*Task, error) {
	t, err := oneTask(st, byIDParams(id))
	if err == nil && t == nil {
		err = fmt.Errorf("no task with id %s: %w", id, sql.ErrNoRows)
	}
	return t, err
}

// FindTask reads a task by its name, which its tmux session is named after.
// The number is read from ports' table, port_block, until the composer
// (stage 5).
func FindTask(st *sqlite.Store, name string) (*Task, error) {
	t, err := oneTask(st, byNameParams(name))
	if err == nil && t == nil {
		err = fmt.Errorf("no task called %s: %w", name, sql.ErrNoRows)
	}
	return t, err
}

// oneTask reads the task that which names, nil when none has that id or
// name.
func oneTask(st *sqlite.Store, which db.TasksWithNumberParams) (*Task, error) {
	rows, err := db.New(st.DB).TasksWithNumber(background, which)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	t := fromRow(rows[0])
	return &t, nil
}

// SetAbout sets a task's outcome line; empty clears it.
func SetAbout(st *sqlite.Store, taskID ID, about string) error {
	return db.New(st.DB).SetAbout(background, aboutParams(taskID, about))
}

// Abouts reads every task's outcome line, by task id; tasks with none are
// left out.
func Abouts(st *sqlite.Store) (map[ID]string, error) {
	rows, err := db.New(st.DB).Abouts(background)
	if err != nil {
		return nil, err
	}
	out := map[ID]string{}
	for _, r := range rows {
		out[ID(r.ID)] = sqlite.Text(r.About)
	}
	return out, nil
}

// ByDisplayID is the id of the task with this display id, "" when none has
// it. A tmux tag set before migration 16 holds a display id.
func ByDisplayID(q sqlite.Tx, displayID string) (ID, error) {
	id, err := db.New(q).TaskIDByDisplayID(background, displayID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return ID(id), err
}
