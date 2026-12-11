package task

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"time"

	"wisp/lib/common/qid"
	"wisp/lib/domain-task/members"
	"wisp/lib/domain-worktree/worktree"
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

// WorktreeRow is the worktree's own record, as domain-worktree keeps it,
// without its task.
func (w *Worktree) WorktreeRow() worktree.Worktree {
	return worktree.Worktree{
		ID: worktree.ID(w.ID), Repo: w.Repo, RepoName: w.RepoName, Name: w.Name, Path: w.Path,
		CreatedAt: w.CreatedAt, LastActivity: w.LastActivity,
		Archived: w.Archived, Adopted: w.Adopted, Missing: w.Missing,
	}
}

// Create records a task in the old layout, in the caller's transaction: a
// worktree's own task, named repo/name with the worktree as its folder. A
// task is as old as its first worktree, so createdAt is the worktree's.
// Only records brought in from before tasks are made this way (Import,
// Adopt), for wisp migrate to move; wisp add makes tasks through
// CreateInTask. The caller records the worktree (worktree.Insert), its
// member row (members.Add) and the task's session in the same
// transaction.
func Create(tx sqlite.Execer, name, folder string, createdAt time.Time) (taskID string, err error) {
	taskID, err = insert(tx, name, folder, createdAt)
	if err != nil {
		return "", fmt.Errorf("task '%s': %w", name, err)
	}
	return taskID, nil
}

// insert records a task with a new qid of createdAt's time, and that qid's
// display id.
func insert(tx sqlite.Execer, name, folder string, createdAt time.Time) (string, error) {
	id := qid.NewOf[qid.Task](createdAt)
	if _, err := tx.Exec("INSERT INTO task (id, display_id, name, folder, created_at) VALUES (?, ?, ?, ?, ?)",
		id, id.DisplayID(), name, folder, sqlite.Stamp(createdAt)); err != nil {
		return "", err
	}
	return string(id), nil
}

// CreateInTask finds the task called name, whose folder holds a worktree
// of each of its repos, or makes it with folder as its folder, in the
// caller's transaction. A task is as old as its first worktree: newTask
// says it was made now, and the caller creates its session with it. The
// caller records the worktree and its member row in the same transaction.
func CreateInTask(tx sqlite.Tx, name, folder string, createdAt time.Time) (taskID string, newTask bool, err error) {
	var taskFolder string
	err = tx.QueryRow("SELECT id, folder FROM task WHERE name = ?", name).Scan(&taskID, &taskFolder)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		taskID, err = insert(tx, name, folder, createdAt)
		if err != nil {
			return "", false, err
		}
		return taskID, true, nil
	case err != nil:
		return "", false, err
	}
	ok, err := isTask(tx, taskID, taskFolder)
	if err != nil {
		return "", false, err
	}
	if !ok {
		return "", false, fmt.Errorf("a session called '%s' exists and isn't a task", name)
	}
	return taskID, false, nil
}

// isTask reports whether the task taskID, whose folder is folder, is a
// task rather than a record from the old layout: one of its worktrees
// isn't at its folder. A record in the old layout has its one worktree at
// its folder; a task's worktrees sit inside it. A task with no worktrees
// reads as not a task.
func isTask(q sqlite.Tx, taskID, folder string) (bool, error) {
	ids, err := members.WorktreesOf(q, taskID)
	if err != nil {
		return false, err
	}
	rows, err := worktree.ForIDs(q, worktreeIDs(ids))
	if err != nil {
		return false, err
	}
	for _, r := range rows {
		if r.Path != folder {
			return true, nil
		}
	}
	return false, nil
}

