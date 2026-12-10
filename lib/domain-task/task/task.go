package task

import (
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/gateway/sqlite"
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
	TaskName     string    // its task's name, which its tmux session is named after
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

// Address is how commands name this worktree: <task>/<repo>. A record
// from the old layout is its own task, named repo/name.
func (w *Worktree) Address() string {
	if !w.InTask {
		return w.Qualified()
	}
	return w.TaskName + "/" + w.RepoName
}

// SessionName returns the tmux session name for this worktree: its task's
// name (repo/name for a record from the old layout, as it was made).
func (w *Worktree) SessionName() string { return w.TaskName }

var validName = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

func ValidateName(name string) error {
	if !validName.MatchString(name) {
		return fmt.Errorf("invalid name '%s': must contain only alphanumeric characters, hyphens, and underscores", name)
	}
	return nil
}

// Create records a worktree in the old layout, as its own task named
// repo/name with the worktree as its folder, filling in ID and TaskID, in
// the caller's transaction, which also creates the task's session. Only
// records brought in from before tasks are made this way (Import, Adopt),
// for wisp migrate to move; wisp add makes tasks, through CreateInTask.
func Create(tx sqlite.Tx, w *Worktree) error {
	var n int
	if err := tx.QueryRow("SELECT COUNT(*) FROM worktree WHERE repo = ? AND name = ?", w.Repo, w.Name).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return fmt.Errorf("worktree '%s' already exists", w.Qualified())
	}

	// A task is as old as its first worktree.
	taskID, id := qid.NewDisplayID(), qid.NewDisplayID()
	if _, err := tx.Exec("INSERT INTO task (id, name, folder, created_at) VALUES (?, ?, ?, ?)",
		taskID, w.Qualified(), w.Path, sqlite.Stamp(w.CreatedAt)); err != nil {
		return fmt.Errorf("task '%s': %w", w.Qualified(), err)
	}
	if _, err := tx.Exec(`INSERT INTO worktree
		(id, task_id, repo, repo_name, name, path, archived, adopted, missing, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, taskID, w.Repo, w.RepoName, w.Name, w.Path,
		w.Archived, w.Adopted, w.Missing, sqlite.Stamp(w.CreatedAt)); err != nil {
		return err
	}
	w.ID, w.TaskID, w.TaskName, w.Folder = id, taskID, w.Qualified(), w.Path
	return nil
}

// CreateInTask saves a worktree into the task named by its name, whose
// folder holds a worktree of each of its repos, in the caller's
// transaction. The task row is made with its first worktree: newTask says
// so, and the caller creates the task's session with it.
func CreateInTask(tx sqlite.Tx, w *Worktree, folder string) (newTask bool, err error) {
	var n int
	if err := tx.QueryRow("SELECT COUNT(*) FROM worktree WHERE repo = ? AND name = ?", w.Repo, w.Name).Scan(&n); err != nil {
		return false, err
	}
	if n > 0 {
		return false, fmt.Errorf("worktree '%s' already exists", w.Qualified())
	}
	var taskID string
	var isTask bool
	err = tx.QueryRow("SELECT id, "+taskHasWorktreeOutsideFolder+" FROM task WHERE name = ?", w.Name).Scan(&taskID, &isTask)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		// A task is as old as its first worktree.
		taskID, newTask = qid.NewDisplayID(), true
		if _, err := tx.Exec("INSERT INTO task (id, name, folder, created_at) VALUES (?, ?, ?, ?)",
			taskID, w.Name, folder, sqlite.Stamp(w.CreatedAt)); err != nil {
			return false, err
		}
	case err != nil:
		return false, err
	case !isTask:
		return false, fmt.Errorf("a session called '%s' exists and isn't a task", w.Name)
	}
	id := qid.NewDisplayID()
	if _, err := tx.Exec(`INSERT INTO worktree
		(id, task_id, repo, repo_name, name, path, archived, adopted, missing, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, taskID, w.Repo, w.RepoName, w.Name, w.Path,
		w.Archived, w.Adopted, w.Missing, sqlite.Stamp(w.CreatedAt)); err != nil {
		return false, err
	}
	w.ID, w.TaskID, w.TaskName, w.Folder, w.InTask = id, taskID, w.Name, folder, true
	return newTask, nil
}

// Members lists the worktrees of one task: one for a lone
// worktree, each repo's for a task.
func Members(st *sqlite.Store, taskID string) ([]*Worktree, error) {
	return query(st, "WHERE task_id = ?", taskID)
}

// taskHasWorktreeOutsideFolder is an SQL expression over a task row: true
// when one of its worktrees isn't at the task's folder. A record in the old
// layout has its one worktree at its folder; a task's worktrees sit inside
// it. A task with no worktrees reads as not a task.
const taskHasWorktreeOutsideFolder = `EXISTS (SELECT 1 FROM worktree WHERE worktree.task_id = task.id AND worktree.path <> task.folder)`

// The number is read from ports' table, port_block, until the composer
// (stage 5).
const columns = `id, task_id, repo, repo_name, name, path, archived, adopted, missing, created_at,
	COALESCE((SELECT number FROM port_block WHERE port_block.task_id = worktree.task_id), 0),
	COALESCE(last_activity_at, ''),
	(SELECT name FROM task WHERE task.id = worktree.task_id),
	(SELECT folder FROM task WHERE task.id = worktree.task_id),
	(SELECT task.folder <> worktree.path FROM task WHERE task.id = worktree.task_id)`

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
		return nil, fmt.Errorf("worktree %s: bad created_at %q", w.ID, created)
	}
	w.CreatedAt = t
	return &w, nil
}

