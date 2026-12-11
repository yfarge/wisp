package task

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"wisp/lib/domain-worktree/worktree"
	"wisp/lib/gateway/sqlite"
)

// MovePath gives a path's new place after the folder from moved to to; a
// path outside from is unchanged.
func MovePath(p, from, to string) string {
	if p == "" || from == "" {
		return p
	}
	if p == from {
		return to
	}
	if strings.HasPrefix(p, from+string(filepath.Separator)) {
		return to + p[len(from):]
	}
	return p
}

// RenameConflicts lists what stops a task's worktrees taking a new
// name: another worktree of the same repo with it, another task with the
// task's new name, or, for a lone worktree, a task with that name.
func RenameConflicts(st *sqlite.Store, ws []*Worktree, newName, newTaskName string) []string {
	var out []string
	for _, w := range ws {
		taken, err := worktree.NameTaken(st.DB, w.Repo, w.RepoName, newName, worktree.ID(w.ID))
		if err != nil {
			// Can't tell, so refuse rather than risk a clash.
			return append(out, fmt.Sprintf("couldn't check %s/%s for a clash: %v", w.RepoName, newName, err))
		}
		if taken {
			out = append(out, fmt.Sprintf("%s/%s already exists", w.RepoName, newName))
		}
	}
	var n int
	if err := st.DB.QueryRow("SELECT COUNT(*) FROM task WHERE name = ? AND id != ?", newTaskName, ws[0].TaskID).Scan(&n); err != nil {
		return append(out, fmt.Sprintf("couldn't check %s for a clash: %v", newTaskName, err))
	}
	if n > 0 {
		out = append(out, fmt.Sprintf("a session called %s already exists", newTaskName))
	}
	if !ws[0].InTask {
		named, err := taskCalled(st, newName)
		if err != nil {
			return append(out, fmt.Sprintf("couldn't check %s for a clash: %v", newName, err))
		}
		if named {
			out = append(out, fmt.Sprintf("a task called %s exists, and the bare name would mean it", newName))
		}
	}
	return out
}

// taskCalled reports whether a task, not a record from the old layout, is
// called name.
func taskCalled(st *sqlite.Store, name string) (bool, error) {
	var id, folder string
	err := st.DB.QueryRow("SELECT id, folder FROM task WHERE name = ?", name).Scan(&id, &folder)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return isTask(st.DB, id, folder)
}

// Rename records a task's new name and folder, in the caller's
// transaction. The caller moves its worktrees (worktree.SetPlace), renames
// the session to the same name (session.Rename) and moves the snapshot's
// pane folders (snapshot.MoveDirs) and the resume folders
// (agent.MoveResumeDirs) in the same transaction.
func Rename(tx sqlite.Execer, taskID, newTaskName, newFolder string) error {
	_, err := tx.Exec("UPDATE task SET name = ?, folder = ? WHERE id = ?", newTaskName, newFolder, taskID)
	return err
}
