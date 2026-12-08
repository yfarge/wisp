// Package task is wisp's model of work in wisp.db. A task is the container: a
// name, a folder, one tmux session and a port number (the tasks table). It
// holds worktrees, one git worktree per repo (the worktrees table).
//
// A worktree is identified by repo plus name (backend/ENG-3794), with a
// stable id behind it, and points at the row of the task it belongs to, which
// holds what the task's tmux session is built from.
package task

import (
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"wisp/store"
)

type Worktree struct {
	ID           string
	TaskID       string
	Name         string
	Repo         string // github.com/acme/backend
	RepoName     string // backend
	Path         string
	CreatedAt    time.Time
	Archived     bool
	Adopted      bool
	Missing      bool      // its worktree folder is gone
	Number       int       // WISP_NUMBER, given at first setup; 0 until then
	LastActivity time.Time // the last status change or focus in its session
	TaskName     string    // its task's tmux session name
	Folder       string    // its task's folder (the worktree itself in the old layout)
	InTask       bool      // false only for a record from the old layout, its own session
}

// Qualified is the name that always works: repo/name.
func (w *Worktree) Qualified() string {
	if w.RepoName == "" {
		return w.Name
	}
	return w.RepoName + "/" + w.Name
}

// SessionName returns the tmux session name for this worktree: its task's
// name (repo/name for a record from the old layout, as it was made).
func (w *Worktree) SessionName() string { return w.TaskName }

var validName = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

func ValidateName(name string) error {
	if !validName.MatchString(name) {
		return fmt.Errorf("invalid workspace name '%s': must contain only alphanumeric characters, hyphens, and underscores", name)
	}
	return nil
}

// Create records a worktree in the old layout, as its own session named
// repo/name with the worktree as its folder, filling in ID and TaskID. Only
// records brought in from before tasks are made this way (Import, Adopt),
// for wisp migrate to move; wisp add makes tasks, through CreateInTask.
func Create(st *store.Store, w *Worktree) error {
	tx, err := st.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var n int
	if err := tx.QueryRow("SELECT COUNT(*) FROM worktrees WHERE repo = ? AND name = ?", w.Repo, w.Name).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return fmt.Errorf("workspace '%s' already exists", w.Qualified())
	}

	taskID, id := store.NewID(), store.NewID()
	if _, err := tx.Exec("INSERT INTO tasks (id, tmux_name, folder, stopped) VALUES (?, ?, ?, ?)",
		taskID, w.Qualified(), w.Path, w.Archived); err != nil {
		return fmt.Errorf("session for '%s': %w", w.Qualified(), err)
	}
	if _, err := tx.Exec(`INSERT INTO worktrees
		(id, task_id, repo, repo_name, name, path, archived, adopted, missing, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, taskID, w.Repo, w.RepoName, w.Name, w.Path,
		w.Archived, w.Adopted, w.Missing, store.Stamp(w.CreatedAt)); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	w.ID, w.TaskID, w.TaskName, w.Folder = id, taskID, w.Qualified(), w.Path
	return nil
}

// CreateInTask saves a worktree into the task named by its name, whose
// folder holds a worktree of each of its repos; the task's task row is
// made with its first worktree.
func CreateInTask(st *store.Store, w *Worktree, folder string) error {
	tx, err := st.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var n int
	if err := tx.QueryRow("SELECT COUNT(*) FROM worktrees WHERE repo = ? AND name = ?", w.Repo, w.Name).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return fmt.Errorf("workspace '%s' already exists", w.Qualified())
	}
	var taskID string
	var isTask bool
	err = tx.QueryRow("SELECT id, is_task FROM tasks WHERE tmux_name = ?", w.Name).Scan(&taskID, &isTask)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		taskID = store.NewID()
		if _, err := tx.Exec("INSERT INTO tasks (id, tmux_name, folder, is_task) VALUES (?, ?, ?, 1)", taskID, w.Name, folder); err != nil {
			return err
		}
	case err != nil:
		return err
	case !isTask:
		return fmt.Errorf("a session called '%s' exists and isn't a task", w.Name)
	}
	id := store.NewID()
	if _, err := tx.Exec(`INSERT INTO worktrees
		(id, task_id, repo, repo_name, name, path, archived, adopted, missing, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, taskID, w.Repo, w.RepoName, w.Name, w.Path,
		w.Archived, w.Adopted, w.Missing, store.Stamp(w.CreatedAt)); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	w.ID, w.TaskID, w.TaskName, w.Folder, w.InTask = id, taskID, w.Name, folder, true
	return nil
}

// Members lists the worktrees of one task: one for a lone
// worktree, each repo's for a task.
func Members(st *store.Store, taskID string) ([]*Worktree, error) {
	return query(st, "WHERE task_id = ?", taskID)
}

