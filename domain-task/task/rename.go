package task

import (
	"fmt"
	"path/filepath"
	"strings"

	"wisp/gateway/sqlite"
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
// name: another worktree of the same repo with it, another session with
// the new tmux session name, or, for a lone worktree, a task with that name.
func RenameConflicts(st *sqlite.Store, members []*Worktree, newName, newSession string) []string {
	var out []string
	for _, m := range members {
		var n int
		if err := st.DB.QueryRow("SELECT COUNT(*) FROM worktrees WHERE ((repo = ? AND repo != '') OR repo_name = ?) AND name = ? AND id != ?", m.Repo, m.RepoName, newName, m.ID).Scan(&n); err != nil {
			// Can't tell, so refuse rather than risk a clash.
			return append(out, fmt.Sprintf("couldn't check %s/%s for a clash: %v", m.RepoName, newName, err))
		}
		if n > 0 {
			out = append(out, fmt.Sprintf("%s/%s already exists", m.RepoName, newName))
		}
	}
	var n int
	if err := st.DB.QueryRow("SELECT COUNT(*) FROM tasks WHERE tmux_name = ? AND id != ?", newSession, members[0].TaskID).Scan(&n); err != nil {
		return append(out, fmt.Sprintf("couldn't check %s for a clash: %v", newSession, err))
	}
	if n > 0 {
		out = append(out, fmt.Sprintf("a session called %s already exists", newSession))
	}
	if !members[0].InTask {
		if err := st.DB.QueryRow("SELECT COUNT(*) FROM tasks WHERE tmux_name = ? AND is_task = 1", newName).Scan(&n); err != nil {
			return append(out, fmt.Sprintf("couldn't check %s for a clash: %v", newName, err))
		}
		if n > 0 {
			out = append(out, fmt.Sprintf("a task called %s exists, and the bare name would mean it", newName))
		}
	}
	return out
}

// Rename gives a task's worktrees a new name and moves their paths from
// the old folder to the new, and records the task's new folder and session
// name, in the caller's transaction. The session name is domain-session's;
// it is written here until sessions get their own table. The caller moves
// the snapshot's pane folders (session.MoveSnapshotDirs) and the resume
// folders (agent.MoveResumeDirs) in the same transaction.
func Rename(tx sqlite.Tx, taskID, newName, newSession, oldFolder, newFolder string) error {
	rows, err := tx.Query("SELECT id, path FROM worktrees WHERE task_id = ?", taskID)
	if err != nil {
		return err
	}
	paths := map[string]string{}
	for rows.Next() {
		var id, p string
		if err := rows.Scan(&id, &p); err != nil {
			rows.Close()
			return err
		}
		paths[id] = p
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for id, p := range paths {
		if _, err := tx.Exec("UPDATE worktrees SET name = ?, path = ? WHERE id = ?", newName, MovePath(p, oldFolder, newFolder), id); err != nil {
			return err
		}
	}
	_, err = tx.Exec("UPDATE tasks SET tmux_name = ?, folder = ? WHERE id = ?", newSession, newFolder, taskID)
	return err
}
