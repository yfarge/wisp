package task

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"wisp/lib/common/errs"

	"wisp/lib/domain-task/task/internal/db"
	"wisp/lib/gateway/sqlite"
)

// Task is the container: a name, a folder and one tmux session. Its
// worktrees are listed by Members; its number is ports' (ports.Number).
type Task struct {
	ID     ID
	Name   string // its tmux session has the same name
	Folder string
	About  string // the one-line outcome; empty until set

	ParentID   ID        // the task this one was made under; "" for none
	DoneReason string    // why it is marked ready to remove; "" when not marked
	DoneAt     time.Time // when it was marked; zero when not marked
}

// GetTask reads a task by its id.
func GetTask(st *sqlite.Store, id ID) (*Task, error) { return getTask(st.DB, id) }

// GetTaskIn is GetTask in the caller's transaction.
func GetTaskIn(q sqlite.Tx, id ID) (*Task, error) { return getTask(q, id) }

// getTask is GetTask, read through q.
func getTask(q sqlite.Tx, id ID) (*Task, error) {
	t, err := oneTask(q, byIDParams(id))
	if err == nil && t == nil {
		err = fmt.Errorf("no task with id %s: %w", id, sql.ErrNoRows)
	}
	return t, err
}

// FindTask reads a task by its name, which its tmux session is named after.
func FindTask(st *sqlite.Store, name string) (*Task, error) {
	t, err := oneTask(st.DB, byNameParams(name))
	if err == nil && t == nil {
		err = fmt.Errorf("no task called %s: %w", name, sql.ErrNoRows)
	}
	return t, err
}

// oneTask reads the task that which names, nil when none has that id or
// name.
func oneTask(q sqlite.Tx, which db.TasksParams) (*Task, error) {
	rows, err := db.New(q).Tasks(background, which)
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

// ByDisplayID is the id of the task with this display id, "" when none has
// it. A tmux tag set before migration 16 holds a display id.
func ByDisplayID(q sqlite.Tx, displayID string) (ID, error) {
	id, err := db.New(q).TaskIDByDisplayID(background, displayID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return ID(id), err
}

// Parents maps each task that has a parent to it. A task with none is left
// out.
func Parents(q sqlite.Tx) (map[ID]ID, error) {
	rows, err := db.New(q).TaskParents(background)
	if err != nil {
		return nil, err
	}
	out := map[ID]ID{}
	for _, r := range rows {
		out[ID(r.ID)] = ID(sqlite.Text(r.ParentID))
	}
	return out, nil
}

// Exists reports whether id names a task.
func Exists(q sqlite.Tx, id ID) (bool, error) {
	n, err := db.New(q).TaskExists(background, string(id))
	return n > 0, err
}

// All reads every task, by id.
func All(q sqlite.Tx) (map[ID]Task, error) { return readTasks(q, allTasks) }

// SetDone marks a task ready to remove, with the reason and the time; a
// zero time is now. An empty reason clears the mark, and the time with it.
// An id that names no task is an error.
func SetDone(tx sqlite.Execer, id ID, reason string, at time.Time) error {
	switch {
	case reason == "":
		at = time.Time{}
	case at.IsZero():
		at = time.Now()
	}
	n, err := db.New(tx).SetDone(background, doneParams(id, reason, at))
	if err == nil && n == 0 {
		err = fmt.Errorf("no task with id %s: %w", id, sql.ErrNoRows)
	}
	return err
}

// RefuseRepoName keeps a task from being named like a repo, which would
// make wisp's names read two ways: a conflict when name is one of repos,
// the repos it is for, or the repo of any recorded worktree.
func RefuseRepoName(st *sqlite.Store, name string, repos []string) error {
	taken := slices.Contains(repos, name)
	if all, err := List(st); err == nil {
		for _, w := range all {
			taken = taken || w.RepoName == name
		}
	}
	if taken {
		return errs.New(errs.Conflict, "%s is a repo's name; name the task something else", name)
	}
	return nil
}