// readTasks reads task rows, by id. The number is read from ports' table,
// port_block, until the composer (stage 5).
func readTasks(q sqlite.Tx, where string, args ...any) (map[string]Task, error) {
	rows, err := q.Query(`SELECT id, name, folder,
		COALESCE((SELECT number FROM port_block WHERE port_block.task_id = task.id), 0)
		FROM task `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Task{}
	for rows.Next() {
		var t Task
		if err := rows.Scan(&t.ID, &t.Name, &t.Folder, &t.Number); err != nil {
			return nil, err
		}
		out[t.ID] = t
	}
	return out, rows.Err()
}

// worktreeIDs types ids read from task_member, until members returns them typed.
func worktreeIDs(ids []string) []worktree.ID {
	out := make([]worktree.ID, len(ids))
	for i, id := range ids {
		out[i] = worktree.ID(id)
	}
	return out
}

// inTask is a worktree's record together with its task's.
func inTask(r worktree.Worktree, t Task) *Worktree {
	return &Worktree{
		ID: string(r.ID), TaskID: t.ID, Name: r.Name, Repo: r.Repo, RepoName: r.RepoName, Path: r.Path,
		CreatedAt: r.CreatedAt, Archived: r.Archived, Adopted: r.Adopted, Missing: r.Missing,
		Number: t.Number, LastActivity: r.LastActivity,
		TaskName: t.Name, Folder: t.Folder, InTask: t.Folder != r.Path,
	}
}

// read runs reads in one read transaction, so together they see the
// database at one moment.
func read(st *sqlite.Store, reads func(q sqlite.Tx) error) error {
	tx, err := st.DB.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // nothing was written
	return reads(tx)
}

// Members lists the worktrees of one task, sorted by repo and name: one
// for a lone worktree, each repo's for a task.
func Members(st *sqlite.Store, taskID string) ([]*Worktree, error) {
	var out []*Worktree
	err := read(st, func(q sqlite.Tx) error {
		ids, err := members.WorktreesOf(q, taskID)
		if err != nil || len(ids) == 0 {
			return err
		}
		rows, err := worktree.ForIDs(q, worktreeIDs(ids))
		if err != nil {
			return err
		}
		tasks, err := readTasks(q, "WHERE id = ?", taskID)
		if err != nil {
			return err
		}
		for _, r := range rows {
			out = append(out, inTask(r, tasks[taskID]))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].RepoName != out[j].RepoName {
			return out[i].RepoName < out[j].RepoName
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// Resolve finds a worktree by its qualified name (backend/X), or by a bare
// name: in currentRepo first, then the only match anywhere. An ambiguous
// bare name is an error that lists the matches.
func Resolve(st *sqlite.Store, name, currentRepo string) (*Worktree, error) {
	var out *Worktree
	err := read(st, func(q sqlite.Tx) error {
		r, err := worktree.Resolve(q, name, currentRepo)
		if err != nil {
			return err
		}
		taskID, err := members.TaskOf(q, string(r.ID))
		if err != nil {
			return err
		}
		if taskID == "" {
			return fmt.Errorf("worktree '%s' not found", name)
		}
		tasks, err := readTasks(q, "WHERE id = ?", taskID)
		if err != nil {
			return err
		}
		out = inTask(r, tasks[taskID])
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// List returns every worktree, sorted by qualified name.
func List(st *sqlite.Store) ([]*Worktree, error) {
	var out []*Worktree
	err := read(st, func(q sqlite.Tx) error {
		rows, err := worktree.List(q)
		if err != nil {
			return err
		}
		taskOf, err := members.All(q)
		if err != nil {
			return err
		}
		tasks, err := readTasks(q, "")
		if err != nil {
			return err
		}
		for _, r := range rows {
			t, ok := tasks[taskOf[string(r.ID)]]
			if !ok {
				continue
			}
			out = append(out, inTask(r, t))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Delete removes a task's row, in the caller's transaction, once it has
// no worktrees: gone says it went, and the caller deletes the task's
// session with it. The caller removes the worktree's member row
// (members.Remove), its setup runs (runs.DeleteFor) and its row
// (worktree.Delete) first.
func Delete(tx sqlite.Tx, taskID string) (gone bool, err error) {
	ids, err := members.WorktreesOf(tx, taskID)
	if err != nil || len(ids) > 0 {
		return false, err
	}
	res, err := tx.Exec("DELETE FROM task WHERE id = ?", taskID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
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