func query(st *sqlite.Store, where string, args ...any) ([]*Worktree, error) {
	rows, err := st.DB.Query("SELECT "+columns+" FROM worktree "+where+" ORDER BY repo_name, name", args...)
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
func Resolve(st *sqlite.Store, name, currentRepo string) (*Worktree, error) {
	if repoName, bare, ok := strings.Cut(name, "/"); ok {
		w, err := scan(st.DB.QueryRow("SELECT "+columns+" FROM worktree WHERE repo_name = ? AND name = ?", repoName, bare))
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("worktree '%s' not found", name)
		}
		return w, err
	}
	matches, err := query(st, "WHERE name = ?", name)
	if err != nil {
		return nil, err
	}
	switch len(matches) {
	case 0:
		return nil, fmt.Errorf("worktree '%s' not found", name)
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
func List(st *sqlite.Store) ([]*Worktree, error) { return query(st, "") }

// Delete removes the worktree's rows, and its task row once no worktree
// uses it, in the caller's transaction. taskGone says the task went, and
// the caller deletes the task's session with it.
func Delete(tx sqlite.Tx, w *Worktree) (taskGone bool, err error) {
	if _, err := tx.Exec("DELETE FROM setup_run WHERE worktree_id = ?", w.ID); err != nil {
		return false, err
	}
	if _, err := tx.Exec("DELETE FROM worktree WHERE id = ?", w.ID); err != nil {
		return false, err
	}
	res, err := tx.Exec(`DELETE FROM task WHERE id = ?
		AND NOT EXISTS (SELECT 1 FROM worktree WHERE task_id = ?)`, w.TaskID, w.TaskID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// SetArchived archives or brings back every worktree of a task.
func SetArchived(st *sqlite.Store, taskID string, archived bool) error {
	_, err := st.DB.Exec(`UPDATE worktree SET archived = ? WHERE task_id = ?`, archived, taskID)
	return err
}

// Touch records activity in a task's worktrees; an older time than
// the one recorded changes nothing.
func Touch(st *sqlite.Store, taskID string, at time.Time) error {
	stamp := sqlite.Stamp(at)
	_, err := st.DB.Exec(`UPDATE worktree SET last_activity_at = ?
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