// ResolveTask finds a task's worktrees by a task's name, or by any
// name Resolve takes, which brings the whole task its worktree is in.
func ResolveTask(st *store.Store, name, currentRepo string) ([]*Worktree, error) {
	var taskID string
	err := st.DB.QueryRow("SELECT id FROM tasks WHERE tmux_name = ? AND is_task = 1", name).Scan(&taskID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if taskID == "" {
		w, err := Resolve(st, name, currentRepo)
		if err != nil {
			return nil, err
		}
		taskID = w.TaskID
	}
	return Members(st, taskID)
}

const columns = `id, task_id, repo, repo_name, name, path, archived, adopted, missing, created_at,
	(SELECT COALESCE(number, 0) FROM tasks WHERE tasks.id = worktrees.task_id),
	COALESCE(last_activity_at, ''),
	(SELECT tmux_name FROM tasks WHERE tasks.id = worktrees.task_id),
	(SELECT folder FROM tasks WHERE tasks.id = worktrees.task_id),
	(SELECT is_task FROM tasks WHERE tasks.id = worktrees.task_id)`

func scan(row interface{ Scan(...any) error }) (*Worktree, error) {
	var w Worktree
	var created, activity string
	if err := row.Scan(&w.ID, &w.TaskID, &w.Repo, &w.RepoName, &w.Name, &w.Path,
		&w.Archived, &w.Adopted, &w.Missing, &created, &w.Number, &activity, &w.TaskName, &w.Folder, &w.InTask); err != nil {
		return nil, err
	}
	if activity != "" {
		w.LastActivity, _ = time.Parse(time.RFC3339Nano, activity)
	}
	t, err := time.Parse(time.RFC3339Nano, created)
	if err != nil {
		return nil, fmt.Errorf("workspace %s: bad created_at %q", w.ID, created)
	}
	w.CreatedAt = t
	return &w, nil
}

func query(st *store.Store, where string, args ...any) ([]*Worktree, error) {
	rows, err := st.DB.Query("SELECT "+columns+" FROM worktrees "+where+" ORDER BY repo_name, name", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Worktree
	for rows.Next() {
		w, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// Resolve finds a worktree by its qualified name (backend/X), or by a bare
// name: in currentRepo first, then the only match anywhere. An ambiguous
// bare name is an error that lists the matches.
func Resolve(st *store.Store, name, currentRepo string) (*Worktree, error) {
	if repoName, bare, ok := strings.Cut(name, "/"); ok {
		w, err := scan(st.DB.QueryRow("SELECT "+columns+" FROM worktrees WHERE repo_name = ? AND name = ?", repoName, bare))
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("workspace '%s' not found", name)
		}
		return w, err
	}
	matches, err := query(st, "WHERE name = ?", name)
	if err != nil {
		return nil, err
	}
	switch len(matches) {
	case 0:
		return nil, fmt.Errorf("workspace '%s' not found", name)
	case 1:
		return matches[0], nil
	}
	var names []string
	for _, w := range matches {
		if w.RepoName == currentRepo {
			return w, nil
		}
		names = append(names, w.Qualified())
	}
	return nil, fmt.Errorf("'%s' is in more than one repo; use one of: %s", name, strings.Join(names, ", "))
}

// List returns every worktree, sorted by qualified name.
func List(st *store.Store) ([]*Worktree, error) { return query(st, "") }

// Delete removes the worktree's rows, and its task row once no
// worktree uses it.
func Delete(st *store.Store, w *Worktree) error {
	tx, err := st.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec("DELETE FROM setup_runs WHERE workspace_id = ?", w.ID); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM worktrees WHERE id = ?", w.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM tasks WHERE id = ?
		AND NOT EXISTS (SELECT 1 FROM worktrees WHERE task_id = ?)`, w.TaskID, w.TaskID); err != nil {
		return err
	}
	return tx.Commit()
}

// SetArchived archives or brings back every worktree of a task.
func SetArchived(st *store.Store, taskID string, archived bool) error {
	_, err := st.DB.Exec(`UPDATE worktrees SET archived = ? WHERE task_id = ?`, archived, taskID)
	return err
}

// Touch records activity in a task's worktrees; an older time than
// the one recorded changes nothing.
func Touch(st *store.Store, taskID string, at time.Time) error {
	stamp := store.Stamp(at)
	_, err := st.DB.Exec(`UPDATE worktrees SET last_activity_at = ?
		WHERE task_id = ? AND (last_activity_at IS NULL OR last_activity_at < ?)`, stamp, taskID, stamp)
	return err
}

// DormantAfter is how long a worktree with no session goes untouched
// before it's dormant.
const DormantAfter = 30 * 24 * time.Hour

// Dormant reports whether a worktree has had no session and no activity
// (status, focus or commit) for longer than after. With nothing known it
// isn't.
func Dormant(now time.Time, after time.Duration, live bool, activity, lastCommit time.Time) bool {
	if live {
		return false
	}
	latest := activity
	if lastCommit.After(latest) {
		latest = lastCommit
	}
	return !latest.IsZero() && now.Sub(latest) > after
}
